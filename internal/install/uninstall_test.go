package install

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

func writeRecord(t *testing.T, rig *installRig, contextName string, lines ...string) string {
	t.Helper()
	rec := &Record{Path: RecordPath(rig.StateDir, contextName)}
	for _, l := range lines {
		k, v, _ := strings.Cut(l, "=")
		if err := rec.Add(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Path
}

func (r *installRig) uninstall(stdin string, o UninstallOptions) error {
	u := &Uninstaller{D: r.Deps, UI: plainUI(r.testDeps, stdin), O: o}
	return u.Run(context.Background())
}

var existingInstall = []string{"context=prod", "cluster_created=false", "fingerprint_uid=" + testUID, "fingerprint_server=" + testServer,
	"namespace=nats", "namespace=hello", "release=nats/nats", "release=kubemoot-operator/kubemoot", "moot=hello", "crd_group=kubemoot.ai"}

// Uninstall removes what the record names in the order it names it, and nothing else.
func TestUninstallRemovesExactlyTheRecord(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{helmInstalled: true, respond: crdsUntilDeleted("customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\ncustomresourcedefinition.apiextensions.k8s.io/certificates.cert-manager.io\n")})
	path := writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	ran := strings.Join(rig.runner.ran(), "\n")
	expectInOrder(t, ran, "delete moot hello", "helm uninstall kubemoot-operator -n kubemoot", "helm uninstall nats -n nats",
		"delete customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai", "delete namespace nats", "delete namespace hello")
	expectAbsent(t, ran, "cert-manager", "kind delete", "delete namespace kube", "delete namespace default", "delete namespace ollama", "cnpg", "kubemoot-vectors")
	_, statErr := os.Stat(path)
	expect(t, statErr != nil, "the record was not forgotten")
}

// The Ollama objects go with their models volume, after the Deployment that mounts it; the namespace goes last.
func TestUninstallRemovesTheOllamaModelsVolume(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{helmInstalled: true, respond: crdsUntilDeleted("customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\n")})
	writeRecord(t, rig, "prod", append([]string{"namespace=ollama", "manifest=ollama.yaml"}, existingInstall...)...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	ran := strings.Join(rig.runner.ran(), "\n")
	expectInOrder(t, ran, "delete deployment,service ollama -n ollama", "delete pvc ollama-models -n ollama", "delete namespace ollama")
}

func expectInOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	last := -1
	for _, p := range parts {
		at := strings.Index(text, p)
		expect(t, at >= 0 && at >= last, "%q missing or out of order in:\n%s", p, text)
		last = at
	}
}

func TestUninstallPlanOnlyChangesNothing(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	path := writeRecord(t, rig, "prod", existingInstall...)
	if err := rig.uninstall("", UninstallOptions{PlanOnly: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rig.out.String(), "Removes what kubectl kmoot install added to prod") || !strings.Contains(flatten(rig.out.String()), "Kubemoot the operator and the message bus (NATS), with their definitions and namespaces") {
		t.Errorf("plan not shown:\n%s", rig.out)
	}
	for _, line := range rig.runner.ran() {
		if strings.Contains(line, "delete") || strings.Contains(line, "uninstall") {
			t.Errorf("--plan ran %s", line)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("--plan forgot the record")
	}
}

func TestUninstallAsksBeforeDeleting(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, rig, "prod", existingInstall...)
	if err := rig.uninstall("n\n", UninstallOptions{}); err != ErrCancelled {
		t.Fatalf("err = %v", err)
	}
	if rig.runner.has("delete") || rig.runner.has("helm uninstall") {
		t.Errorf("deleted after a no: %v", rig.runner.ran())
	}
	if err := rig.uninstall("", UninstallOptions{}); err == nil {
		t.Error("with no answer and no --yes it must not delete")
	}
}

// A cluster kmoot created is deleted whole, with kind; a cluster it did not create is never deleted.
func TestUninstallDeletesOnlyAKindClusterItCreated(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"kind-kubemoot", "prod"}})
	writeRecord(t, rig, "kind-kubemoot", "context=kind-kubemoot", "cluster_created=true", "kind_name=kubemoot",
		"fingerprint_uid="+testUID, "fingerprint_server="+testServer, "namespace=nats")
	if err := rig.uninstall("", UninstallOptions{Yes: true, Context: "kind-kubemoot"}); err != nil {
		t.Fatal(err)
	}
	if !rig.runner.has("kind delete cluster --name kubemoot") || rig.runner.has("kubectl delete") {
		t.Errorf("%v", rig.runner.ran())
	}
	if !strings.Contains(rig.out.String(), "and everything in it, including anything added since the install") {
		t.Errorf("no warning:\n%s", rig.out)
	}
	other := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, other, "prod", existingInstall...)
	_ = other.uninstall("", UninstallOptions{Yes: true})
	if other.runner.has("kind delete") {
		t.Error("a cluster the install did not create was deleted")
	}
}

