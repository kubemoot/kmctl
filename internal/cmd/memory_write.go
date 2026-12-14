package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kubemoot/operator/pkg/crewscope"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

// factNamePattern is what a topic and a key may be: the operator refuses anything else, so kmoot
// refuses it first, before it calls.
var factNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// maxFactBody is the most the operator takes in one write.
const maxFactBody = 64 << 10

// memoryWriteOptions are the flags the memory commands that change facts share.
type memoryWriteOptions struct {
	scope, fromFile string
	dryRun, yes     bool
}

// memoryTarget is the fact, or the whole scope, a memory command changes.
type memoryTarget struct {
	namespace, crew, scope string
	topic, key             string
}

// fact is "topic/key", for messages.
func (t memoryTarget) fact() string { return t.topic + "/" + t.key }

// owner names what holds the memory, for messages.
func (t memoryTarget) owner() string {
	if t.scope == scopeMoot {
		return "the Moot of namespace " + t.namespace
	}
	return "crew " + t.crew + " in namespace " + t.namespace
}

// right is the access the operator checks for a change, as kubectl auth can-i writes it.
func (t memoryTarget) right() (what, can string) {
	if t.scope == scopeMoot {
		return "update on the Moot (moots.kubemoot.ai/moot) in " + t.namespace,
			"kubectl auth can-i update moots.kubemoot.ai/moot -n " + t.namespace
	}
	return "update on the Crew " + t.crew + " in " + t.namespace,
		"kubectl auth can-i update crews.kubemoot.ai/" + t.crew + " -n " + t.namespace
}

// memoryFact is the path segments of the operator's route for one fact, of the way the reports
// are reached.
func (r reportRoutes) memoryFact(t memoryTarget) []string {
	if r.aggregated {
		return []string{pathNamespaces, t.namespace, pathCrews, t.crew, pathMemory, t.topic, t.key}
	}
	return []string{pathMemory, t.namespace, t.crew, "facts", t.topic, t.key}
}

// memoryAll is the path segments of the operator's route for a whole scope.
func (r reportRoutes) memoryAll(t memoryTarget) []string {
	if r.aggregated {
		return []string{pathNamespaces, t.namespace, pathCrews, t.crew, pathMemory}
	}
	return []string{pathMemory, t.namespace, t.crew}
}

// memoryForbiddenHint adds what a change needs on the aggregated report API itself: the API server
// refuses a caller without it before the operator is reached. The verb is update for add and edit,
// delete for delete and clear and create for an import.
func (r reportRoutes) memoryForbiddenHint(t memoryTarget, action string) string {
	if !r.aggregated {
		return ""
	}
	verb, resource := "update", pathMemory
	switch action {
	case verbDelete, "clear":
		verb = verbDelete
	case "import":
		verb, resource = "create", pathMemoryImport
	}
	return ". Through the report API it also needs " + verb + " on crews/" + resource + " in the reports.kubemoot.ai group, " +
		"which the operator chart's reports-api ClusterRole grants; check with: kubectl auth can-i " + verb +
		" crews.reports.kubemoot.ai/" + t.crew + "/" + resource + " -n " + t.namespace
}

// newMemoryTarget checks the names and the scope a write command was given.
func newMemoryTarget(f *client.Factory, crew, scope, topic, key string) (memoryTarget, error) {
	t := memoryTarget{namespace: f.Namespace(), crew: crew, scope: scope, topic: topic, key: key}
	if _, err := crewscope.New(t.namespace, crew); err != nil {
		return t, usageError{err}
	}
	switch scope {
	case scopeCrew, scopeMoot:
	case scopePerson:
		return t, usageError{errors.New("--scope person is refused: a person's memory is theirs, and only they erase it through the Moot's door")}
	default:
		return t, usageError{fmt.Errorf("--scope is crew or moot, not %q", scope)}
	}
	return t, nil
}

// checkFactNames refuses a topic or a key the operator would refuse.
func checkFactNames(t memoryTarget) error {
	for _, n := range []struct{ what, v string }{{"topic", t.topic}, {"key", t.key}} {
		if !factNamePattern.MatchString(n.v) {
			return usageError{fmt.Errorf("the %s %q is not allowed: a topic and a key are 1 to 64 letters, digits, dots, hyphens or underscores, starting with a letter or digit", n.what, n.v)}
		}
	}
	return nil
}

// memoryReports opens the operator's reports as the caller, for a change to the target's memory.
func memoryReports(ctx context.Context, f *client.Factory, t memoryTarget) (rest.Interface, reportRoutes, func(), error) {
	return openReport(ctx, f, conversationExportOptions{
		crew: t.crew, namespace: t.namespace, opNamespace: defaultOperatorNamespace, opService: defaultReportService,
	})
}

