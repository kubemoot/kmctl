package crewstate

import (
	"context"
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// Labels the operator sets on a crew's Agents and on the pods of each Agent.
const (
	LabelCrew  = "kubemoot.ai/crew"
	LabelAgent = "kubemoot.ai/agent"
)

var (
	agentGVR = schema.GroupVersionResource{Group: "kubemoot.ai", Version: "v1alpha1", Resource: "agents"}
	podGVR   = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}
)

// AgentPodsReady is the check a crew's status cannot answer: the Crew's Ready means
// reconciled and an Agent's status.ready means its Deployment was applied, not that a
// pod runs. It lists the crew's Agents and pods by the crew label and reports whether
// every Agent has a Ready pod, with the first Agent (by name) that does not and the
// state it is in.
func AgentPodsReady(ctx context.Context, dc dynamic.Interface, ns, crew string) (bool, string, error) {
	sel := metav1.ListOptions{LabelSelector: LabelCrew + "=" + crew}
	agents, err := dc.Resource(agentGVR).Namespace(ns).List(ctx, sel)
	if err != nil {
		return false, "", err
	}
	pods, err := dc.Resource(podGVR).Namespace(ns).List(ctx, sel)
	if err != nil {
		return false, "", err
	}
	ok, why := podsReady(agents.Items, pods.Items)
	return ok, why, nil
}

// podsReady reports whether each agent has at least one Ready pod.
func podsReady(agents, pods []unstructured.Unstructured) (bool, string) {
	byAgent := map[string][]unstructured.Unstructured{}
	for i := range pods {
		a := pods[i].GetLabels()[LabelAgent]
		byAgent[a] = append(byAgent[a], pods[i])
	}
	names := make([]string, 0, len(agents))
	for i := range agents {
		names = append(names, agents[i].GetName())
	}
	sort.Strings(names)
	for _, name := range names {
		if why := agentWaiting(name, byAgent[name]); why != "" {
			return false, why
		}
	}
	return true, ""
}

// agentWaiting says what an agent waits for, or "" when one of its pods is Ready.
func agentWaiting(name string, pods []unstructured.Unstructured) string {
	if len(pods) == 0 {
		return "waiting for agent " + name + ": no pod yet"
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].GetName() < pods[j].GetName() })
	for i := range pods {
		if podReady(&pods[i]) {
			return ""
		}
	}
	phase, _, _ := unstructured.NestedString(pods[0].Object, "status", "phase")
	if phase == "" {
		phase = "Pending"
	}
	return "waiting for agent " + name + ": pod " + pods[0].GetName() + " is not Ready (" + phase + ")"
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