func TestUninstallRefusals(t *testing.T) {
	t.Run("no record", uninstallNoRecord)
	t.Run("two records need --context", uninstallTwoRecords)
	t.Run("another cluster behind the same context name", uninstallOtherCluster)
	t.Run("a Moot it did not create", uninstallForeignMoot)
	t.Run("a hostile record", uninstallHostileRecord)
	t.Run("the context is gone and kind no longer lists the cluster", uninstallGoneNoKind)
	t.Run("the context is gone but kind still lists the cluster", uninstallGoneWithKind)
}

func uninstallNoRecord(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "no record"), "err = %#v", err)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"}) == nil, "no record and nothing labelled is nothing to delete")
}

func uninstallTwoRecords(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, rig, "prod", existingInstall...)
	writeRecord(t, rig, "staging", "context=staging", "cluster_created=false", "namespace=nats")
	ce, ok := clierr.As(rig.uninstall("", UninstallOptions{Yes: true}))
	expect(t, ok, "no explained error")
	if ok {
		expectContains(t, ce.Hint, "staging", "prod")
	}
}

func uninstallOtherCluster(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	writeRecord(t, rig, "prod", "context=prod", "cluster_created=false", "fingerprint_uid=a-different-uid", "fingerprint_server="+testServer, "namespace=nats")
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "not the cluster kmoot installed into"), "err = %v", err)
	expect(t, !rig.runner.has("delete"), "deleted in another cluster")
}

func uninstallForeignMoot(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{objects: append(readyObjects("x"), mootNamed("team-a"))})
	rig := newRig(t, "x", depsOpts{cluster: cluster})
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "team-a"), "err = %v", err)
	expect(t, !rig.runner.has("delete"), "deleted despite a Moot of someone else's")
}

func uninstallHostileRecord(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	_ = os.MkdirAll(rig.StateDir, 0o700)
	_ = os.WriteFile(RecordPath(rig.StateDir, "prod"), []byte("context=prod\nnamespace=kube-system\n"), 0o600)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"}) != nil, "a record naming kube-system was trusted")
	expect(t, !rig.runner.has("delete"), "deleted from a hostile record")
}

const goneKindRecord = "context=kind-kubemoot cluster_created=true kind_name=kubemoot"

func writeGoneKind(t *testing.T, rig *installRig) {
	writeRecord(t, rig, "kind-kubemoot", append(strings.Fields(goneKindRecord), "fingerprint_uid="+testUID, "fingerprint_server="+testServer)...)
}

func uninstallGoneNoKind(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"prod"}})
	writeGoneKind(t, rig)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "kind does not list"), "err = %v", err)
}

func uninstallGoneWithKind(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"prod"}, respond: func(c call) (string, error) {
		if c.Name == "kind" {
			return "kubemoot\n", nil
		}
		return "", nil
	}})
	writeGoneKind(t, rig)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) != nil, "--yes answered for a context that is gone")
	expect(t, rig.uninstall("y\n", UninstallOptions{Yes: true}) == nil, "uninstall failed")
	expect(t, rig.runner.has("kind delete cluster --name kubemoot"), "%v", rig.runner.ran())
}

