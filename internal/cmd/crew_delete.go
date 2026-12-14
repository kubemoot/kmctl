package cmd

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

func newCrewDeleteCommand(f *client.Factory) *cobra.Command {
	var df deleteFlags
	var force bool
	cmd := &cobra.Command{
		Use:         "delete NAME",
		Annotations: changesState(),
		Short:       "Delete a crew and every Kubemoot object labeled for it",
		Long: `Delete removes the Crew and every Kubemoot object in its namespace that carries the label
kubemoot.ai/crew=NAME (the crew's prompt modules, MCP servers, gateways, scheduling policy and
agents, which "kubectl kmoot crew init" labels). It lists them one per line, asks, and deletes. The
operator's finalizers and owner refs then remove what the crew owns, often before kmoot reaches
it: an object it listed that is gone by then is reported as "already removed with its crew" and
counts as deleted.

The namespace is -n when given. Otherwise it is the current namespace if the crew is there, else
the namespace named NAME, the one "kubectl kmoot crew init NAME" scaffolds for. kmoot manages Kubemoot
objects only: a ServiceAccount, Role or ConfigMap the scaffold also labeled is left, and the
command says how to remove them with kubectl. It does not delete a Moot or its namespace;
"kubectl kmoot moot delete" does.

When the Crew itself is already gone, the command refuses rather than delete what it left behind
(a name given wrongly would otherwise remove another crew's leftovers); --force deletes the
labeled leftovers anyway.

Pass --yes to skip the question, --dry-run to have the API server check the deletes and change
nothing, or --ignore-not-found to succeed when the crew is already gone.`,
		Example: `  kubectl kmoot crew delete demo
  kubectl kmoot crew delete demo -n team-a --dry-run
  kubectl kmoot crew delete demo --yes --ignore-not-found
  kubectl kmoot crew delete demo -n team-a --force   # the Crew is gone; remove what it left`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames(f, resource.Crew),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCrewDelete(cmd, f, args[0], df, force)
		},
	}
	df.register(cmd)
	cmd.Flags().BoolVar(&force, "force", false, "With the Crew already gone: delete the labeled objects it left")
	preflight(cmd, func(_ *cobra.Command, args []string) error {
		if err := validateCrewName(args[0]); err != nil {
			return err
		}
		return checkOutput(df.outFmt)
	})
	return cmd
}

// validateCrewName requires a crew name to be a DNS-1123 label, so a name with a comma (which
// would widen a label selector), an empty one or one with other characters is a usage error.
func validateCrewName(name string) error {
	if len(name) > maxLabelLength || !dnsLabel.MatchString(name) {
		return usageError{fmt.Errorf("the crew name %q must be a DNS label: lowercase letters, digits and hyphens, starting and ending with a letter or digit, at most %d characters", name, maxLabelLength)}
	}
	return nil
}

// isMissingCrew reports whether err says the crew is nowhere to be found.
func isMissingCrew(err error) bool {
	return apierrors.IsNotFound(err)
}

// crewNamespace is the namespace of the crew to delete: -n, else the current namespace when it
// holds the crew, else the namespace named for the crew, which is where its scaffold put it.
func crewNamespace(ctx context.Context, f *client.Factory, dc dynamic.Interface, crew string) (string, error) {
	if ns := explicitNamespace(f); ns != "" {
		return ns, nil
	}
	candidates := []string{f.Namespace()}
	if crew != f.Namespace() {
		candidates = append(candidates, crew)
	}
	for _, ns := range candidates {
		_, err := resource.Get(ctx, dc, resource.Crew, ns, crew)
		switch {
		case err == nil:
			return ns, nil
		case !apierrors.IsNotFound(err) && !apierrors.IsForbidden(err):
			return "", err
		}
	}
	return "", crewNotFoundIn(ctx, dc, crew, f.Namespace())
}

// crewNotFoundIn explains a crew that is in neither default namespace, naming where it is if it can.
func crewNotFoundIn(ctx context.Context, dc dynamic.Interface, crew, current string) error {
	found, listErr := namespacesWithCrew(ctx, dc, crew)
	e := crewNotFound(crew, current, found, listErr)
	e.Cause = apierrors.NewNotFound(schema.GroupResource{Group: client.KubemootGroup, Resource: resource.Crew.Plural}, crew)
	return e
}

// crewTargets are the Crew and every Kubemoot object labeled for it in the namespace, the Crew
// first so the operator starts its cleanup, then the rest in the order of their kinds.
func crewTargets(ctx context.Context, f *client.Factory, dc dynamic.Interface, ns, crew string, force bool) ([]deleteTarget, error) {
	gvrs, err := namespacedKubemootKinds(f)
	if err != nil {
		return nil, err
	}
	targets, err := crewHead(ctx, dc, ns, crew, force)
	if err != nil {
		return nil, err
	}
	for _, gvr := range gvrs {
		if gvr == resource.Crew.GVR() {
			continue
		}
		list, err := dc.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: crewLabel + "=" + crew})
		if err != nil {
			if apierrors.IsForbidden(err) || apierrors.IsNotFound(err) {
				continue // a kind the caller may not list, or one this Kubemoot lacks, holds nothing to remove
			}
			return nil, err
		}
		for i := range list.Items {
			targets = append(targets, deleteTarget{
				ri: dc.Resource(gvr).Namespace(ns), kind: strings.ToLower(list.Items[i].GetKind()), name: list.Items[i].GetName(), ns: ns,
			})
		}
	}
	return targets, nil
}

