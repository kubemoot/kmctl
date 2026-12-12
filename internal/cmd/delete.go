package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/manifest"
	"github.com/kubemoot/kmctl/internal/output"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// deleteFlags are the flags `delete` shares with `crew delete`.
type deleteFlags struct {
	yes, dryRun, ignoreNotFound bool
	outFmt                      string
}

func (d *deleteFlags) register(cmd *cobra.Command) {
	addYesFlag(cmd, &d.yes)
	addDryRunFlag(cmd, &d.dryRun)
	cmd.Flags().BoolVar(&d.ignoreNotFound, "ignore-not-found", false, "Treat an object that does not exist as already deleted: say nothing and exit 0")
	cmd.Flags().StringVarP(&d.outFmt, "output", "o", "", output.FormatHelp("text"))
}

// newDeleteCommand deletes Kubemoot resources, by "KIND NAME" or "-f FILE". The
// operator's finalizers handle cascading cleanup; kmctl only removes the CR. It
// lists what it will delete one object per line and asks first, like the other destructive
// commands.
func newDeleteCommand(f *client.Factory) *cobra.Command {
	var filename string
	var df deleteFlags
	cmd := &cobra.Command{
		Use:         "delete (KIND NAME | -f FILE)",
		Annotations: changesState(),
		Short:       "Delete Kubemoot resources",
		Long: `Delete removes Kubemoot custom resources, either by kind and name
(e.g. "kmctl delete crew demo") or from a manifest (-f). It manages kubemoot.ai
resources only. The operator's finalizers and owner refs handle cascading
cleanup (namespaces, jobs); kmctl just deletes the CR. To remove a crew with everything
labeled for it, use "kmctl crew delete NAME".

It lists what it will delete, one object per line, and asks first; answer y to go on. Pass --yes
to skip the question (scripts), or --dry-run to have the API server check the delete and
change nothing.

Delete from a manifest is safe to repeat: it carries on past an object that no longer exists
and reports each such object. It then exits 1, unless --ignore-not-found says a missing object
is what you wanted, which makes it silent and the exit 0.`,
		Example: `  kmctl delete crew demo
  kmctl delete crew demo --dry-run
  kmctl delete -f crew.yaml --yes
  kmctl delete -f demo/ --yes --ignore-not-found`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			dyn, err := f.Dynamic()
			if err != nil {
				return err
			}
			mapper, err := f.RESTMapper()
			if err != nil {
				return err
			}
			var targets []deleteTarget
			if filename != "" {
				targets, err = manifestTargets(dyn, mapper, filename, cmd.InOrStdin(), f.Namespace(), explicitNamespace(f))
			} else {
				targets, err = kindNameTarget(dyn, mapper, args[0], args[1], f.Namespace())
			}
			if err != nil {
				return err
			}
			return runDeletes(cmd, targets, df)
		},
	}
	cmd.Flags().StringVarP(&filename, "filename", "f", "", "Manifest file, directory, or - for stdin")
	df.register(cmd)
	preflight(cmd, func(_ *cobra.Command, args []string) error {
		switch {
		case filename != "" && len(args) > 0:
			return usageError{fmt.Errorf("specify either KIND NAME or -f, not both")}
		case filename == "" && len(args) != 2:
			return usageError{fmt.Errorf("usage: kmctl delete KIND NAME (or -f FILE)")}
		}
		return checkOutput(df.outFmt)
	})
	return cmd
}

// deleteTarget is one resolved object to delete. obj is the object as it is now, once it is read.
type deleteTarget struct {
	ri   dynamic.ResourceInterface
	kind string
	name string
	ns   string
	obj  *unstructured.Unstructured
}

func (t deleteTarget) label() string { return t.kind + "/" + t.name }

// where is the label with its namespace: "crew/demo (namespace team-a)".
func (t deleteTarget) where() string {
	if t.ns == "" {
		return t.label()
	}
	return t.label() + " (namespace " + t.ns + ")"
}

// notFoundError is the report of objects that did not exist: the rest was deleted, and the exit is 1.
func notFoundError(missing []string) error {
	return clierr.New(fmt.Sprintf("not found, so not deleted: %s", strings.Join(missing, ", ")),
		"Everything else was deleted. Pass --ignore-not-found to treat a missing object as already deleted", nil)
}

// runDeletes reads each target, says which do not exist, lists the ones that do, confirms (unless
// --yes or --dry-run), then deletes them. A dry run has the API server check the delete and
// changes nothing. An object that is gone is reported and skipped, never a reason to stop.
func runDeletes(cmd *cobra.Command, targets []deleteTarget, df deleteFlags) error {
	return runDeletesOf(cmd, targets, df, false)
}

// runDeletesOf is runDeletes; with withCrew, a target that is not found was removed by the operator
// with its crew (the Crew's delete cascades by owner reference), which is the state the command wanted:
// it is reported and counts as deleted.
func runDeletesOf(cmd *cobra.Command, targets []deleteTarget, df deleteFlags, withCrew bool) error {
	found, missing, err := readTargets(cmd, targets)
	if err != nil {
		return err
	}
	deleted, gone, err := confirmAndDelete(cmd, found, df)
	if err != nil {
		return err
	}
	if df.outFmt != "" {
		if err := printObjects(cmd.OutOrStdout(), df.outFmt, deletedObjects(deleted)); err != nil {
			return err
		}
	}
	absent := append(append([]deleteTarget{}, missing...), gone...)
	if withCrew {
		return reportRemovedWithCrew(cmd, absent, df)
	}
	if df.ignoreNotFound {
		return nil
	}
	var names []string
	for _, t := range absent {
		names = append(names, t.label())
	}
	if len(names) > 0 {
		return notFoundError(names)
	}
	return nil
}

