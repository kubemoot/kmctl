package install

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