// crewHead is the Crew's own target, first in the list, or none when it is gone and force asks for
// its leftovers; a gone Crew without force is an error.
func crewHead(ctx context.Context, dc dynamic.Interface, ns, crew string, force bool) ([]deleteTarget, error) {
	_, err := resource.Get(ctx, dc, resource.Crew, ns, crew)
	switch {
	case err == nil:
		return []deleteTarget{crewTarget(dc, ns, crew)}, nil
	case !apierrors.IsNotFound(err):
		return nil, err
	case force:
		return nil, nil
	}
	return nil, crewNotFoundIn(ctx, dc, crew, ns)
}

func crewTarget(dc dynamic.Interface, ns, crew string) deleteTarget {
	return deleteTarget{ri: dc.Resource(resource.Crew.GVR()).Namespace(ns), kind: nounCrew, name: crew, ns: ns}
}

// namespacedKubemootKinds are the namespaced resources of the Kubemoot API group the cluster serves,
// in a stable order, as discovery reports them.
func namespacedKubemootKinds(f *client.Factory) ([]schema.GroupVersionResource, error) {
	disc, err := f.Discovery()
	if err != nil {
		return nil, err
	}
	list, err := disc.ServerResourcesForGroupVersion(client.KubemootGroup + "/" + resource.Crew.GVR().Version)
	if err != nil {
		return nil, fmt.Errorf("list the kinds of %s: %w", client.KubemootGroup, err)
	}
	var gvrs []schema.GroupVersionResource
	for _, r := range list.APIResources {
		if r.Namespaced && !strings.Contains(r.Name, "/") && hasVerbs(r.Verbs, "list", "delete") {
			gvrs = append(gvrs, resource.Crew.GVR().GroupVersion().WithResource(r.Name))
		}
	}
	sort.Slice(gvrs, func(i, j int) bool { return gvrs[i].Resource < gvrs[j].Resource })
	return gvrs, nil
}

func hasVerbs(have []string, want ...string) bool {
	set := map[string]bool{}
	for _, v := range have {
		set[v] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

// hintLeftovers says how to remove what the scaffold labeled that kmoot does not manage.
func hintLeftovers(cmd *cobra.Command, crew, ns string, df deleteFlags) {
	if df.dryRun || df.outFmt != "" {
		return
	}
	writeLine(cmd.ErrOrStderr(), fmt.Sprintf("Objects of other kinds that the crew's access/ files made (ServiceAccount, Role, RoleBinding, ConfigMap) are left: kubectl delete serviceaccount,role,rolebinding,configmap -n %s -l %s=%s", ns, crewLabel, crew))
}

func runCrewDelete(cmd *cobra.Command, f *client.Factory, crew string, df deleteFlags, force bool) error {
	if err := checkOutput(df.outFmt); err != nil {
		return err
	}
	dc, err := f.Dynamic()
	if err != nil {
		return fmt.Errorf("build client: %w", err)
	}
	ns, err := crewNamespace(cmd.Context(), f, dc, crew)
	var targets []deleteTarget
	if err == nil {
		targets, err = crewTargets(cmd.Context(), f, dc, ns, crew, force)
	}
	if err != nil {
		if df.ignoreNotFound && isMissingCrew(err) {
			return nil
		}
		return err
	}
	absent, err := deleteTargets(cmd, targets, df)
	if err != nil {
		return err
	}
	// Deleting the Crew lets the operator remove the children by owner reference, so a child that is
	// gone has reached the wanted state. The Crew itself being absent keeps the not-found rules.
	head, children := splitCrewHead(absent)
	if err := reportRemovedWithCrew(cmd, children, df); err != nil {
		return err
	}
	if err := absentError(head, df); err != nil {
		return err
	}
	hintLeftovers(cmd, crew, ns, df)
	return nil
}

// splitCrewHead separates the Crew's own target from its children.
func splitCrewHead(absent []deleteTarget) (head, children []deleteTarget) {
	for _, t := range absent {
		if t.kind == nounCrew {
			head = append(head, t)
		} else {
			children = append(children, t)
		}
	}
	return head, children
}

// reportRemovedWithCrew says plainly which children the operator had already removed with their
// crew. A dry run deletes nothing, so nothing was removed by the operator, and -o prints objects only.
func reportRemovedWithCrew(cmd *cobra.Command, children []deleteTarget, df deleteFlags) error {
	if df.dryRun || df.outFmt != "" {
		return nil
	}
	for _, t := range children {
		if err := printLine(cmd.OutOrStdout(), t.label()+" already removed with its crew"); err != nil {
			return err
		}
	}
	return nil
}
