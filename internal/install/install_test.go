package install

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// installRig is a fake machine with a fake cluster, and a record of every command and values file.
type installRig struct {
	*testDeps
	ascii  bool              // draw the marks of the trail in ASCII
	width  int               // the terminal width the UI draws at, 0 for none
	values map[string]string // the content of each --values file, by base name, as the command saw it
}

func newRig(t *testing.T, server string, o depsOpts) *installRig {
	t.Helper()
	rig := &installRig{values: map[string]string{}}
	inner := o.respond
	o.respond = func(c call) (string, error) {
		for i, a := range c.Args {
			if a == "--values" && i+1 < len(c.Args) {
				if data, err := os.ReadFile(c.Args[i+1]); err == nil {
					rig.values[baseName(c.Args[i+1])] = string(data)
				}
			}
		}
		if inner != nil {
			return inner(c)
		}
		return "", nil
	}
	if o.cluster == nil {
		o.cluster = newTestCluster(t, clusterOpts{objects: readyObjects(server)})
	}
	if o.contexts == nil {
		o.contexts = []string{"prod", "staging"}
	}
	rig.testDeps = newTestDeps(t, o)
	return rig
}

// modelFile is the model file the install wrote: the ModelServer and the Models it applied.
func (r *installRig) modelFile(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(r.ModelFilePath())
	if err != nil {
		t.Fatalf("no model file: %v", err)
	}
	return string(data)
}

func baseName(p string) string { return p[strings.LastIndex(p, "/")+1:] }

func (r *installRig) install(stdin string, o Options) error {
	if o.KindName == "" {
		o.KindName = DefaultKindName
	}
	in := &Installer{D: r.Deps, UI: plainUI(r.testDeps, stdin), O: o}
	in.UI.width = r.width
	in.UI.ASCII = r.ascii
	return in.Run(context.Background())
}

func (r *installRig) record(t *testing.T, contextName string) *Record {
	t.Helper()
	rec, err := LoadRecord(RecordPath(r.StateDir, contextName))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

var ollamaHost = depsOpts{http: hostRoutes(map[string]string{"/api/tags": ollamaTags})}

// A fully flagged run asks nothing: stdin is empty and the install still finishes, on a new kind cluster
// with the host Ollama registered through the host gateway.
func TestInstallFullyFlaggedAsksNothing(t *testing.T) {
	rig := newRig(t, "ollama-host", ollamaHost)
	err := rig.install("", Options{NewKind: true, ModelServer: "host", Yes: true})
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	kindAt := rig.runner.firstIndex("kind create cluster --name kubemoot")
	expect(t, kindAt >= 0 && rig.runner.firstIndex("helm upgrade --install nats") > kindAt, "kind must be created first: %v", rig.runner.ran())
	expectContains(t, rig.modelFile(t), "name: ollama-host", "type: ollama", "endpoint: http://172.18.0.1:11434",
		"model: qwen2.5:7b", "model: llama3.2:3b", "memoryMiB: 16384")
	expect(t, !rig.runner.has("ollama.yaml") && !rig.runner.has("-n", "ollama"), "a host server needs no Ollama in the cluster")
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Get("cluster_created") == "true" && rec.Get("kind_name") == "kubemoot" && rec.Get("fingerprint_uid") == testUID, "record: %v", rec.lines)
	expect(t, !rec.Has("namespace", "ollama") && !rec.Has("manifest", "ollama.yaml"), "the host install did not make the Ollama manifest: %v", rec.lines)
	expectContains(t, rig.out.String(), "is installed (kind-kubemoot)", "Ollama", "kmctl uninstall --context kind-kubemoot")
}

// Every command after the cluster exists talks to a private kubeconfig, never the user's.
func TestInstallPinsEveryCommandToAPrivateKubeconfig(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}); err != nil {
		t.Fatal(err)
	}
	for _, c := range *rig.runner.calls {
		switch c.Name {
		case "kubectl", "helm":
			if c.Name == "helm" && c.Args[0] == "show" {
				continue // reads a chart, no cluster: the plan reads the embedding model's name this way
			}
			if c.Kubeconfig == "" && !strings.Contains(strings.Join(c.Args, " "), "--kube-context prod") {
				t.Errorf("unpinned command: %s", c)
			}
		}
	}
	if len(rig.kube.pins) != 1 || rig.kube.pins[0] != "prod" {
		t.Errorf("pins = %v", rig.kube.pins)
	}
}

