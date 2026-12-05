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
	cmd := &cobra.Command{
		Use:         "delete NAME",
		Annotations: changesState(),
		Short:       "Delete a crew and every Kubemoot object labeled for it",
		Long: `Delete removes the Crew and every Kubemoot object in its namespace that carries the label
kubemoot.ai/crew=NAME (the crew's prompt modules, MCP servers, gateways, scheduling policy and
agents, which "kmctl crew init" labels). It lists them one per line, asks, and deletes. The
operator's finalizers and owner refs then remove what the crew owns.

The namespace is -n when given. Otherwise it is the current namespace if the crew is there, else
the namespace named NAME, the one "kmctl crew init NAME" scaffolds for. kmctl manages Kubemoot
objects only: a ServiceAccount, Role or ConfigMap the scaffold also labeled is left, and the
command says how to remove them with kubectl. It does not delete a Moot or its namespace;
"kmctl moot delete" does.

Pass --yes to skip the question, --dry-run to have the API server check the deletes and change
nothing, or --ignore-not-found to succeed when the crew is already gone.`,
		Example: `  kmctl crew delete demo
  kmctl crew delete demo -n team-a --dry-run
  kmctl crew delete demo --yes --ignore-not-found`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames(f, resource.Crew),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(df.outFmt); err != nil {
				return err
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			ns, err := crewNamespace(cmd.Context(), f, dc, args[0])
			if err != nil {
				if df.ignoreNotFound && isMissingCrew(err) {
					return nil
				}
				return err
			}
			targets, err := crewTargets(cmd.Context(), f, dc, ns, args[0])
			if err != nil {
				return err
			}
			if err := runDeletes(cmd, targets, df); err != nil {
				return err
			}
			hintLeftovers(cmd, args[0], ns, df)
			return nil
		},
	}
	df.register(cmd)
	preflight(cmd, func(*cobra.Command, []string) error { return checkOutput(df.outFmt) })
	return cmd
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
func crewTargets(ctx context.Context, f *client.Factory, dc dynamic.Interface, ns, crew string) ([]deleteTarget, error) {
	gvrs, err := namespacedKubemootKinds(f)
	if err != nil {
		return nil, err
	}
	targets := []deleteTarget{crewTarget(dc, ns, crew)}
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

func crewTarget(dc dynamic.Interface, ns, crew string) deleteTarget {
	return deleteTarget{ri: dc.Resource(resource.Crew.GVR()).Namespace(ns), kind: "crew", name: crew, ns: ns}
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

// hintLeftovers says how to remove what the scaffold labeled that kmctl does not manage.
func hintLeftovers(cmd *cobra.Command, crew, ns string, df deleteFlags) {
	if df.dryRun || df.outFmt != "" {
		return
	}
	writeLine(cmd.ErrOrStderr(), fmt.Sprintf("Objects of other kinds that the crew's access/ files made (ServiceAccount, Role, RoleBinding, ConfigMap) are left: kubectl delete serviceaccount,role,rolebinding,configmap -n %s -l %s=%s", ns, crewLabel, crew))
}
