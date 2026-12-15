package cmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kmoot/internal/manifest"
	"github.com/kubemoot/kmoot/internal/output"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// newApplyCommand applies Kubemoot CRD manifests via server-side apply. It is a
// CRD editor only: non-kubemoot.ai kinds are refused (use kubectl for those).
func newApplyCommand(f *client.Factory) *cobra.Command {
	var filename, outFmt string
	var dryRun bool
	var force bool
	cmd := &cobra.Command{
		Use:         "apply -f FILE|DIR|-",
		Annotations: changesState(),
		Short:       "Apply Kubemoot resource manifests (server-side apply)",
		Long: `Apply creates or updates Kubemoot custom resources via server-side apply, and says for each
object whether it was created, configured or unchanged.

It manages kubemoot.ai resources only (Crew, Agent, PromptModule, and the rest);
other kinds are refused - use kubectl for those. Lifecycle (namespaces, jobs,
cascading cleanup) belongs to the operator's finalizers, not kmoot.

The namespace is the one the manifest names (metadata.namespace), else the kubeconfig's current
namespace, as kubectl does. -n must agree with a manifest that names another namespace. The
scaffold "kubectl kmoot crew init" writes its namespace into every manifest, so "kubectl kmoot apply -f DIR" needs
no -n. A namespace that does not exist is created by its Moot: kubectl kmoot moot create NAME.`,
		Example: `  kubectl kmoot apply -f crew.yaml
  kubectl kmoot apply -f ./demo/
  kubectl kmoot apply -f ./demo/ --dry-run -o name
  kubectl kmoot crew init demo && kubectl kmoot apply -f demo/`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if filename == "" {
				return usageError{fmt.Errorf("a manifest is required: -f FILE|DIR|-")}
			}
			if err := checkOutput(outFmt); err != nil {
				return err
			}
			objs, err := manifest.FromPath(filename, cmd.InOrStdin())
			if err != nil {
				return err
			}
			if len(objs) == 0 {
				return fmt.Errorf("no objects found in %q", filename)
			}
			dyn, err := f.Dynamic()
			if err != nil {
				return err
			}
			mapper, err := f.RESTMapper()
			if err != nil {
				return err
			}
			opts := applyOpts{defaultNS: f.Namespace(), explicitNS: explicitNamespace(f), dryRun: dryRun, force: force}
			return applyAll(cmd, dyn, mapper, objs, opts, outFmt)
		},
	}
	cmd.Flags().StringVarP(&filename, "filename", "f", "", "Manifest file, directory, or - for stdin")
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", output.FormatHelp("text"))
	preflight(cmd, func(*cobra.Command, []string) error {
		if filename == "" {
			return usageError{fmt.Errorf("a manifest is required: -f FILE|DIR|-")}
		}
		return checkOutput(outFmt)
	})
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Submit a server-side dry-run without persisting")
	cmd.Flags().BoolVar(&force, "force", false, "Force apply, taking ownership of conflicting fields")
	return cmd
}

// applyAll applies every object in order and reports each: a line per object, or, for -o, the
// objects as the server returned them. A failure ends the run after what was applied is reported.
func applyAll(cmd *cobra.Command, dyn dynamic.Interface, mapper meta.RESTMapper, objs []unstructured.Unstructured, opts applyOpts, outFmt string) error {
	var done []unstructured.Unstructured
	var failure error
	for i := range objs {
		res, err := applyOne(cmd.Context(), dyn, mapper, objs[i], opts)
		if err != nil {
			failure = err
			break
		}
		if outFmt == "" {
			if err := printLine(cmd.OutOrStdout(), res.line(opts.dryRun)); err != nil {
				return err
			}
			continue
		}
		done = append(done, *res.obj)
	}
	if outFmt != "" {
		if err := printObjects(cmd.OutOrStdout(), outFmt, done); err != nil {
			return err
		}
	}
	return failure
}

// applyOpts groups the per-apply behavior knobs so applyObject keeps a small
// signature. explicitNS is the -n flag when it was given.
type applyOpts struct {
	defaultNS  string
	explicitNS string
	dryRun     bool
	force      bool
}

// Verbs an apply reports for an object, as kubectl does.
const (
	verbCreated    = "created"
	verbConfigured = "configured"
	verbUnchanged  = "unchanged"
	verbApplied    = "applied" // the object could not be read first, so what changed is not known
)

// applyResult is one applied object, as the server returned it, and what the apply did to it.
type applyResult struct {
	obj  *unstructured.Unstructured
	verb string
}