func addMemoryWriteCommands(parent *cobra.Command, f *client.Factory) {
	parent.AddCommand(newMemoryPutCommand(f, true), newMemoryPutCommand(f, false),
		newMemoryDeleteCommand(f), newMemoryClearCommand(f))
}

// putSpec is how add and edit differ.
type putSpec struct {
	use, short, long, example, mode, past string
}

func newPutSpec(add bool) putSpec {
	if add {
		return putSpec{"add CREW TOPIC KEY [VALUE]", "Add a fact to a crew's or the Moot's memory",
			`Add a fact under TOPIC and KEY to the memory of CREW, or to the Moot's with --scope moot,
which every crew of the namespace shares. It fails when that fact already exists; replace an
existing one with "kubectl kmoot memory edit". The value is the VALUE argument, or the content of
--from-file (- reads stdin).`,
			`  kubectl kmoot memory add homelab-pilot hardware gpu0 "RTX 5090, 32 GiB" -n crew-homelab-pilot
  kubectl kmoot memory add homelab-pilot notes rack --from-file rack.txt -n crew-homelab-pilot
  kubectl kmoot memory add homelab-pilot policy backups "restores are tested monthly" --scope moot -n crew-homelab-pilot`,
			"add", "added"}
	}
	return putSpec{"edit CREW TOPIC KEY [VALUE]", "Change a fact in a crew's or the Moot's memory",
		`Replace the value of a fact the memory already holds, under TOPIC and KEY. It fails when
the fact does not exist; add one with "kubectl kmoot memory add". The value is the VALUE argument, or the
content of --from-file (- reads stdin).`,
		`  kubectl kmoot memory edit homelab-pilot hardware gpu0 "RTX 5090, 32 GiB, water cooled" -n crew-homelab-pilot
  echo "new text" | kubectl kmoot memory edit homelab-pilot notes rack --from-file - -n crew-homelab-pilot`,
		"edit", "changed"}
}

func newMemoryPutCommand(f *client.Factory, add bool) *cobra.Command {
	var o memoryWriteOptions
	sp := newPutSpec(add)
	cmd := &cobra.Command{
		Use: sp.use, Short: sp.short, Example: sp.example,
		Annotations: changesState(),
		Long: sp.long + `

A topic and a key are 1 to 64 letters, digits, dots, hyphens or underscores, starting with a letter
or digit. Agents read and trust facts, so the store refuses a value that holds a credential (a bearer
token, an API key, a password in a URL, a private key header) and kmoot prints the reason; there is
no way around it. The fact is recorded as written by "administrator", and the change is audited
without its text. You need update on the Crew, or on the Moot with --scope moot. Nothing is sent
with --dry-run.`,
		Args:              cobra.RangeArgs(3, 4),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := newMemoryTarget(f, args[0], o.scope, args[1], args[2])
			if err != nil {
				return err
			}
			if err := checkFactNames(t); err != nil {
				return err
			}
			value, err := factValue(cmd.InOrStdin(), args, o.fromFile)
			if err != nil {
				return err
			}
			return runMemoryPut(cmd, f, t, value, sp, o.dryRun)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.scope, "scope", scopeCrew, scopeUsage)
	fl.StringVar(&o.fromFile, "from-file", "", "Read the value from this file (- for stdin) instead of the VALUE argument")
	addDryRunFlag(cmd, &o.dryRun)
	return cmd
}

// runMemoryPut sends one fact to the operator.
func runMemoryPut(cmd *cobra.Command, f *client.Factory, t memoryTarget, value string, sp putSpec, dryRun bool) error {
	w := cmd.OutOrStdout()
	body, err := json.Marshal(map[string]any{"text": value, "attributes": map[string]string{}})
	if err != nil {
		return err
	}
	if len(body) > maxFactBody {
		return usageError{fmt.Errorf("the value is too large: the operator takes at most %d KiB in one write", maxFactBody>>10)}
	}
	if dryRun {
		_, err := fmt.Fprintf(w, "fact %s of %s would be %s\n", t.fact(), t.owner(), sp.past)
		return err
	}
	ctx := cmd.Context()
	rc, routes, stop, err := memoryReports(ctx, f, t)
	if err != nil {
		return err
	}
	defer stop()
	_, err = rc.Put().Suffix(routes.memoryFact(t)...).Param("scope", t.scope).Param("mode", sp.mode).
		SetHeader("Content-Type", "application/json").Body(body).DoRaw(ctx)
	if err != nil {
		return explainMemoryChange(err, routes, t, sp.mode)
	}
	_, err = fmt.Fprintf(w, "fact %s of %s %s\n", t.fact(), t.owner(), sp.past)
	return err
}

