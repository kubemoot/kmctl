package install

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/selfcmd"
)

func TestInstallAsksTheCrewAndShowsTheAnswer(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("create --raw /api/v1/namespaces/hello/services/moot-door:80/proxy/api/v1/discussions/hello"), "the question was not put: %v", rig.runner.ran())
	expect(t, rig.runner.has("get --raw", "/c1/stream"), "the stream was not read")
	expectContains(t, rig.out.String(), "Asking the crew a question", "The crew answered", "Paris.", "is installed (prod)")
	for _, c := range *rig.runner.calls {
		if strings.Contains(c.String(), "create --raw") {
			expectContains(t, c.Stdin, testQuestion)
		}
	}
}

const testQuestion = "What is the capital of France? Answer in one sentence."

func TestInstallWithoutAskPutsNoQuestion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil && !rig.runner.has("--raw"), "err=%v ran %v", err, rig.runner.ran())
}

// When the crew does not answer the install is done but says so, and the summary is still shown.
func TestInstallCrewThatDoesNotAnswer(t *testing.T) {
	for name, stream := range map[string]string{
		"no synthesis": "data: {\"type\":\"phase\"}\n",
		"an error":     "data: {\"type\":\"error\",\"error\":\"model unreachable\"}\n",
		"not started":  "data: {\"type\":\"synthesis\",\"content\":\"The discussion could not be started: x\"}\n",
	} {
		rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
			if c.Name == "kubectl" && c.Args[0] == "get" && len(c.Args) > 1 && c.Args[1] == "--raw" {
				return stream, nil
			}
			return "", nil
		}})
		err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion})
		expect(t, err != nil && strings.Contains(err.Error(), "the crew did not answer"), "%s: err = %v", name, err)
		expectContains(t, rig.out.String(), "is installed (prod)")
	}
}

func TestInstallDoorThatNeverStartsTheDiscussion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kubectl" && c.Args[0] == "create" && len(c.Args) > 1 && c.Args[1] == "--raw" {
			return "", clierr.New("503", "", nil)
		}
		return "", nil
	}})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion})
	expect(t, err != nil && strings.Contains(err.Error(), "could not start the discussion"), "err = %v", err)
}

// Uninstall with no record builds the plan from labelled objects only, never touches CRDs or the
// cluster, and always asks.
func TestUninstallWithNoRecord(t *testing.T) {
	labelled := func(c call) (string, error) {
		line := c.String()
		switch {
		case strings.Contains(line, "get namespace") && strings.Contains(line, "created-by"):
			return "namespace/nats\nnamespace/hello\n", nil
		case strings.Contains(line, "get secrets -n nats") && strings.Contains(line, "name=nats"):
			return "secret/sh.helm.release.v1.nats.v1\n", nil
		case strings.Contains(line, "get moots") && strings.Contains(line, "created-by"):
			return "moot.kubemoot.ai/hello\n", nil
		}
		return "", nil
	}
	t.Run("only labelled objects", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{respond: labelled, helmInstalled: true})
		err := rig.uninstall("y\n", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err == nil, "%v\n%s", err, rig.out)
		out := rig.out.String()
		expectContains(t, out, "the starter crew hello and its Moot", "the message bus (NATS)", "namespaces")
		expectAbsent(t, out, "custom resource definitions", "kind cluster", "kubemoot-operator", "cnpg", "ollama")
		expect(t, rig.runner.has("delete namespace nats"), "namespace not deleted: %v", rig.runner.ran())
	})
	t.Run("--yes does not answer the question", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{respond: labelled})
		err := rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err != nil, "went ahead on --yes alone")
		expect(t, !rig.runner.has("delete namespace"), "deleted")
	})
	t.Run("unlabelled namesakes are left alone", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{})
		err := rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err == nil && strings.Contains(rig.out.String(), "Nothing to remove: kmoot has not installed Kubemoot in prod."), "err=%v\n%s", err, rig.out)
		expect(t, !rig.runner.has("delete"), "deleted: %v", rig.runner.ran())
	})
	t.Run("an unknown context", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{})
		err := rig.uninstall("", UninstallOptions{Yes: true, Context: "nope"})
		expect(t, err == nil, "a context that is not there is nothing to remove, not a failure: %v", err)
		expectContains(t, rig.out.String(), "Nothing to remove: no context named nope. To install:")
		expect(t, !rig.runner.has("delete"), "deleted: %v", rig.runner.ran())
	})
}

