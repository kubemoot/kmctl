package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory/ompi"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// importRefused is the status of an object the operator did not import, in its receipt.
const importRefused = "refused"

// memoryImportLimit is the most the operator takes in one import.
const memoryImportLimit = 16 << 20

// memoryImportOptions are the flags of kubectl kmoot memory import.
type memoryImportOptions struct {
	scope, file string
	dryRun      bool
}

// importReport is the operator's receipt of an import (OMPI section 3.5.4). It never carries a fact's text.
type importReport struct {
	DryRun bool `json:"dryRun"`
	Counts struct {
		Accepted   int `json:"accepted"`
		Merged     int `json:"merged"`
		Replaced   int `json:"replaced"`
		Refused    int `json:"refused"`
		Tombstones int `json:"tombstones"`
	} `json:"counts"`
	Results []struct {
		Identifier string `json:"identifier"`
		Status     string `json:"status"`
		Reason     string `json:"reason"`
	} `json:"results"`
}

// memoryImport is the path segments of the operator's memory import of a crew, of the way the reports
// are reached.
func (r reportRoutes) memoryImport(namespace, crew string) []string {
	if r.aggregated {
		return []string{pathNamespaces, namespace, pathCrews, crew, pathMemoryImport}
	}
	return []string{pathMemoryImport, namespace, crew}
}

func newMemoryImportCommand(f *client.Factory) *cobra.Command {
	var o memoryImportOptions
	cmd := &cobra.Command{
		Use:         "import CREW",
		Annotations: changesState(),
		Short:       "Add the facts of an OMPI export to a crew's or the Moot's memory",
		Long: fmt.Sprintf(`Read an export in the interchange format of the Open Memory Protocol Initiative (OMPI)
exchange-and-runtime working spec v%s and add its facts to one scope: the memory of CREW, or with
--scope moot the Moot's, which every crew of the namespace shares. -f names what to import: the
zip or the directory "kubectl kmoot memory export" writes, or a zip or JSON file of another system that
follows the spec. The Kubemoot operator reads it and answers one line per object, and kmoot prints
the counts and each refusal.

Every object is checked against the spec's required fields. A memory that a tombstone in the
same export says was forgotten is not restored. What the Moot's data rule refuses is refused with
its reason: a credential, an expired memory, a person named as a contributor while the Moot keeps
nothing about people. A fact is accepted when it is new, merged when the scope already holds the
same text under the same topic and key, and replaced when it holds other text. Importing the same
export twice changes nothing. Contributors are kept only as pseudonymous ids.

--dry-run asks the operator to read the scope and report what would happen, and writes nothing.
You need update on the Crew, or on the Moot with --scope moot. A person's own memory is imported
through the Moot's door, which has verified who they are, so --scope person is refused here.`, ompi.SpecVersion),
		Example: `  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot --dir ./pilot-memory
  kubectl kmoot memory import homelab-pilot -n crew-homelab-pilot -f ./pilot-memory --dry-run
  kubectl kmoot memory import homelab-pilot -n crew-homelab-pilot -f ./pilot-memory
  kubectl kmoot memory import homelab-pilot -n crew-homelab-pilot --scope moot -f moot-memory.zip`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := newImportTarget(f, args[0], o.scope)
			if err != nil {
				return err
			}
			body, contentType, err := readImportInput(o.file)
			if err != nil {
				return err
			}
			return runMemoryImport(cmd, f, t, body, contentType, o.dryRun)
		},
	}
	fl := cmd.Flags()
	fl.StringVarP(&o.file, "file", "f", "", "The export to import: a zip, a JSON file or an export directory (required)")
	fl.StringVar(&o.scope, "scope", scopeCrew, "Whose memory: crew or moot (person is refused: it goes through the Moot's door)")
	addDryRunFlag(cmd, &o.dryRun)
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

// newImportTarget checks the names and the scope an import was given.
func newImportTarget(f *client.Factory, crew, scope string) (memoryTarget, error) {
	if scope == scopePerson {
		return memoryTarget{}, usageError{errors.New("--scope person is refused: a person imports their own memory through the Moot's door, which has verified who they are, and the door does not offer that yet")}
	}
	return newMemoryTarget(f, crew, scope, "", "")
}

// readImportInput reads what -f names, as the body of the request and its content type. A directory is
// checked and packed into the zip the operator reads; a file is sent as it is, and the operator checks it.
func readImportInput(file string) ([]byte, string, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, "", usageError{err}
	}
	if info.IsDir() {
		return packExportDir(file)
	}
	if info.Size() > memoryImportLimit {
		return nil, "", usageError{fmt.Errorf("%s is larger than the %d MiB the operator takes in one import", file, memoryImportLimit>>20)}
	}
	raw, err := os.ReadFile(file) // #nosec G304 -- the file is the one the person named with -f
	if err != nil {
		return nil, "", usageError{err}
	}
	if strings.HasPrefix(string(raw), "PK\x03\x04") {
		return raw, "application/zip", nil
	}
	return raw, "application/json", nil
}