// factValue is the value to store: the fourth argument, or the content of the file.
func factValue(stdin io.Reader, args []string, fromFile string) (string, error) {
	if (len(args) == 4) == (fromFile != "") {
		return "", usageError{errors.New("give the value as the VALUE argument or with --from-file, not both and not neither")}
	}
	value := ""
	if len(args) == 4 {
		value = args[3]
	} else {
		raw, err := readValueFile(stdin, fromFile)
		if err != nil {
			return "", err
		}
		value = strings.TrimRight(raw, "\r\n")
	}
	if strings.TrimSpace(value) == "" {
		return "", usageError{errors.New("the value is empty")}
	}
	return value, nil
}

func readValueFile(stdin io.Reader, path string) (string, error) {
	in := stdin
	if path != "-" {
		fh, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer func() { _ = fh.Close() }()
		in = fh
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxFactBody+1))
	return string(raw), err
}

func newMemoryDeleteCommand(f *client.Factory) *cobra.Command {
	var o memoryWriteOptions
	cmd := &cobra.Command{
		Use:         "delete CREW TOPIC KEY",
		Annotations: changesState(),
		Short:       "Delete one fact from a crew's or the Moot's memory",
		Long: `Delete the fact the memory of CREW, or the Moot's with --scope moot, holds under TOPIC and
KEY. It fails when there is no such fact. It asks first unless --yes is given, and sends nothing
with --dry-run. You need update on the Crew, or on the Moot with --scope moot. The change is
audited without the fact's text.`,
		Example: `  kubectl kmoot memory delete homelab-pilot hardware gpu0 -n crew-homelab-pilot
  kubectl kmoot memory delete homelab-pilot hardware gpu0 --yes -n crew-homelab-pilot
  kubectl kmoot memory delete homelab-pilot policy backups --scope moot --dry-run -n crew-homelab-pilot`,
		Args:              cobra.ExactArgs(3),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := newMemoryTarget(f, args[0], o.scope, args[1], args[2])
			if err != nil {
				return err
			}
			if err := checkFactNames(t); err != nil {
				return err
			}
			return runMemoryDelete(cmd, f, t, o)
		},
	}
	cmd.Flags().StringVar(&o.scope, "scope", scopeCrew, scopeUsage)
	addDryRunFlag(cmd, &o.dryRun)
	addYesFlag(cmd, &o.yes)
	return cmd
}

func runMemoryDelete(cmd *cobra.Command, f *client.Factory, t memoryTarget, o memoryWriteOptions) error {
	w := cmd.OutOrStdout()
	if o.dryRun {
		_, err := fmt.Fprintf(w, "fact %s of %s would be deleted\n", t.fact(), t.owner())
		return err
	}
	if err := confirmChange(cmd, o.yes, "Delete fact "+t.fact()+" of "+t.owner()+"?"); err != nil {
		return err
	}
	ctx := cmd.Context()
	rc, routes, stop, err := memoryReports(ctx, f, t)
	if err != nil {
		return err
	}
	defer stop()
	if _, err := rc.Delete().Suffix(routes.memoryFact(t)...).Param("scope", t.scope).DoRaw(ctx); err != nil {
		return explainMemoryChange(err, routes, t, verbDelete)
	}
	_, err = fmt.Fprintf(w, "fact %s of %s deleted\n", t.fact(), t.owner())
	return err
}

func newMemoryClearCommand(f *client.Factory) *cobra.Command {
	var o memoryWriteOptions
	cmd := &cobra.Command{
		Use:         "clear CREW",
		Annotations: changesState(),
		Short:       "Delete every fact of a crew's or the Moot's memory",
		Long: `Delete every fact of one scope: the memory of CREW, or with --scope moot the Moot's, which every
crew of the namespace shares. A crew of the same name in another namespace, and a crew whose
name only starts with this one, keep their facts, and a person's facts are never touched. This
cannot be undone: export the memory first with "kubectl kmoot memory export" to keep a copy. It asks first
unless --yes is given, and sends nothing with --dry-run. You need update on the Crew, or on the
Moot with --scope moot. The change is audited without the facts' text.`,
		Example: `  kubectl kmoot memory export homelab-pilot -n crew-homelab-pilot && kubectl kmoot memory clear homelab-pilot -n crew-homelab-pilot
  kubectl kmoot memory clear homelab-pilot --scope moot --yes -n crew-homelab-pilot
  kubectl kmoot memory clear homelab-pilot --dry-run -n crew-homelab-pilot`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := newMemoryTarget(f, args[0], o.scope, "", "")
			if err != nil {
				return err
			}
			return runMemoryClear(cmd, f, t, o)
		},
	}
	cmd.Flags().StringVar(&o.scope, "scope", scopeCrew, scopeUsage)
	addDryRunFlag(cmd, &o.dryRun)
	addYesFlag(cmd, &o.yes)
	return cmd
}