func TestInstallCPUModelRunsOllamaInTheCluster(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	expectContains(t, rig.modelFile(t), "name: ollama-local", "endpoint: http://ollama.ollama:11434", "model: qwen2.5:1.5b", "memoryMiB: 6144")
	applied := false
	for _, c := range *rig.runner.calls {
		applied = applied || (c.Name == "kubectl" && c.Args[0] == "apply" && strings.Contains(c.Stdin, "ollama/ollama:"))
	}
	expect(t, applied, "the CPU Ollama manifest was not applied")
	rec := rig.record(t, "prod")
	expect(t, rec.Get("cluster_created") == "false" && rec.Has("manifest", "ollama.yaml") && rec.Get("kind_name") == "", "existing cluster record: %v", rec.lines)
	expectContains(t, rig.out.String(), "slow")
}

func TestInstallVLLMHostServer(t *testing.T) {
	rig := newRig(t, "vllm-host", depsOpts{http: hostRoutes(map[string]string{"/v1/models": vllmModels})})
	if err := rig.install("", Options{Context: "prod", ModelServer: "host", Yes: true}); err != nil {
		t.Fatal(err)
	}
	ms := rig.modelFile(t)
	for _, want := range []string{"name: vllm-host", "type: vllm", "model: Qwen/Qwen2.5-7B-Instruct", "endpoint: http://host.minikube.internal:8000"} {
		if !strings.Contains(ms, want) {
			t.Errorf("lacks %q:\n%s", want, ms)
		}
	}
	if strings.Contains(ms, "\n  endpoint:") {
		t.Errorf("a vllm server has no spec.endpoint:\n%s", ms)
	}
	if !strings.Contains(rig.out.String(), "vLLM") {
		t.Errorf("what was found must be named:\n%s", rig.out)
	}
}

// The chart and the manifests are one release: the newest final that publishes the installer manifests
// (no version is typed in kmctl), or the one --version names.
func TestInstallVersionIsTheNewestFinalOrTheOneAsked(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}); err != nil {
		t.Fatal(err)
	}
	if !rig.runner.has("helm", "upgrade --install kubemoot-operator oci://ghcr.io/kubemoot/charts/kubemoot-operator", "--version 0.99.0") ||
		!rig.runner.has("helm show crds", "--version 0.99.0") {
		t.Errorf("0.99.0 not pinned:\n%s", strings.Join(rig.runner.ran(), "\n"))
	}
	if rec := rig.record(t, "prod"); rec.Get("version") != "0.99.0" {
		t.Errorf("record: %v", rec.lines)
	}
	pinned := newRig(t, "ollama-local", depsOpts{})
	if err := pinned.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Version: "0.98.0"}); err != nil {
		t.Fatal(err)
	}
	if !pinned.runner.has("upgrade --install kubemoot-operator", "--version 0.98.0") || pinned.runner.has("show chart") {
		t.Errorf("--version ignored:\n%s", strings.Join(pinned.runner.ran(), "\n"))
	}
}

// The memory check comes before anything changes.
func TestInstallStopsKindlyOnLowMemoryBeforeChangingAnything(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{meminfo: meminfo2G})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Message, "Not enough memory") || !strings.Contains(ce.Message, "2.0 GiB free") || !strings.Contains(ce.Message, "3.0 GiB needed") {
		t.Fatalf("err = %#v", err)
	}
	for _, line := range rig.runner.ran() {
		for _, mutating := range []string{"kind create", "helm upgrade", "kubectl apply", "kubectl label", "kubectl delete"} {
			if strings.HasPrefix(line, mutating) || strings.Contains(line, mutating) {
				t.Errorf("changed something before the memory check: %s", line)
			}
		}
	}
	if _, err := os.Stat(RecordPath(rig.StateDir, "kind-kubemoot")); err == nil {
		t.Error("a record was written")
	}
}

func TestInstallChecksTheClusterMemoryForAnExistingContext(t *testing.T) {
	small := newTestCluster(t, clusterOpts{memGiB: 2})
	rig := newRig(t, "ollama-local", depsOpts{cluster: small})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	if ce, ok := clierr.As(err); !ok || !strings.Contains(ce.Message, "in the cluster") || !strings.Contains(ce.Message, "2.0 GiB free") {
		t.Fatalf("err = %#v", err)
	}
	if rig.runner.has("helm upgrade") || rig.runner.has("kind") {
		t.Errorf("changed something: %v", rig.runner.ran())
	}
}

