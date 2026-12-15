package cmd

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"time"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory"
	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory/ompi"
	"github.com/kubemoot/kubemoot/operator/pkg/crewscope"
	"github.com/kubemoot/kubemoot/operator/pkg/mootstore"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

// The scopes of a Moot's memory that kmoot exports.
const (
	scopeCrew   = mootstore.ScopeCrew
	scopeMoot   = mootstore.ScopeMoot
	scopePerson = mootstore.ScopePerson
)

// Limits on what kmoot reads back from the operator and the door.
const (
	// memoryZipLimit bounds the zip the operator answers with.
	memoryZipLimit = 256 << 20
	// memoryFileLimit bounds one file of that zip once it is unpacked.
	memoryFileLimit = 8 << 20
	// memoryEntryLimit bounds how many files the zip holds, and memoryUnpackedLimit how many bytes they
	// hold together once unpacked, so a small zip of highly compressible files cannot exhaust memory.
	memoryEntryLimit = 50000
	// personMemoryLimit bounds the door's answer for a person's memory.
	personMemoryLimit = 64 << 20
)

// memoryUnpackedLimit is a variable so a test can lower it.
var memoryUnpackedLimit = 512 << 20

// personRef stands for the person in the export of their own memory: the door answers a person
// with their facts only and never names them, so the export carries one fixed, neutral id.
const personRef = "me"

// memoryOptions are the flags of kubectl kmoot memory export.
type memoryOptions struct {
	namespace   string
	crew        string
	scope       string
	out         string
	origin      string
	report      bool
	opNamespace string
	opService   string
	// viaService is set when the flags name the report Service, so the aggregated API is not tried.
	viaService bool
}

// export is the report options the operator's report client takes, of this command.
func (o memoryOptions) export() conversationExportOptions {
	return conversationExportOptions{
		crew: o.crew, namespace: o.namespace, opNamespace: o.opNamespace, opService: o.opService, viaService: o.viaService,
	}
}

// newMemoryCommand groups the commands on a crew's long-term memory.
func newMemoryCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "memory",
		Short: "Work with a crew's long-term memory",
		Long: `Commands on the facts a crew learned and keeps in the Moot store of its namespace.
Agents write their memory; kmoot exports it and imports an OMPI export, and an administrator adds,
edits, deletes and clears facts. The Moot store is not reached directly: the operator serves the Moot's and a
crew's memory, and the Moot's door serves a person's own.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newMemoryExportCommand(f), newMemoryImportCommand(f))
	addMemoryWriteCommands(cmd, f)
	return cmd
}

func newMemoryExportCommand(f *client.Factory) *cobra.Command {
	var o memoryOptions
	cmd := &cobra.Command{
		Use:   "export CREW",
		Short: "Write memory in the OMPI interchange format",
		Long: fmt.Sprintf(`Write the memory of one scope of the namespace's Moot in the interchange format of the
Open Memory Protocol Initiative (OMPI) exchange-and-runtime working spec v%s: a manifest.json
and one JSON memory object per fact under memories/. Every document is checked against the
spec's schema before anything is written, and the directory is written atomically; it must
not exist or be empty.

The scope is one of:

  crew    the facts of CREW (the default)
  moot    the facts the Moot keeps, which every crew of the namespace shares
  person  your own facts, kept about you in every crew of the namespace