// kind removes the cluster's context from the user's own kubeconfig, so it runs unpinned.
func TestUninstallRunsKindDeleteAgainstTheUsersKubeconfig(t *testing.T) {
	rig := newRig(t, "x", depsOpts{contexts: []string{"kind-kubemoot"}})
	writeRecord(t, rig, "kind-kubemoot", "context=kind-kubemoot", "cluster_created=true", "kind_name=kubemoot", "fingerprint_uid="+testUID, "fingerprint_server="+testServer)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) == nil, "uninstall failed")
	for _, c := range *rig.runner.calls {
		if c.Name == "kind" && c.Args[0] == "delete" {
			expect(t, c.Kubeconfig == "", "kind delete used the private kubeconfig %q", c.Kubeconfig)
			return
		}
	}
	t.Error("kind delete did not run")
}

// The chart ships Kubemoot objects with finalizers only the operator removes: they go first, while it runs, and the
// chart after.
func TestUninstallDeletesKubemootObjectsBeforeTheOperatorChart(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{helmInstalled: true, respond: crdsUntilDeleted("customresourcedefinition.apiextensions.k8s.io/embeddingmodels.kubemoot.ai\ncustomresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\ncustomresourcedefinition.apiextensions.k8s.io/certificates.cert-manager.io\n")})
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	ran := strings.Join(rig.runner.ran(), "\n")
	expectInOrder(t, ran, "delete embeddingmodels.kubemoot.ai,crews.kubemoot.ai --all -A", "helm uninstall kubemoot-operator -n kubemoot")
	expectAbsent(t, ran, "cert-manager.io --all")
}

// An object whose finalizer the operator cannot finish is named, with what to do; the chart is not uninstalled over it
// and no finalizer is stripped.
func TestUninstallNamesAnObjectTheOperatorCannotFinish(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{helmInstalled: true, respond: func(c call) (string, error) {
		if c.Name != "kubectl" || len(c.Args) < 2 {
			return "", nil
		}
		switch {
		case c.Args[0] == "get" && c.Args[1] == "crd":
			return "customresourcedefinition.apiextensions.k8s.io/embeddingmodels.kubemoot.ai\n", nil
		case c.Args[0] == "delete" && c.Args[1] == "embeddingmodels.kubemoot.ai":
			return "", errors.New("timed out waiting for the condition")
		case c.Args[0] == "get" && c.Args[1] == "embeddingmodels.kubemoot.ai":
			return "embeddingmodel.kubemoot.ai/nomic-embed\n", nil
		}
		return "", nil
	}})
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err != nil, "want a failure\n%s", rig.out)
	text := err.Error() + rig.out.String()
	expectContains(t, text, "embeddingmodel.kubemoot.ai/nomic-embed did not go away", "the operator could not finish removing it")
	ran := strings.Join(rig.runner.ran(), "\n")
	expectAbsent(t, ran, "helm uninstall kubemoot-operator", "patch", "finalizers")
}

// crdsUntilDeleted answers `get crd -o name` with the given list until a CRD delete has been seen, then with the one
// CRD that is not Kubemoot's: the cluster as the uninstall leaves it.
func crdsUntilDeleted(list string) func(call) (string, error) {
	deleted := false
	return func(c call) (string, error) {
		if c.Name != "kubectl" || len(c.Args) < 2 {
			return "", nil
		}
		if c.Args[0] == "delete" && strings.HasPrefix(c.Args[1], "customresourcedefinition") {
			deleted = true
		}
		if isCRDList(c) && !deleted {
			return list, nil
		}
		if isCRDList(c) {
			return "customresourcedefinition.apiextensions.k8s.io/certificates.cert-manager.io\n", nil
		}
		return "", nil
	}
}