// errImportTooLarge is the refusal of an export directory above the operator's limit.
var errImportTooLarge = errors.New("holds more than the operator takes in one import")

// packExportDir reads an export directory (manifest.json, memories/*.json and any markdown/ projection),
// checks every document against the spec's schema and packs the manifest and the memories into a zip.
func packExportDir(dir string) ([]byte, string, error) {
	files, err := readExportDir(dir)
	if errors.Is(err, errImportTooLarge) {
		return nil, "", usageError{fmt.Errorf("%s holds more than the %d MiB the operator takes in one import", dir, memoryImportLimit>>20)}
	}
	if err != nil {
		return nil, "", usageError{err}
	}
	for name := range files {
		if strings.HasPrefix(name, ompi.MarkdownDir+"/") {
			delete(files, name) // the operator keeps the interchange form only
		}
	}
	if _, err := checkMemoryFiles(files); err != nil {
		return nil, "", clierr.New(dir+" is not a valid OMPI export", "Nothing was sent. Export one with: kubectl kmoot memory export CREW --dir DIR", err)
	}
	zipped, err := ompi.Archive(files)
	if err != nil {
		return nil, "", err
	}
	return zipped, "application/zip", nil
}

// readExportDir reads every file under dir by its path relative to it, never more than the import limit
// in all. A file that is not a regular one (a link, a pipe) is refused rather than followed.
func readExportDir(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	budget := int64(memoryImportLimit)
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := readExportFile(p, d, &budget)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	})
	return files, err
}

// readExportFile reads one regular file of an export directory out of what is left of the budget, and
// checks the size before it reads, so a huge file is never loaded.
func readExportFile(p string, d os.DirEntry, budget *int64) ([]byte, error) {
	info, err := d.Info()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	if info.Size() > *budget {
		return nil, errImportTooLarge
	}
	raw, err := os.ReadFile(p) // #nosec G304 -- walks the directory the person named with -f
	if err != nil {
		return nil, err
	}
	*budget -= int64(len(raw))
	return raw, nil
}

// runMemoryImport sends the export to the operator and prints its receipt.
func runMemoryImport(cmd *cobra.Command, f *client.Factory, t memoryTarget, body []byte, contentType string, dryRun bool) error {
	ctx := cmd.Context()
	rc, routes, stop, err := memoryReports(ctx, f, t)
	if err != nil {
		return err
	}
	defer stop()
	raw, err := rc.Post().Suffix(routes.memoryImport(t.namespace, t.crew)...).
		Param("scope", t.scope).Param("dryRun", fmt.Sprint(dryRun)).
		SetHeader("Content-Type", contentType).Body(body).DoRaw(ctx)
	if err != nil {
		return explainMemoryImport(err, routes, t)
	}
	return printImportReport(cmd.OutOrStdout(), raw, t)
}

// printImportReport prints the counts, then each refused object with its reason.
func printImportReport(w io.Writer, raw []byte, t memoryTarget) error {
	var rep importReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return clierr.New("the operator's answer to the import is not readable",
			"The memory may have been changed; check with: kubectl kmoot memory export "+t.crew+" --report --scope "+t.scope+" -n "+t.namespace, err)
	}
	for _, r := range rep.Results {
		if r.Status != importRefused {
			continue
		}
		if _, err := fmt.Fprintf(w, "refused %q: %s\n", clean(r.Identifier), clean(r.Reason)); err != nil {
			return err
		}
	}
	c := rep.Counts
	line := fmt.Sprintf("%d accepted, %d merged, %d replaced, %d refused, %d tombstones honored into %s", c.Accepted, c.Merged, c.Replaced, c.Refused, c.Tombstones, t.owner())
	if rep.DryRun {
		line += " (dry run: nothing was changed)"
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

// explainMemoryImport explains a failed import by the operator's HTTP status.
func explainMemoryImport(err error, routes reportRoutes, t memoryTarget) error {
	var se *apierrors.StatusError
	if errors.As(err, &se) {
		text := clean(statusText(se))
		switch int(se.Status().Code) {
		case http.StatusRequestEntityTooLarge:
			return clierr.New("the operator refused the import: "+text, "Split the export, or import one scope's export at a time.", err)
		case http.StatusUnprocessableEntity:
			return clierr.New("the operator does not read this export: "+text,
				"Check that the export and kmoot follow the same OMPI spec version; "+ompi.SpecVersion+" is the one kmoot writes.", err)
		}
	}
	return explainMemoryChange(err, routes, t, "import")
}