crew and moot are built by the Kubemoot operator from the Moot store and downloaded; you need
get on the Crew, and kmoot reaches the operator as "kubectl kmoot conversation export" does (the
aggregated report API through the API server, else the operator's report Service). person
is read from the Moot's door as the person you are signed in as ("kubectl kmoot login"), because only
the door has verified who you are; a Moot that keeps no person memory has none to export.
CREW names the door's crew for person and the Crew whose access decides for moot.

The export only reads. A fact whose value, topic or key holds a credential is left out and
never printed as text: the spec says credentials must not be exported as memory. The
export is always screened. The operator's report lists what was left out with --report.

The facts are text the agents wrote, so treat the files as data.`, ompi.SpecVersion),
		Example: `  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot
  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot --scope moot --dir ./moot-memory
  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot --scope person
  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot --report`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.crew = args[0]
			o.namespace = f.Namespace()
			o.viaService = cmd.Flags().Changed("operator-namespace") || cmd.Flags().Changed("operator-service")
			if err := checkPath(cmd, outputDirFlag, o.out); err != nil {
				return err
			}
			if o.out == "" {
				o.out = "." + string(filepath.Separator) + defaultMemoryDir(o)
			}
			return runMemoryExport(cmd.Context(), cmd.OutOrStdout(), f, o, time.Now())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.scope, "scope", scopeCrew, "Scope to export: crew, moot or person")
	outputDirFlag.add(fl, &o.out, "", "Directory to write; it must not exist or be empty (default ./<crew>-memory, ./<namespace>-moot-memory or ./my-memory)")
	fl.StringVar(&o.origin, "origin", "", "Origin id for the manifest of a person's export (default: derived from the namespace)")
	fl.BoolVar(&o.report, "report", false, "Print what the export includes and leaves out, and write nothing (crew and moot)")
	fl.StringVar(&o.opNamespace, "operator-namespace", defaultOperatorNamespace, "Namespace of the Kubemoot operator's report Service")
	fl.StringVar(&o.opService, "operator-service", defaultReportService, "Name of the Kubemoot operator's report Service")
	return cmd
}

// defaultMemoryDir is the directory an export goes to when --dir is not given.
func defaultMemoryDir(o memoryOptions) string {
	switch o.scope {
	case scopeMoot:
		return o.namespace + "-moot-memory"
	case scopePerson:
		return "my-memory"
	}
	return o.crew + "-memory"
}

// runMemoryExport exports the scope the flags name.
func runMemoryExport(ctx context.Context, stdout io.Writer, f *client.Factory, o memoryOptions, now time.Time) error {
	if _, err := crewscope.New(o.namespace, o.crew); err != nil {
		return usageError{err}
	}
	if o.origin != "" && o.scope != scopePerson {
		return usageError{errors.New("--origin is for a person's export; the operator names the origin of the crew and moot exports")}
	}
	switch o.scope {
	case scopeCrew, scopeMoot:
		return exportFromOperator(ctx, stdout, f, o)
	case scopePerson:
		if o.report {
			return usageError{errors.New("--report is for the crew and moot scopes; a person's export is built here and lists what it left out")}
		}
		return exportPerson(ctx, stdout, f, o, now)
	}
	return usageError{fmt.Errorf("--scope is crew, moot or person, not %q", o.scope)}
}

// memoryExport is the path segments of the operator's memory export of a crew, of the way
// the reports are reached.
func (r reportRoutes) memoryExport(namespace, crew string) []string {
	if r.aggregated {
		return []string{pathNamespaces, namespace, pathCrews, crew, "memory-export"}
	}
	return []string{"memory-export", namespace, crew}
}

// exportFromOperator downloads the operator's export of the crew's or the Moot's memory, checks every
// document against the schema, and writes it.
func exportFromOperator(ctx context.Context, stdout io.Writer, f *client.Factory, o memoryOptions) error {
	rc, routes, stop, err := openReport(ctx, f, o.export())
	if err != nil {
		return err
	}
	defer stop()
	req := rc.Get().Suffix(routes.memoryExport(o.namespace, o.crew)...).Param("scope", o.scope)
	if o.report {
		return printMemoryReport(ctx, stdout, req.Param("report", queryTrue), routes, o)
	}
	body, err := req.Stream(ctx)
	if err != nil {
		return explainMemoryReport(err, routes, o)
	}
	defer func() { _ = body.Close() }()
	files, err := readMemoryZip(body)
	if err != nil {
		return clierr.New("the operator's memory export is not a valid OMPI export",
			"Nothing was written. Check that the operator and kmoot are of one release.", err)
	}
	if left := manifestSkipped(files[ompi.ManifestFile]); left > 0 {
		if _, err := fmt.Fprintf(stdout, "left out %d entry(ies); list them with --report\n", left); err != nil {
			return err
		}
	}
	return writeMemoryExport(stdout, files, o)
}

// memoryReport is the operator's selection report of one export.
type memoryReport struct {
	Namespace string          `json:"namespace"`
	Scope     string          `json:"scope"`
	Crew      string          `json:"crew"`
	Memories  int             `json:"memories"`
	LeftOut   []memoryLeftOut `json:"leftOut"`
}

// memoryLeftOut is one entry the export did not include. It never carries a fact's text.
type memoryLeftOut struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

func printMemoryReport(ctx context.Context, stdout io.Writer, req *rest.Request, routes reportRoutes, o memoryOptions) error {
	raw, err := req.DoRaw(ctx)
	if err != nil {
		return explainMemoryReport(err, routes, o)
	}
	var rep memoryReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return clierr.New("the operator's memory report is not readable", "Check that the operator and kmoot are of one release.", err)
	}
	for _, l := range rep.LeftOut {
		if _, err := fmt.Fprintf(stdout, "left out %q: %s\n", clean(l.Key), clean(l.Reason)); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(stdout, "would write %d memory object(s) of %s\n", rep.Memories, memoryOwner(o))
	return err
}

// memoryOwner names what an export is of, for a message.
func memoryOwner(o memoryOptions) string {
	switch o.scope {
	case scopeMoot:
		return "the Moot of " + o.namespace
	case scopePerson:
		return "your own memory in " + o.namespace
	}
	return o.namespace + "/" + o.crew
}

// explainMemoryReport explains a failed answer of the operator's memory export by its HTTP status.
func explainMemoryReport(err error, routes reportRoutes, o memoryOptions) error {
	var se *apierrors.StatusError
	if !errors.As(err, &se) {
		return err
	}
	text := clean(statusText(se))
	switch int(se.Status().Code) {
	case http.StatusUnauthorized:
		return routes.unauthorized(err)
	case http.StatusForbidden:
		return clierr.New(fmt.Sprintf("the operator refused the memory export of crew %q in namespace %q: %s", o.crew, o.namespace, text),
			"An export needs get on the Crew; check yours with: kubectl auth can-i get crews.kubemoot.ai/"+o.crew+" -n "+o.namespace, err)
	case http.StatusBadRequest:
		return usageError{errors.New(text)}
	case http.StatusServiceUnavailable:
		return clierr.New("the operator cannot export memory: "+text,
			"The namespace's Moot store may not be configured or reachable; check the Moots you may see with: kubectl kmoot moot list", err)
	}
	return clierr.New(fmt.Sprintf("the operator could not export the memory: %s", text),
		"The Moot store may be unreachable; see the operator's logs with: kubectl logs -n "+o.opNamespace+" deploy/kubemoot-operator", err)
}

// readMemoryZip reads the zip of an export into files by path. Each file is read to a bound, and
// every path must be the manifest, a memory object under memories/ or a Markdown file under markdown/.
func readMemoryZip(r io.Reader) (map[string][]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, memoryZipLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > memoryZipLimit {
		return nil, fmt.Errorf("the zip is larger than %d bytes", memoryZipLimit)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > memoryEntryLimit {
		return nil, fmt.Errorf("the zip holds more than %d files", memoryEntryLimit)
	}
	files := map[string][]byte{}
	unpacked := 0
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		if _, dup := files[zf.Name]; dup {
			return nil, fmt.Errorf("the zip holds %s twice", zf.Name)
		}
		content, err := readZipFile(zf)
		if err != nil {
			return nil, err
		}
		if unpacked += len(content); unpacked > memoryUnpackedLimit {
			return nil, fmt.Errorf("the zip unpacks to more than %d bytes", memoryUnpackedLimit)
		}
		files[zf.Name] = content
	}
	return files, nil
}

func readZipFile(zf *zip.File) ([]byte, error) {
	rc, err := zf.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	content, err := io.ReadAll(io.LimitReader(rc, memoryFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(content) > memoryFileLimit {
		return nil, fmt.Errorf("%s is larger than %d bytes", zf.Name, memoryFileLimit)
	}
	return content, nil
}

// checkMemoryFiles checks every document of an export against the spec's schema, and counts the
// memory objects. A file that is not the manifest, a memory object or a Markdown projection is refused.
func checkMemoryFiles(files map[string][]byte) (int, error) {
	manifest, ok := files[ompi.ManifestFile]
	if !ok {
		return 0, errors.New("the export has no " + ompi.ManifestFile)
	}
	if err := ompi.ValidateManifest(manifest); err != nil {
		return 0, fmt.Errorf("%s: %w", ompi.ManifestFile, err)
	}
	count := 0
	for name, content := range files {
		isMemory, err := checkExportFile(name, content)
		if err != nil {
			return 0, err
		}
		if isMemory {
			count++
		}
	}
	return count, nil
}

// checkExportFile checks one file of an export by where it is, and says whether it is a memory object.
func checkExportFile(name string, content []byte) (bool, error) {
	switch {
	case name == ompi.ManifestFile:
		return false, nil
	case path.Dir(name) == ompi.MemoriesDir && path.Ext(name) == ".json" && path.Base(name) != ".json":
		if err := ompi.ValidateMemory(content); err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		return true, nil
	case path.Dir(name) == ompi.MarkdownDir && path.Ext(name) == ".md":
		return false, nil
	}
	return false, fmt.Errorf("unexpected file %q in the export", name)
}

// writeMemoryExport checks the files and writes them to o.out, and says what it wrote.
func writeMemoryExport(stdout io.Writer, files map[string][]byte, o memoryOptions) error {
	count, err := checkMemoryFiles(files)
	if err != nil {
		return clierr.New("the memory export is not a valid OMPI export", nothingWritten, err)
	}
	if err := ompi.Write(o.out, files); err != nil {
		return clierr.New(fmt.Sprintf("could not write the memory export to %s", o.out),
			"Nothing was written. Choose a directory that is new or empty with --dir.", err)
	}
	_, err = fmt.Fprintf(stdout, "wrote %d memory object(s) of %s to %s\n", count, memoryOwner(o), o.out)
	return err
}

// manifestSkipped is how many entries the manifest says the export left out, 0 when it says none.
func manifestSkipped(manifest []byte) int {
	var m ompi.Manifest
	if json.Unmarshal(manifest, &m) != nil {
		return 0
	}
	return m.Extension.Skipped
}

// personFact is one fact as the Moot's door answers a person's export.
type personFact struct {
	Topic     string `json:"topic"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	LearnedBy string `json:"learnedBy"`
	LearnedAt string `json:"learnedAt"`
	UsedAt    string `json:"usedAt"`
}