// reportRemovedWithCrew says plainly which targets the operator had already removed with their crew.
func reportRemovedWithCrew(cmd *cobra.Command, absent []deleteTarget, df deleteFlags) error {
	if df.outFmt != "" {
		return nil
	}
	for _, t := range absent {
		if err := printLine(cmd.OutOrStdout(), t.label()+" already removed with its crew"); err != nil {
			return err
		}
	}
	return nil
}

// confirmAndDelete lists the targets that exist, asks, and deletes them; it returns what was
// deleted and what turned out to be gone by the time it was deleted.
func confirmAndDelete(cmd *cobra.Command, found []deleteTarget, df deleteFlags) (deleted, gone []deleteTarget, err error) {
	if len(found) == 0 {
		return nil, nil, nil
	}
	if !df.dryRun {
		listTargets(cmd.ErrOrStderr(), found)
		if err := confirmChange(cmd, df.yes, deleteQuestion(found)); err != nil {
			return nil, nil, err
		}
	}
	opts := metav1.DeleteOptions{}
	if df.dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	for _, t := range found {
		err := t.ri.Delete(cmd.Context(), t.name, opts)
		switch {
		case apierrors.IsNotFound(err):
			gone = append(gone, t)
			continue
		case err != nil:
			return deleted, gone, err
		}
		deleted = append(deleted, t)
		if df.outFmt == "" {
			if err := printLine(cmd.OutOrStdout(), t.label()+" deleted"+dryRunSuffix(df.dryRun)); err != nil {
				return deleted, gone, err
			}
		}
	}
	return deleted, gone, nil
}

// readTargets splits the targets into those that exist now, with their objects, and those that do not.
func readTargets(cmd *cobra.Command, targets []deleteTarget) (found, missing []deleteTarget, err error) {
	for _, t := range targets {
		obj, err := t.ri.Get(cmd.Context(), t.name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			missing = append(missing, t)
		case err != nil:
			return nil, nil, err
		default:
			t.obj = obj
			found = append(found, t)
		}
	}
	return found, missing, nil
}

func deletedObjects(targets []deleteTarget) []unstructured.Unstructured {
	objs := make([]unstructured.Unstructured, 0, len(targets))
	for _, t := range targets {
		objs = append(objs, *t.obj)
	}
	return objs
}

// listTargets names every object about to be deleted, one per line.
func listTargets(w io.Writer, targets []deleteTarget) {
	writeLine(w, "To be deleted:")
	for _, t := range targets {
		writeLine(w, "  "+t.where())
	}
}

// deleteQuestion is the confirmation, after the list.
func deleteQuestion(targets []deleteTarget) string {
	if len(targets) == 1 {
		return "Delete " + targets[0].label() + "? The operator then removes what it owns."
	}
	return fmt.Sprintf("Delete these %d objects? The operator then removes what they own.", len(targets))
}

func kindNameTarget(dyn dynamic.Interface, mapper meta.RESTMapper, kindArg, name, namespace string) ([]deleteTarget, error) {
	gvk, err := mapper.KindFor(schema.GroupVersionResource{Group: client.KubemootGroup, Resource: strings.ToLower(kindArg)})
	if err != nil {
		return nil, usageError{fmt.Errorf("unknown kubemoot resource %q: %w", kindArg, err)}
	}
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", gvk.Kind, err)
	}
	return []deleteTarget{newDeleteTarget(dyn, mapping, strings.ToLower(gvk.Kind), name, namespace)}, nil
}

func manifestTargets(dyn dynamic.Interface, mapper meta.RESTMapper, filename string, stdin io.Reader, defaultNS, explicitNS string) ([]deleteTarget, error) {
	objs, err := manifest.FromPath(filename, stdin)
	if err != nil {
		return nil, err
	}
	targets := make([]deleteTarget, 0, len(objs))
	for i := range objs {
		obj := objs[i]
		gvk := obj.GroupVersionKind()
		if gvk.Group != client.KubemootGroup {
			return nil, fmt.Errorf("refusing to delete %s (group %q): kmctl only manages %s resources",
				gvk.Kind, gvk.Group, client.KubemootGroup)
		}
		mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", gvk.Kind, err)
		}
		ns, err := objectNamespace(obj, applyOpts{defaultNS: defaultNS, explicitNS: explicitNS})
		if err != nil {
			return nil, err
		}
		targets = append(targets, newDeleteTarget(dyn, mapping, strings.ToLower(gvk.Kind), obj.GetName(), ns))
	}
	return targets, nil
}

// newDeleteTarget binds one object to its (namespaced or cluster) resource client.
func newDeleteTarget(dyn dynamic.Interface, mapping *meta.RESTMapping, kind, name, namespace string) deleteTarget {
	t := deleteTarget{ri: scopedResource(dyn, mapping, namespace), kind: kind, name: name}
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		t.ns = namespace
	}
	return t
}