// line is the report of one object: "crew/demo created".
func (r applyResult) line(dryRun bool) string {
	return strings.ToLower(r.obj.GetKind()) + "/" + r.obj.GetName() + " " + r.verb + dryRunSuffix(dryRun)
}

// applyObject applies one object and writes its report line.
func applyObject(ctx context.Context, dyn dynamic.Interface, mapper meta.RESTMapper, obj unstructured.Unstructured, ao applyOpts, w io.Writer) error {
	res, err := applyOne(ctx, dyn, mapper, obj, ao)
	if err != nil {
		return err
	}
	return printLine(w, res.line(ao.dryRun))
}

// applyOne server-side applies one object into its namespace and reports what it did.
func applyOne(ctx context.Context, dyn dynamic.Interface, mapper meta.RESTMapper, obj unstructured.Unstructured, ao applyOpts) (applyResult, error) {
	gvk := obj.GroupVersionKind()
	if gvk.Group != client.KubemootGroup {
		return applyResult{}, fmt.Errorf("refusing to apply %s (group %q): kmoot only manages %s resources - use kubectl for others",
			gvk.Kind, gvk.Group, client.KubemootGroup)
	}
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return applyResult{}, fmt.Errorf("resolve %s: %w", gvk.Kind, err)
	}
	ns := ""
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		if ns, err = objectNamespace(obj, ao); err != nil {
			return applyResult{}, err
		}
		obj.SetNamespace(ns)
	}
	ri := scopedResource(dyn, mapping, ns)
	before, known := existing(ctx, ri, obj.GetName())
	applied, err := serverSideApply(ctx, ri, &obj, ao)
	if err != nil {
		return applyResult{}, err
	}
	return applyResult{obj: applied, verb: verbFor(before, known, applied)}, nil
}

// objectNamespace is the namespace an object is applied into, as kubectl chooses it: the one the
// manifest names, else the current one. An explicit -n that names another namespace than the
// manifest does is a conflict, not a silent choice.
func objectNamespace(obj unstructured.Unstructured, ao applyOpts) (string, error) {
	declared := obj.GetNamespace()
	switch {
	case declared == "":
		return ao.defaultNS, nil
	case ao.explicitNS != "" && ao.explicitNS != declared:
		return "", clierr.New(
			fmt.Sprintf("%s/%s names namespace %q but -n says %q", strings.ToLower(obj.GetKind()), obj.GetName(), declared, ao.explicitNS),
			"Drop -n to use the manifest's namespace, or scaffold or edit the manifest for the namespace you want", nil)
	}
	return declared, nil
}

// existing reads the object an apply is about to change. known is false when it cannot be read
// for a reason other than not existing (a Forbidden get), so the apply cannot say what it changed.
func existing(ctx context.Context, ri dynamic.ResourceInterface, name string) (obj *unstructured.Unstructured, known bool) {
	obj, err := ri.Get(ctx, name, metav1.GetOptions{})
	switch {
	case err == nil:
		return obj, true
	case apierrors.IsNotFound(err):
		return nil, true
	}
	return nil, false
}

// verbFor says what an apply did, from the object before it and the server's answer: created when
// there was none, unchanged when the server kept the same resourceVersion, else configured.
func verbFor(before *unstructured.Unstructured, known bool, applied *unstructured.Unstructured) string {
	switch {
	case !known:
		return verbApplied
	case before == nil:
		return verbCreated
	case before.GetResourceVersion() != "" && before.GetResourceVersion() == applied.GetResourceVersion():
		return verbUnchanged
	}
	return verbConfigured
}

// serverSideApply applies obj as kmoot's field manager, as a dry run or forcing
// ownership of conflicting fields when ao says so.
func serverSideApply(ctx context.Context, ri dynamic.ResourceInterface, obj *unstructured.Unstructured, ao applyOpts) (*unstructured.Unstructured, error) {
	opts := metav1.ApplyOptions{FieldManager: programName, Force: ao.force}
	if ao.dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	return ri.Apply(ctx, obj.GetName(), obj, opts)
}

// dryRunSuffix marks an applied line as a dry run.
func dryRunSuffix(dryRun bool) string {
	if dryRun {
		return " (dry run)"
	}
	return ""
}

// scopedResource returns the namespaced or cluster-scoped dynamic client for a
// mapping. For cluster-scoped kinds the namespace is ignored.
func scopedResource(dyn dynamic.Interface, mapping *meta.RESTMapping, namespace string) dynamic.ResourceInterface {
	if mapping.Scope.Name() != meta.RESTScopeNameNamespace {
		return dyn.Resource(mapping.Resource)
	}
	return dyn.Resource(mapping.Resource).Namespace(namespace)
}