// The questions, through --plain prompts on stdin.
func TestInstallPlainPromptsFromStdin(t *testing.T) {
	t.Run("choosing an existing context", plainChoosesContext)
	t.Run("enter takes the default, a new kind cluster", plainEnterTakesKind)
	t.Run("three questions, three lines", plainThreeQuestions)
	t.Run("the CPU model is the second choice", plainCPUSecond)
	t.Run("declining the confirmation changes nothing", plainDecline)
}

func plainChoosesContext(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	// 1 is the new kind cluster, 2 the first context
	err := rig.install("2\ny\n", Options{ModelServer: "cpu"})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectContains(t, rig.out.String(), "1. A new kind cluster named kubemoot", "2. Install into the existing context prod")
	expect(t, rig.record(t, "prod").Get("context") == "prod" && !rig.runner.has("kind create"), "did not install into prod: %v", rig.runner.ran())
}

func plainEnterTakesKind(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("\ny\n", Options{ModelServer: "cpu"}) == nil, "install failed")
	expect(t, rig.runner.has("kind create cluster --name kubemoot"), "kind not created: %v", rig.runner.ran())
}

func plainThreeQuestions(t *testing.T) {
	rig := newRig(t, "ollama-host", ollamaHost)
	// where: the third entry (staging), model server: the host Ollama (1), model: the default (Enter), proceed: yes
	err := rig.install("3\n1\n\ny\n", Options{})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expect(t, rig.record(t, "staging").Get("context") == "staging" && strings.Contains(rig.modelFile(t), "ollama-host"),
		"answers not bound: %v", rig.runner.ran())
}

func plainCPUSecond(t *testing.T) {
	rig := newRig(t, "ollama-local", ollamaHost)
	expect(t, rig.install("2\n2\n\n", Options{}) == nil, "install failed")
	expectContains(t, rig.modelFile(t), "ollama-local")
}

func plainDecline(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("2\nn\n", Options{ModelServer: "cpu"})
	expect(t, err == ErrCancelled, "err = %v", err)
	expect(t, !rig.runner.has("helm upgrade") && !rig.runner.has("kubectl apply"), "changed something: %v", rig.runner.ran())
}

func TestInstallOffersTheCPUModelWhenNoServerIsFound(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		rig := newRig(t, "ollama-local", depsOpts{})
		if err := rig.install("2\ny\n", Options{Context: "prod"}); err != nil {
			t.Fatalf("%v\n%s", err, rig.out)
		}
		if !strings.Contains(rig.out.String(), "No Ollama or OpenAI-compatible server answered on this machine") || !strings.Contains(rig.out.String(), "slow") {
			t.Errorf("the CPU offer must say answers will be slow:\n%s", rig.out)
		}
	})
	t.Run("declined", func(t *testing.T) {
		rig := newRig(t, "ollama-local", depsOpts{})
		err := rig.install("1\n", Options{Context: "prod"})
		if ce, ok := clierr.As(err); !ok || !strings.Contains(ce.Hint, "ollama.com/download") {
			t.Errorf("err = %#v", err)
		}
		if rig.runner.has("helm upgrade") {
			t.Error("changed something")
		}
	})
	t.Run("--yes takes the CPU model", func(t *testing.T) {
		rig := newRig(t, "ollama-local", depsOpts{})
		if err := rig.install("", Options{Context: "prod", Yes: true}); err != nil {
			t.Fatal(err)
		}
	})
}

// With no terminal and nothing on stdin, a question that cannot be asked stops the install and names
// the flag that answers it.
func TestInstallNamesTheFlagForAQuestionItCannotAsk(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{ModelServer: "cpu"})
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Hint, "--context NAME") || !strings.Contains(ce.Hint, "--new-kind") {
		t.Fatalf("err = %#v", err)
	}
	if rig.runner.has("helm upgrade") || rig.runner.has("kind create") {
		t.Errorf("changed something: %v", rig.runner.ran())
	}
}

func TestInstallRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    Options
		d    depsOpts
		want string
	}{
		{"unknown context", Options{Context: "nope", ModelServer: "cpu", Yes: true}, depsOpts{}, "no context named nope"},
		{"both targets", Options{Context: "prod", NewKind: true, ModelServer: "cpu", Yes: true}, depsOpts{}, "exclude each other"},
		{"bad model server", Options{Context: "prod", ModelServer: "gpu", Yes: true}, depsOpts{}, `"gpu" is not host or cpu`},
		{"host asked, none found", Options{Context: "prod", ModelServer: "host", Yes: true}, depsOpts{}, "no Ollama or OpenAI-compatible server answered"},
		{"already installed", Options{Context: "prod", ModelServer: "cpu", Yes: true}, depsOpts{helmInstalled: true}, "already installed"},
		{"no kubectl", Options{Context: "prod", ModelServer: "cpu", Yes: true}, depsOpts{have: map[string]bool{"kubectl": false}}, "Missing tool: kubectl"},
		{"no helm", Options{Context: "prod", ModelServer: "cpu", Yes: true}, depsOpts{have: map[string]bool{"helm": false}}, "Missing tool: helm"},
		{"no kind", Options{NewKind: true, ModelServer: "cpu", Yes: true}, depsOpts{have: map[string]bool{"kind": false}}, "Missing tool: kind"},
		{"kind name taken", Options{NewKind: true, ModelServer: "cpu", Yes: true}, depsOpts{respond: func(c call) (string, error) {
			if c.Name == "kind" {
				return "other\nkubemoot\n", nil
			}
			return "", nil
		}}, "named kubemoot already exists"},
	} {
		rig := newRig(t, "ollama-local", tc.d)
		err := rig.install("", tc.o)
		ce, ok := clierr.As(err)
		if !ok || !strings.Contains(ce.Message+ce.Hint, tc.want) {
			t.Errorf("%s: err = %#v", tc.name, err)
		}
		if rig.runner.has("helm upgrade") || rig.runner.has("kubectl apply") || rig.runner.has("kind create") {
			t.Errorf("%s: changed something", tc.name)
		}
	}
}

// A rerun goes on into an install kmctl recorded, in the same cluster only.
func TestInstallRerun(t *testing.T) {
	record := func(rig *installRig, uid string) {
		rec := &Record{Path: RecordPath(rig.StateDir, "prod")}
		_ = rec.Add("context", "prod")
		_ = rec.Add("cluster_created", "false")
		_ = rec.Add("fingerprint_uid", uid)
		_ = rec.Add("fingerprint_server", testServer)
	}
	crds := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}, objects: readyObjects("ollama-local")})
	rig := newRig(t, "ollama-local", depsOpts{cluster: crds})
	record(rig, testUID)
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}); err == nil {
		t.Error("an existing install was reinstalled without --rerun")
	}
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Rerun: true}); err != nil {
		t.Errorf("rerun into a recorded install: %v", err)
	}
	other := newRig(t, "ollama-local", depsOpts{cluster: crds})
	record(other, "someone-elses-uid")
	err := other.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Rerun: true})
	if err == nil {
		t.Error("a rerun went into a cluster that is not the recorded one")
	}
	unrecorded := newRig(t, "ollama-local", depsOpts{cluster: crds})
	if err := unrecorded.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Rerun: true}); err == nil {
		t.Error("--rerun went into an install no record names")
	}
}

// A record left by an install whose cluster is gone (an uninstall cut short) does not tie a new kind cluster of the
// same name to the old cluster: the install replaces it, and the uninstall that follows works. A record for a context
// that is not made by this install is still held to its fingerprint (TestInstallRerun, TestUninstallRefusals).
func TestInstallIntoANewKindReplacesAStaleRecord(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"kind-kubemoot"}, helmInstalled: true, respond: crdsUntilDeleted("customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\n")})
	stale := writeRecord(t, rig, "kind-kubemoot", "context=kind-kubemoot", "cluster_created=true", "kind_name=kubemoot", "model=left-by-the-old-cluster",
		"fingerprint_uid=uid-of-a-cluster-that-is-gone", "fingerprint_server=https://127.0.0.1:1")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Path == stale && rec.Get("fingerprint_uid") == testUID && rec.Get("cluster_created") == "true",
		"the record still ties the install to the old cluster: uid %q created %q", rec.Get("fingerprint_uid"), rec.Get("cluster_created"))
	expect(t, rec.Get("fingerprint_server") == testServer, "the old record's fingerprint server survived: %q", rec.Get("fingerprint_server"))
	expect(t, rec.Get("model") != "left-by-the-old-cluster", "a model of the old cluster survived: %q", rec.Get("model"))
	err = rig.uninstall("", UninstallOptions{Yes: true, KeepCluster: true})
	expect(t, err == nil, "uninstall after it: %v\n%s", err, rig.out)
}