func runMemoryClear(cmd *cobra.Command, f *client.Factory, t memoryTarget, o memoryWriteOptions) error {
	w := cmd.OutOrStdout()
	if o.dryRun {
		_, err := fmt.Fprintf(w, "every fact of %s would be deleted\n", t.owner())
		return err
	}
	q := "Delete every fact of " + t.owner() + "? This cannot be undone."
	if err := confirmChange(cmd, o.yes, q); err != nil {
		return err
	}
	ctx := cmd.Context()
	rc, routes, stop, err := memoryReports(ctx, f, t)
	if err != nil {
		return err
	}
	defer stop()
	raw, err := rc.Delete().Suffix(routes.memoryAll(t)...).Param("scope", t.scope).DoRaw(ctx)
	if err != nil {
		return explainMemoryChange(err, routes, t, "clear")
	}
	var res struct {
		Facts int `json:"facts"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return clierr.New("the operator's answer to the clear is not readable",
			"The memory may have been cleared; check with: kubectl kmoot memory export "+t.crew+" --report --scope "+t.scope+" -n "+t.namespace, err)
	}
	if res.Facts == 0 {
		_, err = fmt.Fprintf(w, "%s holds no facts\n", t.owner())
		return err
	}
	_, err = fmt.Fprintf(w, "%d fact(s) of %s cleared\n", res.Facts, t.owner())
	return err
}

// explainMemoryChange explains a failed change of memory by the operator's HTTP status.
func explainMemoryChange(err error, routes reportRoutes, t memoryTarget, action string) error {
	var se *apierrors.StatusError
	if !errors.As(err, &se) {
		return err
	}
	text := clean(statusText(se))
	switch int(se.Status().Code) {
	case http.StatusUnauthorized:
		return routes.unauthorized(err)
	case http.StatusForbidden:
		right, can := t.right()
		return clierr.New(fmt.Sprintf("you are not allowed to change the memory of %s: it takes %s", t.owner(), right),
			"Check yours with: "+can+routes.memoryForbiddenHint(t, action), err)
	case http.StatusBadRequest:
		return usageError{errors.New(text)}
	case http.StatusConflict:
		return clierr.New("the fact already exists: "+t.fact()+" of "+t.owner(), `Replace it with "kubectl kmoot memory edit".`, err)
	case http.StatusNotFound:
		return explainMemoryNotFound(err, t, action)
	case http.StatusUnprocessableEntity:
		return clierr.New("the store refused the fact, nothing was stored: "+text,
			"Agents read and repeat facts, so a value that holds a credential, or is too large, is refused. Change the value.", err)
	}
	return explainMemoryServer(err, se, t, text)
}

func explainMemoryNotFound(err error, t memoryTarget, action string) error {
	if action == "clear" {
		return clierr.New("the operator does not know "+t.owner(), "Check the crew name and the namespace with: kubectl kmoot crew list -n "+t.namespace, err)
	}
	return clierr.New("no such fact: "+t.fact()+" of "+t.owner(),
		`See what the memory holds with "kubectl kmoot memory export", or add the fact with "kubectl kmoot memory add". If the fact is there, check the crew name and the namespace.`, err)
}

// explainMemoryServer explains the operator's 502 and 503. The audit-trail 502 is told apart by its
// message: the change was made then, and in the others it was not.
func explainMemoryServer(err error, se *apierrors.StatusError, t memoryTarget, text string) error {
	switch int(se.Status().Code) {
	case http.StatusBadGateway:
		if strings.Contains(text, "could not be recorded") {
			return clierr.New("the change to the memory of "+t.owner()+" WAS made, but it could not be recorded in the audit trail",
				"Do not repeat it. Tell the person who runs the Moot store, and see the operator's logs with: kubectl logs -n "+defaultOperatorNamespace+operatorDeploy, err)
		}
		return clierr.New("the operator could not reach the Moot store, so nothing was changed: "+text,
			"The store may be down; see the operator's logs with: kubectl logs -n "+defaultOperatorNamespace+operatorDeploy, err)
	case http.StatusServiceUnavailable:
		return clierr.New("the operator cannot change memory: "+text,
			"The namespace's Moot store may not be configured; check the Moots you may see with: kubectl kmoot moot list", err)
	}
	return clierr.New("the operator could not change the memory: "+text, "See the operator's logs with: kubectl logs -n "+defaultOperatorNamespace+operatorDeploy, err)
}

// scopeUsage is the help of the --scope flag.
const scopeUsage = "Whose memory: crew or moot"

// operatorDeploy ends the kubectl logs command that shows the operator's log.
const operatorDeploy = " deploy/kubemoot-operator"
