package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"

	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// UninstallOptions are the answers given up front to kubectl kmoot uninstall.
type UninstallOptions struct {
	Context       string        // --context: the install to remove (needed when several are recorded)
	PlanOnly      bool          // --plan: print what would be removed and stop
	Yes           bool          // --yes: do not ask before running the plan
	KeepCluster   bool          // --keep-cluster: empty a kind cluster kmoot made but keep the cluster
	IncludeOthers bool          // --include-others: also delete Moots the install did not create
	Timeout       time.Duration // --timeout: the safety net for each deletion

	discovered bool // there is no record: the plan is built from labelled objects
}

// Action is one line of the uninstall plan.
type Action struct {
	Verb string
	Args []string
}

func (a Action) String() string { return strings.TrimSpace(a.Verb + " " + strings.Join(a.Args, " ")) }

// Plan is what the record says to remove, in the order it is removed: the starter crew and the Moot (the
// operator's finalizers remove the namespace), the Helm releases (the operator first, it must outlive the
// objects it tidies up), the Ollama manifest, the trust Secret, the CRDs, the namespaces the install made,
// and last the kind cluster, only when the install created it. A cluster the install created is deleted
// whole instead. Nothing is planned that the record does not hold. otherMoots are the Moots in the cluster
// the record does not name: deleting the CRDs would delete them, so they stop the plan unless includeOthers.
func (r *Record) Plan(o UninstallOptions, otherMoots []string) ([]Action, error) {
	if r.Get(keyClusterCreated) == recordTrue && r.Get(keyKindName) == "" {
		return nil, stop("the record says kmoot created a kind cluster but names none. Nothing was changed.", staleRecordHint(r.Path))
	}
	if r.Get(keyClusterCreated) == recordTrue && !o.KeepCluster {
		plan := append([]Action{{verbDeleteKindCluster, []string{r.Get(keyKindName)}}}, r.copyActions()...)
		return append(append(plan, r.keepFileActions()...), Action{Verb: verbForgetRecord}), nil
	}
	if len(otherMoots) > 0 && !o.IncludeOthers {
		return nil, stop("Moots the install did not create exist: "+strings.Join(otherMoots, ", ")+". Deleting the CRDs would delete them. Nothing was changed.",
			"Remove them first, or pass --include-others.")
	}
	var plan []Action
	for _, m := range otherMoots {
		plan = append(plan, Action{verbDeleteMoot, []string{m}})
	}
	for _, m := range r.All(keyMoot) {
		plan = append(plan, Action{verbDeleteCrew, []string{m}}, Action{verbDeleteMoot, []string{m}})
	}
	plan = append(plan, r.modelActions()...)
	plan = append(plan, r.copyActions()...)
	plan = append(plan, r.releaseActions()...)
	plan = append(plan, r.clusterScopedActions()...)
	for _, ns := range r.All(keyNamespace) {
		plan = append(plan, Action{verbDeleteNS, []string{ns}})
	}
	return append(append(plan, r.keepFileActions()...), Action{Verb: verbForgetRecord}), nil
}

// modelActions remove what the model file made: its Models, then its ModelServer.
func (r *Record) modelActions() []Action {
	var out []Action
	for _, m := range r.All(keyModel) {
		out = append(out, Action{"delete-model", []string{m}})
	}
	for _, s := range r.All(keyModelServer) {
		out = append(out, Action{"delete-modelserver", []string{s}})
	}
	return out
}

// copyActions delete the copy of a model, with its context window, that the install created in Ollama. Only
// the copy: the model it was made from is never in the record, so it is never deleted.
func (r *Record) copyActions() []Action {
	var out []Action
	for _, c := range r.All(keyModelCopy) {
		out = append(out, Action{verbDeleteOllama, []string{c, r.Get(keyModelCopyHost)}})
	}
	return out
}

// keepFileActions list the model file: it stays, and the output says so.
func (r *Record) keepFileActions() []Action {
	var out []Action
	for _, f := range r.All(keyModelFile) {
		out = append(out, Action{verbKeepFile, []string{f}})
	}
	return out
}

func (r *Record) releaseActions() []Action {
	rels := r.All(keyRelease)
	slices.SortStableFunc(rels, func(a, b string) int {
		return operatorFirst(a) - operatorFirst(b)
	})
	var out []Action
	for _, rel := range rels {
		name, ns, _ := strings.Cut(rel, "/")
		out = append(out, Action{"uninstall-release", []string{name, ns}})
	}
	return out
}