// A CRD group that was there before the install is not the install's, so the uninstall never removes it.
func TestPreexistingCNPGCRDsAreNotRecordedOrRemoved(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{crds: []string{"clusters.postgresql.cnpg.io"}, objects: readyObjects("ollama-local")})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	rec := rig.record(t, "prod")
	expect(t, rec.Has("crd_group", "kubemoot.ai") && !rec.Has("crd_group", "cnpg.io"), "record: %v", rec.lines)
	plan, _ := rec.Plan(UninstallOptions{}, nil)
	expectAbsent(t, planText(plan), "cnpg.io")
	fresh := newRig(t, "ollama-local", depsOpts{})
	expect(t, fresh.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "fresh install failed")
	expect(t, fresh.record(t, "prod").Has("crd_group", "cnpg.io"), "a CRD group the install creates must be recorded")
}

func TestUninstallTimeout(t *testing.T) {
	rig := newRig(t, "x", depsOpts{helmInstalled: true})
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true, Timeout: 90 * 1e9})
	expect(t, err == nil, "%v", err)
	expect(t, rig.runner.has("delete namespace nats", "--timeout=90s") && rig.runner.has("helm uninstall nats", "--timeout 90s"), "%v", rig.runner.ran())
	def := newRig(t, "x", depsOpts{helmInstalled: true})
	writeRecord(t, def, "prod", existingInstall...)
	_ = def.uninstall("", UninstallOptions{Yes: true})
	expect(t, def.runner.has("delete namespace nats", "--timeout=600s"), "default is the shell's 600s")
}

func TestInstallWithoutAskEndsOnTheReadinessCheck(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install failed")
	expectContains(t, rig.out.String(), "Checking that the crew is ready", "is installed (prod)")
	expectAbsent(t, rig.out.String(), "Asking the crew")
	expect(t, !rig.runner.has("--raw") && !strings.Contains(rig.out.String(), "The crew answered"), "a question was put")
}

func TestAskAddsAStepAfterTheCheck(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion}) == nil, "install failed")
	out := rig.out.String()
	expect(t, strings.Index(out, "Checking that the crew is ready") < strings.Index(out, "Asking the crew a question"), "order:\n%s", out)
}

func TestCommandNameIsKmctlOnThePathElseTheRunningBinary(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/kubectl-kmoot", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	exe := func(p string) func() (string, error) { return func() (string, error) { return p, nil } }
	expect(t, selfcmd.Resolve("windows", found, exe("/x/kubectl-kmoot-124")) == "kubectl kmoot", "on the path")
	expect(t, selfcmd.Resolve("windows", missing, exe(`C:\Users\a\kmoot-124.exe`)) == `C:\Users\a\kmoot-124.exe`, "not on the path")
	expect(t, selfcmd.Resolve("windows", missing, exe(`C:\My Tools\kmoot.exe`)) == `& 'C:\My Tools\kmoot.exe'`, "quoted for PowerShell when it has spaces")
	expect(t, selfcmd.Resolve("linux", missing, func() (string, error) { return "", errors.New("no") }) == "kubectl kmoot", "unknown binary")
	expect(t, selfcmd.Resolve("linux", missing, exe("")) == "kubectl kmoot", "empty path")
}

