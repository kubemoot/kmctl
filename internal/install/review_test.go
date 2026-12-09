package install

import (
	"context"
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestInstallRejectsABadKindNameBeforeRecordingAnything(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{NewKind: true, KindName: "Foo", ModelServer: "cpu", Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "not a valid kind cluster name"), "err = %v", err)
	expect(t, len(*rig.runner.calls) == 0, "ran commands: %v", rig.runner.ran())
}

// kind makes its context current; the install puts the user's own back.
func TestInstallKeepsTheUsersCurrentContext(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.kube.current = "prod"
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	create := rig.runner.firstIndex("kind create cluster")
	restore := rig.runner.firstIndex("kubectl config use-context prod")
	expect(t, create >= 0 && restore > create, "current context not restored: %v", rig.runner.ran())
}

func TestPlanRefusesACreatedClusterWithNoName(t *testing.T) {
	path := t.TempDir() + "/r.state"
	rec := &Record{Path: path, lines: []string{"context=kind-x", "cluster_created=true"}}
	_, err := rec.Plan(UninstallOptions{}, nil)
	expect(t, err != nil, "a nameless created cluster was planned")
	_, err = LoadRecord(writeFile(t, path, "context=kind-x\ncluster_created=true\n"))
	expect(t, errors.Is(err, ErrRecordUntrusted), "loaded: %v", err)
}

func TestUninstallGoneContextNeedsACreatedKindCluster(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"prod"}, respond: func(c call) (string, error) {
		if c.Name == "kind" {
			return "kubemoot\n", nil
		}
		return "", nil
	}})
	writeRecord(t, rig, "kind-kubemoot", "context=kind-kubemoot", "cluster_created=false", "fingerprint_uid="+testUID, "fingerprint_server="+testServer, "namespace=nats")
	err := rig.uninstall("y\n", UninstallOptions{Yes: true})
	expect(t, err != nil, "went ahead")
	expect(t, !rig.runner.has("kubectl delete") && !rig.runner.has("helm uninstall"), "ran kubectl or helm unpinned: %v", rig.runner.ran())
}

type failingList struct{ *KubeCluster }

func (failingList) List(context.Context, schema.GroupVersionResource, string) ([]unstructured.Unstructured, error) {
	return nil, errors.New("forbidden")
}

func TestUninstallStopsWhenItCannotListMoots(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{cluster: nil})
	rig.kube.pinned = failingList{newTestCluster(t, clusterOpts{})}
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "cannot list the Moots"), "err = %v", err)
	expect(t, !rig.runner.has("delete"), "deleted without knowing the Moots")
}

// A bare Enter at the uninstall question is no.
func TestUninstallEnterMeansNo(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, rig, "prod", existingInstall...)
	expect(t, rig.uninstall("\n", UninstallOptions{}) == ErrCancelled, "Enter deleted")
	expect(t, !rig.runner.has("delete"), "deleted")
}

func TestUninstallRefusesARecordOfAnotherContextName(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, rig, "a/b", "context=a/b", "cluster_created=false", "namespace=nats")
	err := rig.uninstall("", UninstallOptions{Yes: true, Context: "a_b"})
	expect(t, err != nil, "a_b took the record of a/b")
}