func operatorFirst(rel string) int {
	if strings.HasPrefix(rel, "kubemoot-operator/") {
		return 0
	}
	return 1
}

func (r *Record) clusterScopedActions() []Action {
	var out []Action
	for _, m := range r.All(keyManifest) {
		out = append(out, Action{"delete-manifest", []string{m}})
	}
	for _, s := range r.All(keySecret) {
		ns, name, _ := strings.Cut(s, "/")
		out = append(out, Action{"delete-secret", []string{ns, name}})
	}
	for _, g := range r.All(keyCRDGroup) {
		out = append(out, Action{"delete-crds", []string{g}})
	}
	return out
}

// Uninstaller removes what an install recorded, and nothing else.
type Uninstaller struct {
	D    *Deps
	UI   *UI
	O    UninstallOptions
	gone bool // the recorded context is no longer in the kubeconfig
	// copies are the configured models Ollama could not remove, for the next steps to say how to.
	copies []string
	// cluster is the recorded cluster, read for the cleanup hook's pod; nil when it is gone.
	cluster Cluster
	// hookNote is what to say at the end when the cleanup hook could not pull its image.
	hookNote string
}

// findRecord picks the record to remove: the one for --context, or the only one there is.
func (u *Uninstaller) findRecord() (*Record, error) {
	for _, t := range []string{toolKubectl, toolHelm} {
		if !u.D.Have(t) {
			return nil, stop("Missing tool: "+t+". Nothing was changed.", "Install "+t+" and run kubectl kmoot uninstall again.")
		}
	}
	if u.O.Context != "" {
		return u.recordFor(u.O.Context)
	}
	recs, err := FindRecords(u.D.StateDir)
	if err != nil {
		return nil, err
	}
	switch len(recs) {
	case 0:
		return nil, stop(fmt.Sprintf("no record of an install in %s. Nothing was changed.", u.D.StateDir), "Name the context with --context if you expect one.")
	case 1:
		return recs[0], nil
	}
	names := make([]string, 0, len(recs))
	for _, r := range recs {
		names = append(names, "  "+r.Get(keyContext))
	}
	return nil, stop(fmt.Sprintf("installs are recorded in %d contexts. Nothing was changed.", len(recs)), "Name one with --context:\n"+strings.Join(names, "\n"))
}

// recordFor loads the record of one context, checking it is that context's: file names are sanitised, so
// two context names can share one.
func (u *Uninstaller) recordFor(contextName string) (*Record, error) {
	rec, err := LoadRecord(RecordPath(u.D.StateDir, contextName))
	if err != nil {
		return nil, err
	}
	if !rec.Exists() {
		// No record: the plan is built from the objects that carry the install's label, and every deletion
		// is asked about, --yes or not.
		u.O.discovered = true
		mem := &Record{}
		return mem, errors.Join(mem.Add(keyContext, contextName), mem.Add(keyClusterCreated, "false"))
	}
	if rec.Get(keyContext) != contextName {
		return nil, stop(fmt.Sprintf("the record %s is for context %s, not %s. Nothing was changed.", rec.Path, rec.Get(keyContext), contextName), "Name the recorded context.")
	}
	return rec, nil
}

// Run plans the removal, shows the plan, asks, and runs it.
func (u *Uninstaller) Run(ctx context.Context) error {
	rec, err := u.findRecord()
	if err != nil {
		return err
	}
	u.title(rec.Get(keyContext))
	tmp, err := u.D.TempDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	runner, others, err := u.selectCluster(ctx, rec, rec.Get(keyContext), tmp)
	if errors.Is(err, errNothingToRemove) {
		return nil
	}
	if err != nil {
		return err
	}
	plan, err := rec.Plan(u.O, others)
	if err != nil {
		return err
	}
	if err := u.showAndConfirm(rec, plan); err != nil || u.O.PlanOnly || u.nothingFound(rec, plan) {
		return err
	}
	return u.removing(ctx, runner, rec, plan)
}

// deleteCopy removes the configured model (never its base) from the Ollama it was made on. Ollama not answering is said, not fatal: the
// rest of the uninstall goes on.
func (u *Uninstaller) deleteCopy(ctx context.Context, name, host string) error {
	if host == "" {
		u.copies = append(u.copies, name)
		return nil
	}
	if err := u.D.DeleteOllamaModel(ctx, host, name); err != nil {
		u.copies = append(u.copies, name)
	}
	return nil
}