// The old record goes only once kind made the cluster: when the create fails, the record is exactly as it was.
func TestAFailedKindCreateLeavesTheOldRecordInPlace(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "create" {
			return "", errors.New("docker: no space left on device")
		}
		return "", nil
	}})
	path := writeRecord(t, rig, "kind-kubemoot", "context=kind-kubemoot", "cluster_created=true", "kind_name=kubemoot",
		"fingerprint_uid=uid-of-a-cluster-that-is-gone", "fingerprint_server=https://127.0.0.1:1")
	before, _ := os.ReadFile(path)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	expect(t, err != nil, "the install went on after kind failed")
	after, readErr := os.ReadFile(path)
	expect(t, readErr == nil && string(after) == string(before), "the record changed though kind made no cluster:\n%s\nwas:\n%s", after, before)
}

// kind that cannot list its clusters is reported, never read as "no cluster of that name".
func TestKindThatCannotListIsReported(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "get" {
			return "", errors.New("Cannot connect to the Docker daemon")
		}
		return "", nil
	}})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "could not list"), "err = %v", err)
	expect(t, !rig.runner.has("kind create"), "kind create ran: %v", rig.runner.ran())
}

// A model server that never becomes ready ends in a safety-net error that says what to look at; the
// normal path waits on the state, not a timer.
func TestInstallModelServerNeverReady(t *testing.T) {
	objs := readyObjects("ollama-host")
	cluster := newTestCluster(t, clusterOpts{objects: objs[:1]}) // the vector store only
	rig := newRig(t, "ollama-host", depsOpts{cluster: cluster, http: ollamaHost.http})
	err := rig.install("", Options{NewKind: true, ModelServer: "host", Yes: true})
	if err == nil || !strings.Contains(err.Error(), "The model server did not appear") || !strings.Contains(err.Error(), "OLLAMA_HOST=0.0.0.0") {
		t.Fatalf("err = %v", err)
	}
}

func TestManifestFixturesAreComplete(t *testing.T) {
	expect(t, CheckManifestsDir("testdata/manifests") == nil, "the fixtures lack a manifest")
	data, _ := os.ReadFile("testdata/manifests/operator-values.yaml")
	expect(t, cpuServerOf(string(data)).Model == cpuTestModel, "operator-values.yaml names the CPU model: %q", cpuServerOf(string(data)).Model)
}

// The CPU model needs 9 GiB (3 base and 6 for the model); with a host server only 3.
func TestInstallMemoryNeedFollowsTheModelChoice(t *testing.T) {
	five := "MemAvailable: 5242880 kB\n"
	t.Run("no host server and too little for the CPU model", func(t *testing.T) {
		rig := newRig(t, "ollama-local", depsOpts{meminfo: five})
		err := rig.install("", Options{NewKind: true, Yes: true})
		ce, ok := clierr.As(err)
		if !ok || !strings.Contains(ce.Message, "5.0 GiB free") || !strings.Contains(ce.Message, "9.0 GiB") || !strings.Contains(ce.Hint, "ollama.com/download") {
			t.Fatalf("err = %#v", err)
		}
		if rig.runner.has("kind create") {
			t.Error("changed something")
		}
		again := newRig(t, "ollama-local", depsOpts{meminfo: five, http: ollamaHost.http})
		if err := again.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true}); err == nil {
			t.Error("--model-server cpu went ahead with 5 GiB")
		}
	})
	t.Run("a host server fits in 5 GiB and the CPU model is not offered", func(t *testing.T) {
		rig := newRig(t, "ollama-host", depsOpts{meminfo: five, http: ollamaHost.http})
		if err := rig.install("\n\ny\n", Options{NewKind: true}); err != nil {
			t.Fatalf("%v\n%s", err, rig.out)
		}
		if strings.Contains(rig.out.String(), "CPU in the cluster (answers") {
			t.Errorf("the CPU choice was offered:\n%s", rig.out)
		}
	})
}

// What the install creates carries a label, so an uninstall with no record can tell it from a namesake.
func TestInstallLabelsWhatItCreates(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	for _, want := range []string{"label secrets -n nats -l owner=helm,name=nats",
		"label moot hello", "label crew hello -n hello"} {
		expect(t, rig.runner.has(want), "no command %q in %v", want, rig.runner.ran())
	}
}

