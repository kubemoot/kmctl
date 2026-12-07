package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/crewstate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"
)

func waitAgent(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": "Agent",
		"metadata": map[string]any{"name": name, "namespace": "ns", "labels": map[string]any{crewstate.LabelCrew: "demo"}},
	}}
}

func waitDeploy(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": name, "namespace": "ns", "generation": int64(1), "labels": map[string]any{crewstate.LabelCrew: "demo"}},
		"spec":     map[string]any{"replicas": int64(1)},
		"status":   map[string]any{"observedGeneration": int64(1), "replicas": int64(1), "updatedReplicas": int64(1), "readyReplicas": int64(1)},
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
	out, _, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitDeploy("coord"), waitDeploy("reader"), waitPod("coord", "True"), waitPod("reader", "True"))
	if err != nil || out != "crew/demo can answer\n" {
		t.Errorf("out %q err %v", out, err)
	}
}

func TestCrewWaitPodNotReady(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitDeploy("coord"), waitDeploy("reader"), waitPod("coord", "True"), waitPod("reader", "False"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent reader: pod reader-abc is not Ready (Running)") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitPodMissing(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"), waitAgent("reader"), waitDeploy("coord"), waitDeploy("reader"), waitPod("coord", "True"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent reader: no pod yet") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitAgentWithoutPodYet(t *testing.T) {
	_, errOut, err := waitWith(t, waitAgent("coord"), waitDeploy("coord"))
	if err == nil || !strings.Contains(errOut+errString(err), "waiting for agent coord: no pod yet") {
		t.Errorf("err %v progress %q", err, errOut)
	}
}

func TestCrewWaitPodsTimeoutIsNotReady(t *testing.T) {
	_, _, err := waitWith(t, waitAgent("coord"), waitDeploy("coord"), waitPod("coord", "False"))
	if err == nil || !strings.Contains(err.Error(), "not ready after") || !crewstate.IsNotReady(err) {
		t.Errorf("err = %v", err)
	}
}

func TestCrewWaitForbiddenNamesTheRight(t *testing.T) {
	dc := fakeDyn(crewWithStatus(answers()))
	dc.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("no"))
	})
	cmd := newCrewWaitCommand(client.NewFactory())
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	err := runCrewWait(context.Background(), dc, "ns", "demo", crewstate.ForAnswer, time.Second, cmd)
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Message, `list pods in namespace "ns"`) || !strings.Contains(ce.Hint, "list on pods") {
		t.Errorf("err = %v", err)
	}
}

func TestCrewWaitReconciledIgnoresPods(t *testing.T) {
	out, _, err := runWait(t, crewWithStatus(answers()), crewstate.ForReconciled, time.Second, waitAgent("coord"))
	if err != nil || out != "crew/demo is reconciled\n" {
		t.Errorf("out %q err %v", out, err)
	}
}
