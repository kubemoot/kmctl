package install

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// The Kubemoot chart renders its vector store only when the API server serves the CloudNativePG Cluster kind, so the
// document store step ends only once the definition is Established: the wait polls the state, and it ends on it.
func TestAddonsWaitForTheCNPGClusterKindToBeEstablished(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{cnpgNotEstablished: true})
	rig := newRig(t, "ollama-local", depsOpts{})
	sleeps := 0
	rig.Sleep = func(time.Duration) {
		sleeps++
		if sleeps < 3 {
			return
		}
		// the API server finishes establishing the definition
		if _, err := cluster.Dyn.Resource(gvrCRD).Update(context.Background(), cnpgClusterCRDObject(true), metav1.UpdateOptions{}); err != nil {
			t.Error(err)
		}
	}
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 30 * time.Minute}}, target: Target{Context: "prod"}, cluster: cluster, tmp: t.TempDir(), kubectl: rig.Run, rec: &Record{Path: filepath.Join(t.TempDir(), "rec.state")}}
	err := r.addons(t.Context())
	expect(t, err == nil, "addons: %v", err)
	expect(t, sleeps >= 3, "the step returned before the definition was Established (polls: %d)", sleeps)
	ran := strings.Join(rig.runner.ran(), "\n")
	expectContains(t, ran, "cnpg")
	expectAbsent(t, ran, "kubemoot-operator")
}

// A definition that never becomes Established ends the step with what it waited for, not with a silent hang.
func TestAddonsNameTheCNPGAPIWhenItNeverComesUp(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { now = now.Add(time.Minute); return now }
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 3 * time.Minute}}, target: Target{Context: "prod"},
		cluster: newTestCluster(t, clusterOpts{cnpgNotEstablished: true}), tmp: t.TempDir(), kubectl: rig.Run, rec: &Record{Path: filepath.Join(t.TempDir(), "rec.state")}}
	err := r.addons(t.Context())
	expect(t, err != nil && strings.Contains(err.Error(), "CloudNativePG"), "err = %v", err)
}

// CloudNativePG installed earlier (a rerun, or a cluster that had it) needs no wait: the definition is Established at
// the first read, and the step ends without a poll.
func TestAddonsDoNotWaitWhenCNPGWasInstalledEarlier(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	sleeps := 0
	rig.Sleep = func(time.Duration) { sleeps++ }
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 30 * time.Minute}}, target: Target{Context: "prod"},
		cluster: newTestCluster(t, clusterOpts{}), tmp: t.TempDir(), kubectl: rig.Run, rec: &Record{Path: filepath.Join(t.TempDir(), "rec.state")}}
	expect(t, r.addons(t.Context()) == nil, "addons failed")
	expect(t, sleeps == 0, "the step waited %d times for a definition that was already Established", sleeps)
}

// An Established definition whose Clusters cannot be listed yet keeps the step waiting, and a list that never answers
// ends it naming CloudNativePG.
func TestAddonsKeepWaitingWhileTheClusterKindCannotBeListed(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{})
	cluster.Dyn.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "clusters", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("the server could not find the requested resource")
	})
	rig := newRig(t, "ollama-local", depsOpts{})
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { now = now.Add(time.Minute); return now }
	polls := 0
	rig.Sleep = func(time.Duration) { polls++ }
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 3 * time.Minute}}, target: Target{Context: "prod"},
		cluster: cluster, tmp: t.TempDir(), kubectl: rig.Run, rec: &Record{Path: filepath.Join(t.TempDir(), "rec.state")}}
	err := r.addons(t.Context())
	expect(t, err != nil && strings.Contains(err.Error(), "CloudNativePG"), "err = %v", err)
	expect(t, polls >= 1, "it gave up without polling the list again (polls: %d)", polls)
}

func TestCRDEstablishedReadsTheCondition(t *testing.T) {
	crd := func(status map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"status": status}}
	}
	for name, tc := range map[string]struct {
		obj  *unstructured.Unstructured
		want bool
	}{
		"no status":             {&unstructured.Unstructured{Object: map[string]any{}}, false},
		"no conditions":         {crd(map[string]any{}), false},
		"Established False":     {crd(map[string]any{"conditions": []any{map[string]any{"type": "Established", "status": "False"}}}), false},
		"only another type":     {crd(map[string]any{"conditions": []any{map[string]any{"type": "NamesAccepted", "status": "True"}}}), false},
		"a malformed condition": {crd(map[string]any{"conditions": []any{"Established", int64(7), map[string]any{"type": int64(1), "status": true}}}), false},
		"Established True":      {crd(map[string]any{"conditions": []any{map[string]any{"type": "NamesAccepted", "status": "True"}, map[string]any{"type": "Established", "status": "True"}}}), true},
	} {
		expect(t, crdEstablished(tc.obj) == tc.want, "%s: got %v", name, !tc.want)
	}
}
