package crewstate

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func mkAgent(name string) unstructured.Unstructured {
	return unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": name}}}
}

// mkDeploy builds a Deployment of name with the given replica counts.
func mkDeploy(name string, gen, observed, want, updated, total, ready int64) unstructured.Unstructured {
	return unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": name, "generation": gen},
		"spec":     map[string]any{"replicas": want},
		"status": map[string]any{"observedGeneration": observed, "updatedReplicas": updated,
			"replicas": total, "readyReplicas": ready},
	}}
}

func doneDeploy(name string) unstructured.Unstructured { return mkDeploy(name, 2, 2, 1, 1, 1, 1) }

func mkPod(name, agent, ready string, terminating bool) unstructured.Unstructured {
	meta := map[string]any{"name": name, "labels": map[string]any{LabelAgent: agent, LabelCrew: "demo"}}
	if terminating {
		meta["deletionTimestamp"] = "2026-12-06T10:00:00Z"
	}
	st := map[string]any{"phase": "Running"}
	if ready != "" {
		st["conditions"] = []any{map[string]any{"type": "Ready", "status": ready}}
	}
	return unstructured.Unstructured{Object: map[string]any{"metadata": meta, "status": st}}
}

func TestPodReady(t *testing.T) {
	for name, tc := range map[string]struct {
		pod  unstructured.Unstructured
		want bool
	}{
		"ready":              {mkPod("p", "a", "True", false), true},
		"not ready":          {mkPod("p", "a", "False", false), false},
		"no Ready condition": {mkPod("p", "a", "", false), false},
		"terminating ready":  {mkPod("p", "a", "True", true), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := podReady(&tc.pod); got != tc.want {
				t.Errorf("podReady = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAgentWaiting(t *testing.T) {
	done := doneDeploy("a")
	rolling := mkDeploy("a", 2, 2, 1, 1, 2, 1) // an old pod still counts in replicas
	unobserved := mkDeploy("a", 3, 2, 1, 1, 1, 1)
	zero := mkDeploy("a", 1, 1, 0, 0, 0, 0)
	for name, tc := range map[string]struct {
		dep  *unstructured.Unstructured
		pods []unstructured.Unstructured
		want string // substring; "" means the agent is ready
	}{
		"ready":                  {&done, []unstructured.Unstructured{mkPod("p", "a", "True", false)}, ""},
		"deployment missing":     {nil, []unstructured.Unstructured{mkPod("p", "a", "True", false)}, "a: no deployment yet"},
		"rollout in progress":    {&rolling, []unstructured.Unstructured{mkPod("old", "a", "True", false), mkPod("new", "a", "False", false)}, "a: rollout in progress, 1 of 1 updated pods Ready"},
		"generation not seen":    {&unobserved, []unstructured.Unstructured{mkPod("p", "a", "True", false)}, "rollout in progress"},
		"scaled to zero":         {&zero, nil, "scaled to zero replicas"},
		"no pod":                 {&done, nil, "a: no pod yet"},
		"only a terminating pod": {&done, []unstructured.Unstructured{mkPod("p", "a", "True", true)}, "a: no pod yet"},
		"terminating beside one Ready": {&done, []unstructured.Unstructured{
			mkPod("a-old", "a", "True", true), mkPod("a-new", "a", "True", false)}, ""},
		"pod not Ready":      {&done, []unstructured.Unstructured{mkPod("p", "a", "False", false)}, "pod p is not Ready (Running)"},
		"no Ready condition": {&done, []unstructured.Unstructured{mkPod("p", "a", "", false)}, "pod p is not Ready"},
	} {
		t.Run(name, func(t *testing.T) {
			got := agentWaiting("a", tc.dep, tc.pods)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("agentWaiting = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPodsReady(t *testing.T) {
	agents := []unstructured.Unstructured{mkAgent("b"), mkAgent("a")}
	deps := []unstructured.Unstructured{doneDeploy("a"), doneDeploy("b")}
	ready := []unstructured.Unstructured{mkPod("pa", "a", "True", false), mkPod("pb", "b", "True", false)}
	for name, tc := range map[string]struct {
		agents, deps, pods []unstructured.Unstructured
		ok                 bool
		why                string
	}{
		"all ready":   {agents, deps, ready, true, ""},
		"zero agents": {nil, nil, nil, true, ""},
		"pods of another crew or agent are ignored": {agents, deps,
			[]unstructured.Unstructured{mkPod("pa", "a", "True", false), mkPod("px", "other", "True", false)},
			false, "agent b: no pod yet"},
		"first agent by name is named": {agents, deps, nil, false, "agent a: no pod yet"},
		"deployment missing":           {agents, deps[:1], ready, false, "agent b: no deployment yet"},
		"old Ready pod, new not Ready": {agents, []unstructured.Unstructured{doneDeploy("a"), mkDeploy("b", 2, 2, 1, 1, 2, 1)},
			[]unstructured.Unstructured{ready[0], mkPod("pb-old", "b", "True", false), mkPod("pb-new", "b", "False", false)},
			false, "agent b: rollout in progress"},
	} {
		t.Run(name, func(t *testing.T) {
			ok, why := podsReady(tc.agents, tc.deps, tc.pods)
			if ok != tc.ok || !strings.Contains(why, tc.why) {
				t.Errorf("podsReady = %v %q, want %v %q", ok, why, tc.ok, tc.why)
			}
		})
	}
}