// timeoutHint names the flag that raises the deletion timeout when a deletion ran out of time.
func (u *Uninstaller) timeoutHint(err error) string {
	if msg := err.Error(); strings.Contains(msg, "timed out") || strings.Contains(msg, "timeout") {
		return fmt.Sprintf(" (a deletion waited %s; raise --timeout if the cluster is slow)", u.O.timeoutArg())
	}
	return ""
}

// nothingFound is true for a run with no record that found no labelled object: there is nothing to delete.
func (u *Uninstaller) nothingFound(rec *Record, plan []Action) bool {
	if !u.O.discovered || len(plan) != 1 {
		return false
	}
	u.UI.blank()
	u.UI.Text(sectionIndent, "Nothing to remove: kmoot has not installed Kubemoot in "+rec.Get(keyContext)+".")
	return true
}

// showAndConfirm prints the plan and, unless it is only a plan, asks before anything is deleted.
func (u *Uninstaller) showAndConfirm(rec *Record, plan []Action) error {
	if u.O.discovered && len(plan) == 1 {
		return nil
	}
	contextName := rec.Get(keyContext)
	if u.D.Notice == nil {
		u.D.Notice = u.UI.Notice
	}
	notePathTools(u.D, uninstallTools(plan))
	u.UI.Section("What the uninstall will do", append(planRows(plan, rec), u.UI.noticeRows()...)...)
	if u.O.PlanOnly {
		return nil
	}
	asks := !u.O.Yes || u.gone || u.O.discovered
	u.UI.blank()
	if err := u.confirm(contextName); err != nil {
		return err
	}
	if asks {
		u.UI.Text(sectionIndent, "Confirmed: remove Kubemoot from "+contextName)
	} else {
		u.UI.Text(sectionIndent, "Confirmed with --yes")
	}
	return nil
}

// selectCluster points the commands at the recorded context through a private kubeconfig and checks it
// is the cluster the record was made against. When the context is gone from the kubeconfig, only a kind
// cluster kmoot made can still be removed, and only when kind itself still lists it.
func (u *Uninstaller) selectCluster(ctx context.Context, rec *Record, contextName, tmp string) (Runner, []string, error) {
	names, _, err := u.D.ContextNames()
	if err != nil {
		return nil, nil, clierr.New("cannot read your kubeconfig", "Check KUBECONFIG.", err)
	}
	if !hasContext(names, contextName) && u.O.discovered {
		return u.noRecordNoContext(ctx, rec, contextName)
	}
	if !hasContext(names, contextName) {
		return u.goneCluster(ctx, rec, contextName)
	}
	path, err := u.D.Kube.Pin(contextName, tmp)
	if err != nil {
		return nil, nil, err
	}
	cluster, err := u.D.Kube.Cluster("", path)
	if err != nil {
		return nil, nil, unreachable(contextName, err)
	}
	runner := u.D.Run.WithKubeconfig(path)
	u.cluster = cluster
	if u.O.discovered {
		return runner, nil, discoverRecord(ctx, runner, rec)
	}
	if err := CheckFingerprint(ctx, rec, cluster); err != nil {
		return nil, nil, err
	}
	others, err := u.otherMoots(ctx, cluster, rec)
	return runner, others, err
}

// errNothingToRemove ends the uninstall of a context that is not there: not a failure.
var errNothingToRemove = errors.New("nothing to remove")

// noRecordNoContext handles a --context that has no record and is not in the kubeconfig: a kind cluster of the
// name behind "kind-NAME" is found and removed, anything else is nothing to remove.
func (u *Uninstaller) noRecordNoContext(ctx context.Context, rec *Record, contextName string) (Runner, []string, error) {
	name, isKind := strings.CutPrefix(contextName, "kind-")
	exists := false
	if isKind && name != "" && u.D.Have(toolKind) {
		var err error
		if exists, err = u.D.kindClusterExists(ctx, name); err != nil {
			return nil, nil, err
		}
	}
	if exists {
		u.O.discovered = false
		found := &Record{Path: rec.Path}
		if err := errors.Join(found.Add(keyContext, contextName), found.Add(keyKindName, name), found.Add(keyClusterCreated, recordTrue)); err != nil {
			return nil, nil, err
		}
		*rec = *found
		return u.goneCluster(ctx, rec, contextName)
	}
	u.UI.blank()
	u.UI.Text(sectionIndent, "Nothing to remove: no context named "+contextName+". To install: "+selfcmd.Name()+" install")
	return nil, nil, errNothingToRemove
}