// personMemory is the door's answer.
type personMemory struct {
	Facts []personFact `json:"facts"`
}

// exportPerson reads the signed-in person's own facts from the Moot's door and builds the OMPI export
// here, with the operator's mapping, because only the door has verified who the person is.
func exportPerson(ctx context.Context, stdout io.Writer, f *client.Factory, o memoryOptions, now time.Time) error {
	rc, stop, err := openGateway(ctx, f, o.crew, o.namespace)
	if err != nil {
		return err
	}
	defer stop()
	body, err := rc.Get().Suffix("api", "v1", pathMemory, "person", "export").MaxRetries(0).Stream(ctx)
	if err != nil {
		return explainPersonMemory(ctx, f, err, o)
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, personMemoryLimit+1))
	if err != nil {
		return clierr.New("could not read the door's answer", nothingWritten, err)
	}
	if len(raw) > personMemoryLimit {
		return clierr.New("the door's answer is too large to read", nothingWritten, nil)
	}
	var got personMemory
	if err := json.Unmarshal(raw, &got); err != nil {
		return clierr.New("the door's answer is not readable", "Nothing was written. Check that the Moot's door and kmoot are of one release.", err)
	}
	scope := crewscope.Scope{Namespace: o.namespace}
	res := crewmemory.FromStore(o.namespace, scopePerson, personRef, storeFacts(got.Facts))
	exp, files, err := ompi.ExportFiles(res, scope, false, ompi.Options{ExportedAt: now, Origin: o.origin})
	if err != nil {
		return clierr.New("could not build the memory export", nothingWritten, err)
	}
	for _, s := range exp.Skipped {
		if _, err := fmt.Fprintf(stdout, "left out %q: %s\n", clean(s.Key), clean(s.Reason)); err != nil {
			return err
		}
	}
	return writeMemoryExport(stdout, files, o)
}