func TestPrintedCommandsUseTheCommandNameAndNeverWrap(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.Command = func() string { return `"C:\My Tools\kmoot-124.exe"` }
	rig.width = 60
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install failed")
	out := rig.out.String()
	for _, cmd := range []string{
		`"C:\My Tools\kmoot-124.exe" --context prod conversation ask hello '<your question>' -n hello`,
		`"C:\My Tools\kmoot-124.exe" uninstall --context prod`,
		"kubectl --context prod port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80",
	} {
		expectContains(t, out, "\n       "+cmd+"\n")
	}
	expectContains(t, out, "The first answer loads the model, so allow a minute or two.")
	expect(t, strings.Index(out, "conversation ask hello") < strings.Index(out, "port-forward"), "the example command comes first")
}

func TestSummaryNamesTheModelsTheCrewUsesAndNoPlurals(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{embedModel: "nomic-embed-text"})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install failed")
	out := flatten(rig.out.String())
	expectContains(t, out, "Models chat ", ", embeddings nomic-embed-text")
	expectAbsent(t, out, "(s)", "model(s)")
	expect(t, modelCount(1) == "1 model" && modelCount(0) == "0 models" && modelCount(3) == "3 models", "modelCount")
}

func TestReadinessCheckEndsOnStateAndSendsNoModelCall(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{objects: readyObjects("ollama-local")})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{}}, cluster: cluster}
	ok, err := r.crewAgentsReady(t.Context())
	expect(t, err == nil && ok, "ready crew and agents: %v %v", ok, err)
	expect(t, hasModel([]string{"qwen3:8b-kubemoot", "nomic-embed-text:latest"}, "nomic-embed-text") && !hasModel([]string{"a:1"}, "b"), "hasModel")
	expect(t, !rig.runner.has("chat", "generate", "--raw"), "the check called a model: %v", rig.runner.ran())
}

func TestReadinessCheckWaitsForEveryAgentAndTheModels(t *testing.T) {
	objs := readyObjects("ollama-local")
	for _, o := range objs {
		if u, ok := o.(*unstructuredPod); ok && u.GetKind() == "Agent" {
			u.Object["status"] = map[string]any{"ready": false}
		}
	}
	rig := newRig(t, "ollama-local", depsOpts{cluster: newTestCluster(t, clusterOpts{objects: objs})})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, ReadinessTimeout: time.Minute})
	expect(t, err != nil && strings.Contains(err.Error(), "Checking that the crew is ready") && strings.Contains(err.Error(), "did not become ready within 1m0s"), "err = %v", err)
	expectAbsent(t, rig.out.String(), "is installed (prod)")

	host := modelRig(t, &ollamaFake{}, "")
	r := &run{in: &Installer{D: host.Deps}, model: ModelChoice{Host: &HostServer{Engine: EngineOllama, URL: "http://localhost:11434"}, Pick: ModelPick{Base: "qwen3:8b"}}}
	_, err = r.modelsServed(t.Context())
	expect(t, err == nil, "a server that answers: %v", err)
}

// A kind cluster whose context is gone from the kubeconfig is found by name and removed.
func TestUninstallFindsAKindClusterWhoseContextIsGone(t *testing.T) {
	rig := newRig(t, "x", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "get" {
			return "kubemoot\n", nil
		}
		return "", nil
	}})
	err := rig.uninstall("y\n", UninstallOptions{Yes: true, Context: "kind-kubemoot"})
	expect(t, err == nil, "uninstall: %v\n%s", err, rig.out)
	expectContains(t, rig.out.String(), "kind lists the cluster kubemoot", "Deleting the kind cluster kubemoot")
	expect(t, rig.runner.has("kind", "delete", "cluster", "--name", "kubemoot"), "the cluster was not deleted: %v", rig.runner.ran())

	none := newRig(t, "x", depsOpts{})
	expect(t, none.uninstall("", UninstallOptions{Yes: true, Context: "kind-other"}) == nil, "no such kind cluster is not a failure")
	expectContains(t, none.out.String(), "Nothing to remove: no context named kind-other. To install:")
}
