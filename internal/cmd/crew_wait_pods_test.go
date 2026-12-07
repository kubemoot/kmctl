package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/crewstate"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func waitAgent(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": "Agent",
		"metadata": map[string]any{"name": name, "namespace": "ns", "labels": map[string]any{crewstate.LabelCrew: "demo"}},
	}}
}

func waitPod(agent, ready string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": agent + "-abc", "namespace": "ns",
			"labels": map[string]any{crewstate.LabelCrew: "demo", crewstate.LabelAgent: agent}},
		"status": map[string]any{"phase": "Running", "conditions": []any{map[string]any{"type": "Ready", "status": ready}}},
	}}
}

func waitWith(t *testing.T, objs ...runtime.Object) (out, errOut string, err error) {
	t.Helper()
	all := append([]runtime.Object{crewWithStatus(answers())}, objs...)
	return runWait(t, all[0], crewstate.ForAnswer, 30*time.Millisecond, all[1:]...)
}

func TestCrewWaitAllPodsReady(t *testing.T) {
	out, _, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitPod("coord", "True"), waitPod("reader", "True"))
	if err != nil || out != "crew/demo can answer\n" {
		t.Errorf("out %q err %v", out, err)
	}
}

func TestCrewWaitPodNotReady(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitPod("coord", "True"), waitPod("reader", "False"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent reader: pod reader-abc is not Ready (Running)") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitPodMissing(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitPod("coord", "True"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent reader: no pod yet") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitAgentWithoutPodYet(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent coord: no pod yet") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitPodsTimeoutIsNotReady(t *testing.T) {
	_, _, err := waitWith(t, waitAgent("coord"), waitPod("coord", "False"))
	if err == nil || !strings.Contains(err.Error(), "not ready after") || !crewstate.IsNotReady(err) {
		t.Errorf("err = %v", err)
	}
}

func TestCrewWaitReconciledIgnoresPods(t *testing.T) {
	out, _, err := runWait(t, crewWithStatus(answers()), crewstate.ForReconciled, time.Second, waitAgent("coord"))
	if err != nil || out != "crew/demo is reconciled\n" {
		t.Errorf("out %q err %v", out, err)
	}
}