// storeFacts maps the door's facts back to the store's, which the operator's export maps from.
func storeFacts(in []personFact) []mootstore.Fact {
	out := make([]mootstore.Fact, 0, len(in))
	for _, p := range in {
		out = append(out, mootstore.Fact{
			ID: p.Topic + "/" + p.Key, Text: p.Value, Scope: scopePerson,
			Attributes: map[string]string{"topic": p.Topic, "key": p.Key, "learnedBy": p.LearnedBy},
			CreatedAt:  parseTime(p.LearnedAt), UpdatedAt: parseTime(p.LearnedAt), UsedAt: parseTime(p.UsedAt),
		})
	}
	return out
}

// parseTime reads a time the door wrote; an unreadable or empty one is the zero time, which the
// export reports as a fact with no recorded time.
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// explainPersonMemory explains a failed answer of the door's person export.
func explainPersonMemory(ctx context.Context, f *client.Factory, err error, o memoryOptions) error {
	var se *apierrors.StatusError
	if errors.As(err, &se) && se.Status().Code == http.StatusForbidden {
		return clierr.New("the Moot's door does not know you as a person",
			"Your own memory is kept for a person the door has verified. Sign in with: "+loginCommand(o.crew, o.namespace), err)
	}
	return explainGateway(ctx, f, err, o.crew, o.namespace)
}

// nothingWritten is the hint of a memory command that stopped before it wrote.
const nothingWritten = "Nothing was written."