// failOperatorTimes makes the first n helm commands that install the operator fail, as a stop at a later step does.
func failOperatorTimes(n int) func(call) (string, error) {
	return func(c call) (string, error) {
		if c.Name == "helm" && n > 0 && strings.Contains(c.String(), "upgrade --install "+operatorRelease) {
			n--
			return "", errors.New("the operator did not install")
		}
		return "", nil
	}
}

// A stopped install records the answers it was given, and --rerun replays them: with no flag and nobody to ask, it
// goes on with the same model server and model instead of asking the questions again.
func TestRerunReplaysTheRecordedAnswers(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: failOperatorTimes(2)})
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}); err == nil {
		t.Fatal("the install did not stop")
	}
	rec := rig.record(t, "prod")
	expect(t, rec.Get("answer_model_server") == "cpu" && rec.Get("answer_model") != "" && rec.Get("finished") == "", "record: %v", rec.lines)
	// without --rerun the question is asked again, and there is nobody to answer it
	if err := rig.install("", Options{Context: "prod", Yes: true}); err == nil {
		t.Fatal("the unflagged install did not ask the model server question")
	}
	if err := rig.install("", Options{Context: "prod", Yes: true, Rerun: true}); err != nil {
		t.Fatalf("rerun with the recorded answers: %v\n%s", err, rig.out)
	}
	rec = rig.record(t, "prod")
	expect(t, rec.Get("finished") != "", "the finished install is not marked: %v", rec.lines)
	expect(t, strings.Contains(rig.modelFile(t), "ollama-local"), "the replayed answer was not used:\n%s", rig.modelFile(t))
}

// A flag still wins over a recorded answer.
func TestRerunFlagBeatsTheRecordedAnswer(t *testing.T) {
	o := Options{ModelServer: "host", Model: "x:1", ModelSet: true, ModelEndpoint: "http://h:1"}
	rec := &Record{}
	_ = rec.Add("answer_model_server", "cpu")
	_ = rec.Add("answer_model_endpoint", "http://other:2")
	_ = rec.Add("answer_model", "y:2")
	in := &Installer{O: o}
	in.replay(rec)
	expect(t, in.O.ModelServer == "host" && in.O.ModelEndpoint == "http://h:1" && in.O.Model == "x:1", "a flag was overwritten: %+v", in.O)
	empty := &Installer{}
	empty.replay(rec)
	expect(t, empty.O.ModelServer == "cpu" && empty.O.ModelEndpoint == "http://other:2" && empty.O.Model == "y:2" && empty.O.ModelSet, "not replayed: %+v", empty.O)
}

// A rerun into a finished install says so, exits 0 and asks and changes nothing.
func TestRerunIntoAFinishedInstallHasNothingToResume(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	if err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}); err != nil {
		t.Fatal(err)
	}
	before := len(*rig.runner.calls)
	rig.out.Reset()
	if err := rig.install("", Options{Context: "prod", Rerun: true}); err != nil {
		t.Fatalf("rerun into a finished install: %v", err)
	}
	expectContains(t, rig.out.String(), "The install on prod finished at ", "nothing to resume", "install without --rerun to change it")
	expect(t, len(*rig.runner.calls) == before, "the rerun ran commands: %v", (*rig.runner.calls)[before:])
}

// A rerun with no record says there is nothing to go on into, whether Kubemoot is installed there or not.
func TestRerunWithoutARecordIsClear(t *testing.T) {
	crds := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}, objects: readyObjects("ollama-local")})
	rig := newRig(t, "ollama-local", depsOpts{cluster: crds})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Rerun: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "already installed") && strings.Contains(ce.Hint, "no install that kmctl recorded") && !strings.Contains(ce.Hint, "go on into one it recorded"), "err = %#v", err)
	fresh := newRig(t, "ollama-local", depsOpts{})
	expect(t, fresh.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Rerun: true}) == nil, "a rerun into a cluster with no Kubemoot and no record installs it")
}

func TestRecordAcceptsTheAnswerKeys(t *testing.T) {
	for _, line := range []string{"answer_model_server=host", "answer_model_endpoint=http://h:11434", "answer_model=qwen3:8b", "finished=2026-12-13T10:00:00Z"} {
		expect(t, validLine(line) == nil, "%s refused", line)
	}
	for _, line := range []string{"answer_model_server=gpu", "answer_model=a b", "finished=yesterday", "answer_model_endpoint=file:///x"} {
		expect(t, validLine(line) != nil, "%s accepted", line)
	}
}