func (u *Uninstaller) goneCluster(ctx context.Context, rec *Record, contextName string) (Runner, []string, error) {
	kind := rec.Get(keyKindName)
	if kind == "" || rec.Get(keyClusterCreated) != recordTrue {
		return nil, nil, stop(fmt.Sprintf("context %s is not in your kubeconfig, and the record names no kind cluster kmoot created, so there is nothing to remove without it.", contextName), staleRecordHint(rec.Path))
	}
	if !u.D.Have(toolKind) {
		return nil, nil, stop("Removing the kind cluster needs kind, and kmoot has none to fetch for this platform.", "Set KUBEMOOT_KIND to a kind program of your own and run kubectl kmoot uninstall again.")
	}
	exists, err := u.D.kindClusterExists(ctx, kind)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, stop(fmt.Sprintf("context %s is not in your kubeconfig and kind does not list a cluster named %s.", contextName, kind), staleRecordHint(rec.Path))
	}
	u.UI.blank()
	u.UI.Text(sectionIndent, fmt.Sprintf("Context %s is gone from your kubeconfig; kind lists the cluster %s.", contextName, kind))
	u.O.KeepCluster = false
	u.gone = true
	return u.D.Run, nil, nil
}

// otherMoots are the Moots in the cluster the record does not name.
func (u *Uninstaller) otherMoots(ctx context.Context, c Cluster, rec *Record) ([]string, error) {
	moots, err := c.List(ctx, gvrMoot, "")
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return nil, nil // the Moot CRD is gone: no Moots
	}
	if err != nil {
		return nil, clierr.New("cannot list the Moots in the cluster, so cannot tell which are not the install's. Nothing was changed.", "Check you may list moots.kubemoot.ai.", err)
	}
	var out []string
	for i := range moots {
		if name := moots[i].GetName(); !rec.Has(keyMoot, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

func (u *Uninstaller) confirm(contextName string) error {
	ok, err := u.UI.Confirm("proceed", "--yes", "Delete all of the above from context "+contextName+"?", func() bool { return u.O.Yes && !u.gone && !u.O.discovered }, false)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return nil
}

// apply runs one line of the plan.
func (u *Uninstaller) apply(ctx context.Context, r Runner, rec *Record, a Action) error {
	if a.Verb == verbForgetRecord {
		return rec.Forget()
	}
	if a.Verb == verbDeleteOllama {
		return u.deleteCopy(ctx, a.Args[0], a.Args[1])
	}
	if a.Verb == verbUninstallRel {
		return u.uninstallRelease(ctx, r, a.Args, u.O.timeoutArg())
	}
	if a.Verb == verbDeleteCRDs {
		return u.deleteCRDs(ctx, r, a.Args[0], u.O.timeoutArg())
	}
	do, ok := actions[a.Verb]
	if !ok {
		return fmt.Errorf("unknown action %s", a.Verb)
	}
	if a.Verb == verbDeleteKindCluster {
		r = u.D.Run // kind removes the cluster's context from the user's own kubeconfig, not the private copy
	}
	return do(ctx, r, a.Args, u.O.timeoutArg())
}

// DefaultUninstallTimeout is the safety net for each deletion when --timeout and UNINSTALL_TIMEOUT are not
// set, the shell uninstall's default.
const DefaultUninstallTimeout = 600 * time.Second

// timeoutArg is the timeout in the form kubectl and helm take.
func (o UninstallOptions) timeoutArg() string {
	t := o.Timeout
	if t <= 0 {
		t = DefaultUninstallTimeout
	}
	return fmt.Sprintf("%ds", int(t.Seconds()))
}

// actions is what each verb of the plan does; the last argument is the deletion timeout. Each acts only on
// the names its plan line carries.
var actions = map[string]func(ctx context.Context, r Runner, args []string, wait string) error{
	"delete-crew": func(ctx context.Context, r Runner, a []string, wait string) error {
		return deleteCrew(ctx, r, a[0], wait)
	},
	verbDeleteMoot: func(ctx context.Context, r Runner, a []string, wait string) error {
		if !crdExists(ctx, r, "moots."+crdGroup) {
			return nil
		}
		return kubectl(ctx, r, "delete", "moot", a[0], flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)
	},
	"delete-model": func(ctx context.Context, r Runner, a []string, wait string) error {
		return deleteModelObject(ctx, r, "model", a[0], wait)
	},
	"delete-modelserver": func(ctx context.Context, r Runner, a []string, wait string) error {
		return deleteModelObject(ctx, r, "modelserver", a[0], wait)
	},
	"delete-manifest": func(ctx context.Context, r Runner, _ []string, wait string) error {
		if err := kubectl(ctx, r, "delete", "deployment,service", "ollama", "-n", ollamaNS, flagIgnoreNotFound, flagWait, flagTimeoutEq+wait); err != nil {
			return err
		}
		// the models volume goes with the server (a release before it had one has none: ignore-not-found)
		return kubectl(ctx, r, "delete", "pvc", ollamaClaim, "-n", ollamaNS, flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)
	},
	"delete-secret": func(ctx context.Context, r Runner, a []string, _ string) error {
		return kubectl(ctx, r, "delete", "secret", a[1], "-n", a[0], flagIgnoreNotFound)
	},
	"delete-namespace": func(ctx context.Context, r Runner, a []string, wait string) error {
		return kubectl(ctx, r, "delete", "namespace", a[0], flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)
	},
	verbDeleteKindCluster: func(ctx context.Context, r Runner, a []string, _ string) error {
		_, err := r.Run(ctx, "", toolKind, "delete", "cluster", "--name", a[0])
		return err
	},
}

// deleteModelObject deletes one Model or ModelServer of the model file, when the CRDs still exist.
func deleteModelObject(ctx context.Context, r Runner, kind, name, wait string) error {
	if !crdExists(ctx, r, kind+"s."+crdGroup) {
		return nil
	}
	return kubectl(ctx, r, "delete", kind, name, "-n", operatorNS, flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)
}

func kubectl(ctx context.Context, r Runner, args ...string) error {
	_, err := r.Run(ctx, "", toolKubectl, args...)
	return err
}

// deleteCrew removes the crew's objects while the operator is still there to tidy up after them.
func deleteCrew(ctx context.Context, r Runner, ns, wait string) error {
	if !crdExists(ctx, r, "crews."+crdGroup) || !namespaceExists(ctx, r, ns) {
		return nil
	}
	return kubectl(ctx, r, "delete", "crews."+crdGroup+",agents."+crdGroup+",promptmodules."+crdGroup,
		"--all", "-n", ns, flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)
}

// objectsWait bounds the wait for the operator to finish removing its objects: a safety net, since the wait ends when
// they are gone.
const objectsWait = "120s"

// deleteKubemootObjects deletes every Kubemoot object of every namespace, those the chart ships included, and waits
// until they are gone, while the operator still runs: only the operator removes the finalizers of its objects, and
// helm uninstall takes the operator away together with the chart's own objects. A finalizer is never stripped here; an
// object that stays is named, with what to do.
func deleteKubemootObjects(ctx context.Context, r Runner) error {
	out, err := r.Run(ctx, "", toolKubectl, "get", "crd", "-o", outputName)
	if err != nil {
		return err
	}
	var kinds []string
	for _, n := range strings.Fields(out) {
		n = n[strings.LastIndex(n, "/")+1:]
		if strings.HasSuffix(n, "."+crdGroup) {
			kinds = append(kinds, n)
		}
	}
	if len(kinds) == 0 {
		return nil
	}
	list := strings.Join(kinds, ",")
	if err := kubectl(ctx, r, wordDelete, list, "--all", "-A", flagIgnoreNotFound, flagWait, flagTimeoutEq+objectsWait); err != nil {
		left, _ := r.Run(ctx, "", toolKubectl, "get", list, "-A", "-o", outputName, flagIgnoreNotFound)
		names := strings.Fields(left)
		if len(names) == 0 {
			return err
		}
		return fmt.Errorf("%s did not go away: the operator could not finish removing it. Remove it yourself, or reinstall Kubemoot and uninstall again", strings.Join(names, ", "))
	}
	return nil
}

// deleteCRDs removes every CRD of one group the record names (kubemoot.ai, cnpg.io), and returns when they are gone.
func (u *Uninstaller) deleteCRDs(ctx context.Context, r Runner, group, wait string) error {
	out, err := r.Run(ctx, "", toolKubectl, "get", "crd", "-o", outputName)
	if err != nil {
		return err
	}
	var names []string
	for _, n := range strings.Fields(out) {
		if strings.HasSuffix(n, "."+group) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil
	}
	if err := kubectl(ctx, r, append([]string{wordDelete}, append(names, flagIgnoreNotFound, flagWait, flagTimeoutEq+wait)...)...); err != nil {
		return err
	}
	return u.waitCRDsDeleted(ctx, r, names, wait)
}

// waitCRDsDeleted returns when none of the CRDs is left in the cluster: the uninstall has finished only then, and a
// rerun of the install would otherwise meet definitions that are still going away. The wait is on that state; the
// uninstall's timeout is its safety net.
func (u *Uninstaller) waitCRDsDeleted(ctx context.Context, r Runner, names []string, wait string) error {
	limit, err := time.ParseDuration(wait)
	if err != nil {
		limit = DefaultUninstallTimeout
	}
	deadline := u.D.Now().Add(limit)
	want := bases(names)
	for {
		// The list never says NotFound, and `get` with several type/name arguments is refused: look for each name in it.
		left, err := crdsLeft(ctx, r, want)
		if err == nil && len(left) == 0 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !u.D.Now().Before(deadline) {
			return fmt.Errorf("the definitions are still being deleted: %s", strings.Join(left, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			u.D.Sleep(time.Second)
		}
	}
}

// crdsLeft is which of the wanted CRDs the cluster still lists.
func crdsLeft(ctx context.Context, r Runner, want []string) ([]string, error) {
	out, err := r.Run(ctx, "", toolKubectl, "get", "crd", "-o", outputName)
	var left []string
	for _, n := range strings.Fields(out) {
		if base := n[strings.LastIndex(n, "/")+1:]; slices.Contains(want, base) {
			left = append(left, base)
		}
	}
	return left, err
}

// marked lists the names of the objects of kind (with extra kubectl args) that carry the install's label.
func marked(ctx context.Context, r Runner, kind string, extra ...string) []string {
	out, err := r.Run(ctx, "", toolKubectl, append(append([]string{"get", kind}, extra...), "-l", createdByLabel, "-o", outputName)...)
	if err != nil {
		return nil
	}
	var names []string
	for _, n := range strings.Fields(out) {
		names = append(names, n[strings.LastIndex(n, "/")+1:])
	}
	return names
}

// discoverRecord builds, with no record, a record in memory from the objects that carry the install's
// label (kubemoot.ai/created-by=quickstart). An unlabelled namesake is not in it, and neither is a CRD or
// the cluster: with no record, those are never removed.
func discoverRecord(ctx context.Context, r Runner, rec *Record) error {
	nss := marked(ctx, r, "namespace")
	for _, ns := range []string{operatorNS, natsNS, ollamaNS, cnpgNS, crewNamespace} {
		if slices.Contains(nss, ns) {
			if err := rec.Add(keyNamespace, ns); err != nil {
				return err
			}
		}
	}
	for _, rel := range []string{"kubemoot-operator/" + operatorNS, "nats/" + natsNS, "cnpg/" + cnpgNS} {
		name, ns, _ := strings.Cut(rel, "/")
		sel := "owner=helm,name=" + name + "," + createdByLabel
		out, _ := r.Run(ctx, "", toolKubectl, "get", "secrets", "-n", ns, "-l", sel, "-o", outputName)
		if strings.TrimSpace(out) != "" {
			if err := rec.Add(keyRelease, rel); err != nil {
				return err
			}
		}
	}
	return discoverRest(ctx, r, rec)
}

// discoverRest adds the Moot, the Ollama manifest and the trust Secret when they are labelled.
func discoverRest(ctx context.Context, r Runner, rec *Record) error {
	if slices.Contains(marked(ctx, r, "moots"), crewName) {
		if err := rec.Add(keyMoot, crewName); err != nil {
			return err
		}
	}
	if rec.Has(keyNamespace, ollamaNS) {
		if err := rec.Add(keyManifest, ollamaManifest); err != nil {
			return err
		}
	}
	if rec.Has(keyNamespace, operatorNS) && slices.Contains(marked(ctx, r, "secrets", "-n", operatorNS), "kubemoot-nats-trust") {
		return rec.Add(keySecret, trustSecret)
	}
	return nil
}

// bases are the names without their "type/" prefix.
func bases(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n[strings.LastIndex(n, "/")+1:]
	}
	return out
}

// staleRecordHint is what to do about a record that no longer matches the cluster.
func staleRecordHint(path string) string {
	return "Delete the record " + path + " if it is stale."
}
