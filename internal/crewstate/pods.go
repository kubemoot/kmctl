package crewstate

import (
	"context"
	"fmt"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// Labels the operator sets on a crew's Agents and on the pods of each Agent.
const (
	LabelCrew  = "kubemoot.ai/crew"
	LabelAgent = "kubemoot.ai/agent"
)

var (
	agentGVR  = schema.GroupVersionResource{Group: "kubemoot.ai", Version: "v1alpha1", Resource: "agents"}
	deployGVR = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	podGVR    = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}
)

// AgentPodsReady is the check a crew's status cannot answer: the Crew's Ready means
// reconciled and an Agent's status.ready means its Deployment was applied, not that a
// pod runs. It lists the crew's Agents, Deployments and pods by the crew label and
// reports whether every Agent's rollout is done and it has a Ready pod, with the first
// Agent (by name) that does not and the state it is in.
func AgentPodsReady(ctx context.Context, dc dynamic.Interface, ns, crew string) (bool, string, error) {
	sel := metav1.ListOptions{LabelSelector: LabelCrew + "=" + crew}
	var lists [3][]unstructured.Unstructured
	for i, gvr := range []schema.GroupVersionResource{agentGVR, deployGVR, podGVR} {
		l, err := dc.Resource(gvr).Namespace(ns).List(ctx, sel)
		if err != nil {
			return false, "", listError(err, gvr, ns)
		}
		lists[i] = l.Items
	}
	ok, why := podsReady(lists[0], lists[1], lists[2])
	return ok, why, nil
}

// listError explains a refused list by the verb, resource and namespace it needs.
func listError(err error, gvr schema.GroupVersionResource, ns string) error {
	if !apierrors.IsForbidden(err) {
		return err
	}
	return clierr.New(fmt.Sprintf("you may not list %s in namespace %q", gvr.Resource, ns),
		fmt.Sprintf("crew wait needs list on %s in namespace %s (agents, deployments and pods of the crew); use --for reconciled to skip the pod check", gvr.Resource, ns), err)
}

// podsReady reports whether each agent's rollout is done and it has a Ready pod.
func podsReady(agents, deployments, pods []unstructured.Unstructured) (bool, string) {
	podsOf := map[string][]unstructured.Unstructured{}
	for i := range pods {
		a := pods[i].GetLabels()[LabelAgent]
		podsOf[a] = append(podsOf[a], pods[i])
	}
	deployOf := map[string]*unstructured.Unstructured{}
	for i := range deployments {
		deployOf[deployments[i].GetName()] = &deployments[i]
	}
	names := make([]string, 0, len(agents))
	for i := range agents {
		names = append(names, agents[i].GetName())
	}
	sort.Strings(names)
	for _, name := range names {
		if why := agentWaiting(name, deployOf[name], podsOf[name]); why != "" {
			return false, why
		}
	}
	return true, ""
}

// agentWaiting says what an agent waits for, or "" when its rollout is done and one of
// its pods is Ready.
func agentWaiting(name string, dep *unstructured.Unstructured, pods []unstructured.Unstructured) string {
	if dep == nil {
		return waitingForAgent(name) + ": no deployment yet"
	}
	if why := rolloutWaiting(dep); why != "" {
		return waitingForAgent(name) + ": " + why
	}
	live := pods[:0:0]
	for i := range pods {
		if pods[i].GetDeletionTimestamp() == nil {
			live = append(live, pods[i])
		}
	}
	if len(live) == 0 {
		return waitingForAgent(name) + ": no pod yet"
	}
	sort.Slice(live, func(i, j int) bool { return live[i].GetName() < live[j].GetName() })
	for i := range live {
		if podReady(&live[i]) {
			return ""
		}
	}
	phase, _, _ := unstructured.NestedString(live[0].Object, "status", "phase")
	if phase == "" {
		phase = "Pending"
	}
	return waitingForAgent(name) + ": pod " + live[0].GetName() + " is not Ready (" + phase + ")"
}

// rolloutWaiting says what a Deployment's rollout still waits for, or "" when it is
// done: the controller saw the latest generation and updated, total and ready
// replicas agree (and are at least one).
func rolloutWaiting(dep *unstructured.Unstructured) string {
	want, found, _ := unstructured.NestedInt64(dep.Object, "spec", "replicas")
	if !found {
		want = 1
	}
	observed, _, _ := unstructured.NestedInt64(dep.Object, "status", "observedGeneration")
	updated, _, _ := unstructured.NestedInt64(dep.Object, "status", "updatedReplicas")
	total, _, _ := unstructured.NestedInt64(dep.Object, "status", "replicas")
	ready, _, _ := unstructured.NestedInt64(dep.Object, "status", "readyReplicas")
	if want < 1 {
		return "scaled to zero replicas"
	}
	if observed < dep.GetGeneration() || updated != want || total != want || ready != want {
		return fmt.Sprintf("rollout in progress, %d of %d updated pods Ready", min(ready, updated), want)
	}
	return ""
}

func podReady(p *unstructured.Unstructured) bool {
	if p.GetDeletionTimestamp() != nil {
		return false
	}
	conds, _, _ := unstructured.NestedSlice(p.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Ready" {
			return m["status"] == statusTrue
		}
	}
	return false
}

// waitingForAgent starts the reason an agent is not up.
func waitingForAgent(name string) string { return "waiting for agent " + name }
