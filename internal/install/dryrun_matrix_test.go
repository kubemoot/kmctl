package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
)

// dryRow is one dry run: the interface (--yes, or --plain with scripted answers), the machine it runs on,
// the flags, and what the plan or the refusal must say.
type dryRow struct {
	name  string
	yes   bool   // the interface: --yes, else --plain with stdin as the answers
	stdin string // the scripted answers of a plain run, one per question
	opts  Options

	// the machine
	smi        string   // nvidia-smi output; empty finds no accelerator
	noServer   bool     // no model server answers on this machine
	tags       []string // the models Ollama has
	version    string   // what /api/version says ("" not found, "malformed")
	dockerDown bool
	dockerArch string            // what docker info says the engine runs on
	goos       string            // the platform ("" is the test default)
	noTools    []string          // tools that are not on the machine
	contexts   map[string]string // kube contexts: ok, has, dead (hangs), gone (no answer) or missing
	candidates []string          // published release candidates on GitHub

	wantErr    string   // a refusal: its message and hint must hold this; empty means the plan is printed
	want       []string // what the output must say (plan, menu and notes)
	wantAbsent []string
}

const (
	menuNoteHas  = "already has Kubemoot 0.96.0; kmctl does not install over it"
	menuNoteDead = "did not answer in 300ms"
)

// matrixContexts is the kubeconfig of the rows that show the where menu: usable first, then the notes.
var matrixContexts = map[string]string{"ok": "ok", "has": "has", "dead": "dead", "gone": "gone"}

func dryRows(t *testing.T, manifests string) []dryRow {
	src := "oci://harbor.test/kubemoot"
	regAuth := dryRunAuthFile(t)
	return []dryRow{
		// --plain, scripted answers
		{name: "plain/new kind+Ollama read+recommended+final", stdin: "1\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{Version: "0.99.0"},
			want: []string{"Where: a new kind cluster named kubemoot", "Model server: Ollama 0.9.1 on this machine (http://localhost:11434)", "Which model server should the crew use?",
				"1. Ollama 0.9.1 on this machine (http://localhost:11434)", "qwen3:8b  recommended, uses about 8.1 GB with a 16k context", "num_ctx 16384",
				"The cluster would reach the model server at:", "Installs: Kubemoot 0.99.0", menuNoteHas, menuNoteDead, "Install into the existing context gone - not reachable", "Your current kubectl context: ok"}},
		{name: "plain/existing minikube context+Ollama read", stdin: "2\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{Manifests: manifests},
			want: []string{"Where: the existing context ok", "The cluster would reach the model server at: http://host.minikube.internal:11434 (minikube: the node reaches this machine at host.minikube.internal)."}},
		{name: "plain/back from the model to the server, then on", stdin: "2\n1\nb\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{Manifests: manifests},
			want: []string{"Where: the existing context ok", "Type b to go back.", "Model: qwen3:8b", "The cluster would reach the model server at: http://host.minikube.internal:11434"}},
		{name: "plain/back from the server to where, then on", stdin: "2\nb\n\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{Manifests: manifests}, // the empty answer keeps the preselected context ok
			want: []string{"Where: the existing context ok", "Enter a number between 1 and 5 [2]", "Model: qwen3:8b"}},
		{name: "plain/missing helm and kind on macOS, new kind", stdin: "1\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts, goos: "darwin", noTools: []string{"helm", "kind"},
			opts: Options{Manifests: manifests},
			want: []string{"Missing tools: helm: brew install helm; kind: brew install kind", "Where: a new kind cluster named kubemoot"}},
		{name: "plain/missing helm on macOS, existing context", stdin: "2\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts, goos: "darwin", noTools: []string{"helm"},
			opts: Options{Manifests: manifests},
			want: []string{"Missing tools: helm: brew install helm", "Where: the existing context ok"}},
		{name: "plain/arm64 context is noted in the menu; mixed nodes warn", stdin: "2\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: map[string]string{"arm": "arm", "mixed": "mixed"},
			opts: Options{Manifests: manifests},
			want: []string{"Install into the existing context arm - arm64: not supported yet", "Where: the existing context mixed", "Architecture:   " + warnMixedNodes}},
		{name: "plain/new kind on an arm64 Mac warns of emulation", stdin: "1\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts, goos: "darwin", dockerArch: "aarch64",
			opts: Options{Manifests: manifests}, want: []string{"Architecture:", "Rosetta in Docker Desktop"}},
		{name: "plain/new kind on arm64 Linux is refused", stdin: "1\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: matrixContexts, dockerArch: "aarch64",
			opts: Options{Manifests: manifests}, wantErr: "images are built for amd64 only"},
		{name: "plain/existing kind context reaches Ollama by the kind gateway", stdin: "2\n1\n1\n", smi: smi5070, version: "0.9.1", contexts: map[string]string{"kind-lab": "ok"},
			opts: Options{Manifests: manifests, KindName: "other"}, want: []string{"The cluster would reach the model server at: http://172.18.0.1:11434 (a kind cluster"}},
		{name: "plain/existing context+no server+CPU+manifests", stdin: "2\n2\n", smi: smi5070, noServer: true, contexts: matrixContexts,
			opts: Options{Manifests: manifests},
			want: []string{"Where: the existing context ok", "Model server: a small model on the CPU in the cluster (answers will be slow)", "downloaded by the model server in the cluster",
				"Installs: Kubemoot from " + manifests, "No model server (Ollama or an OpenAI-compatible server) answered", "Not verified: you passed --manifests"}},
		{name: "plain/too-big listed model+version unreadable+candidate", stdin: "1\n1\n4\n", smi: smi5070, version: "malformed", contexts: matrixContexts, candidates: []string{"0.98.0-rc.66"},
			opts: Options{Version: "0.98.0-rc.66"},
			want: []string{"Model server: Ollama on this machine (http://localhost:11434)", "Warning: qwen3:32b needs about 24.8 GB at a 16k context, your accelerator has 8 GB, so Ollama will run part of it on the CPU (slower)",
				"qwen3:32b, uses about 24.8 GB with a 16k context", "Installs: Kubemoot 0.98.0-rc.66", "(a release candidate, for testing)", "qwen3:32b  needs about 24.8 GB at a 16k context"}},
		{name: "plain/typed Other+source with manifests", stdin: "1\n1\n5\nhuge:405b\n", smi: smi5070, contexts: matrixContexts,
			opts: Options{Version: "0.98.0-rc.5", Source: src, Manifests: manifests},
			want: []string{"Model: huge:405b", "context window of 16384 tokens", "not in the list of models checked for fit", "Installs: Kubemoot 0.98.0-rc.5", "Not verified: you passed --source"}},
		{name: "plain/accelerator memory 24", stdin: "1\n1\n1\n", smi: smi5070, tags: []string{"qwen3:32b"}, version: "0.9.1", contexts: matrixContexts,
			opts: Options{AcceleratorMemory: 24, AcceleratorMemorySet: true},
			want: []string{"Using 24 GB of accelerator memory", "qwen3:32b  recommended, uses about 24.8 GB with a 16k context, already on your server", "uses about 24.8 GB with a 16k context, no download"}},
		{name: "plain/accelerator memory 0", stdin: "1\n1\n1\n", smi: smi5070, contexts: matrixContexts,
			opts: Options{AcceleratorMemory: 0, AcceleratorMemorySet: true},
			want: []string{"Using CPU only, as --accelerator-memory 0 asks.", "qwen2.5:1.5b  recommended, small, uses about 1.7 GB with a 8k context", "the crew uses qwen2.5:1.5b-kubemoot, qwen2.5:1.5b configured with an 8k context window"}},
		{name: "plain/--model given", stdin: "1\n1\n", smi: smi5070, tags: []string{"qwen3:14b"}, contexts: matrixContexts,
			opts: Options{Model: "qwen3:14b", Version: "0.99.0"},
			want: []string{"Model: qwen3:14b (set by --model)", "Warning: qwen3:14b needs about 12.5 GB at a 16k context, your accelerator has 8 GB", "uses about 12.5 GB with a 16k context"}},
		{name: "plain/docker down for a new kind cluster", stdin: "1\n", smi: smi5070, dockerDown: true, contexts: matrixContexts,
			opts: Options{}, wantErr: "needs Docker, and Docker is not running"},
		{name: "plain/context that already has Kubemoot", stdin: "5\n", smi: smi5070, contexts: matrixContexts,
			opts: Options{}, wantErr: "Kubemoot is already installed in context has"},
		{name: "plain/unreachable docker-desktop", stdin: "2\n", contexts: map[string]string{"docker-desktop": "gone"},
			opts: Options{}, wantErr: "Start Docker Desktop and turn on its Kubernetes (Settings, Kubernetes)"},
		{name: "plain/unreachable kind-old", stdin: "2\n", contexts: map[string]string{"kind-old": "gone"},
			opts: Options{}, wantErr: "Start Docker (Docker Desktop, or the Docker engine in WSL)"},
		{name: "plain/context that timed out", stdin: "1\n", dockerDown: true, contexts: map[string]string{"dead": "dead"},
			opts: Options{}, wantErr: "needs Docker, and Docker is not running", want: []string{"Install into the existing context dead - " + menuNoteDead}},

		// --yes
		{name: "yes/new kind+Ollama read+recommended+final", yes: true, smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", Version: "0.99.0"},
			want: []string{"Model server: Ollama 0.9.1 on this machine (http://localhost:11434) (set by --model-server)", "Model: qwen3:8b (suggested; set with --model)",
				"num_ctx 16384", "Installs: Kubemoot 0.99.0"}},
		{name: "yes/existing context+CPU+manifests", yes: true, smi: smi5070, contexts: matrixContexts,
			opts: Options{Context: "ok", ModelServer: "cpu", Manifests: manifests},
			want: []string{"Where: the existing context ok (set by --context)", "Model server: a small model on the CPU in the cluster (answers will be slow) (set by --model-server)", "Installs: Kubemoot from " + manifests,
				"Not using the accelerator: --model-server cpu"}},
		{name: "yes/--model too big+candidate", yes: true, smi: smi5070, version: "malformed", contexts: matrixContexts, candidates: []string{"0.98.0-rc.66"},
			opts: Options{NewKind: true, ModelServer: "host", Model: "qwen3:32b", Version: "0.98.0-rc.66"},
			want: []string{"Warning: qwen3:32b needs about 24.8 GB at a 16k context", "Model server: Ollama on this machine (http://localhost:11434)", "uses about 24.8 GB with a 16k context", "Installs: Kubemoot 0.98.0-rc.66"}},
		{name: "yes/typed --model+source with manifests", yes: true, smi: smi5070, contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", Model: "huge:405b", Version: "0.98.0-rc.5", Source: src, Manifests: manifests},
			want: []string{"Model: huge:405b (set by --model)", "context window of 16384 tokens", "Installs: Kubemoot 0.98.0-rc.5"}, wantAbsent: []string{"Warning: huge:405b needs"}},
		{name: "yes/private registry+auth on a new kind cluster", yes: true, smi: smi5070, contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "cpu", Version: "0.98.0-rc.5", Source: "oci+http://harbor.test/kubemoot", InsecureRegistry: true, RegistryAuth: regAuth, Manifests: manifests},
			want: []string{"Registry: harbor.test; credentials from " + regAuth + " (never shown); the new kind cluster's nodes are set up to pull from it", "Cluster memory:", "credentials for harbor.test from " + regAuth + " (never shown)", "--registry-config", "pull secret kubemoot-registry-auth", "containerd's certs.d enabled",
				"/etc/containerd/certs.d/harbor.test/hosts.toml", "http://harbor.test, TLS not verified"}, wantAbsent: []string{"s3cr3t"}},
		{name: "yes/private registry+auth on an existing cluster", yes: true, smi: smi5070, contexts: matrixContexts,
			opts: Options{Context: "ok", ModelServer: "cpu", Version: "0.98.0-rc.5", Source: "oci+http://harbor.test/kubemoot", InsecureRegistry: true, RegistryAuth: regAuth, Manifests: manifests},
			want: []string{"Registry: harbor.test; credentials from", "pull secret kubemoot-registry-auth", "WARNING: kmctl did not make ok", "harbor.test"}, wantAbsent: []string{"containerd's certs.d", "s3cr3t"}},
		{name: "yes/private registry+auth on docker-desktop", yes: true, smi: smi5070, contexts: map[string]string{"docker-desktop": "ok"},
			opts: Options{Context: "docker-desktop", ModelServer: "cpu", Version: "0.98.0-rc.5", Source: "oci+http://harbor.test/kubemoot", InsecureRegistry: true, RegistryAuth: regAuth, Manifests: manifests},
			want: []string{"Docker Desktop: the registry must be in Settings, Docker Engine", `"insecure-registries": ["harbor.test"]`}, wantAbsent: []string{"s3cr3t"}},
		{name: "yes/registry-auth without source", yes: true, smi: smi5070, contexts: matrixContexts,
			opts: Options{Context: "ok", ModelServer: "cpu", RegistryAuth: regAuth}, wantErr: "valid only with --source"},
		{name: "yes/registry-auth with no entry for the host", yes: true, smi: smi5070, contexts: matrixContexts,
			opts:    Options{Context: "ok", ModelServer: "cpu", Version: "0.98.0-rc.5", Source: "oci+http://other.test/kubemoot", InsecureRegistry: true, RegistryAuth: regAuth, Manifests: manifests},
			wantErr: "no credentials for other.test"},
		{name: "yes/free accelerator memory below the estimate lowers the window", yes: true, smi: "NVIDIA GeForce RTX 5070 Laptop GPU, 8151, 7475\n", version: "0.9.1", contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", Version: "0.99.0"},
			want: []string{"Model: qwen3:8b", "with a 8k context", "num_ctx 8192"}, wantAbsent: []string{"spill layers", "with a 16k context"}},
		{name: "yes/very little free accelerator memory warns and goes on", yes: true, smi: "NVIDIA GeForce RTX 5070 Laptop GPU, 8151, 3000\n", version: "0.9.1", contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", Version: "0.99.0"},
			want: []string{"Model: qwen3:8b", "spill layers to the CPU", "num_ctx 8192", "Dry run: nothing was changed"}},
		{name: "yes/a free reading equal to the total keeps the full cards' window", yes: true, smi: "NVIDIA GeForce RTX 5070 Laptop GPU, 8151, 8151\n", version: "0.9.1", contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", Version: "0.99.0"},
			want: []string{"Model: qwen3:8b", "with a 16k context", "num_ctx 16384"}, wantAbsent: []string{"spill layers"}},
		{name: "yes/accelerator memory 24 never picks too big", yes: true, smi: smi5070, tags: []string{"qwen3:32b"}, contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", AcceleratorMemory: 24, AcceleratorMemorySet: true},
			want: []string{"Model: qwen3:32b (suggested; set with --model)", "uses about 24.8 GB with a 16k context"}, wantAbsent: []string{"Warning:"}},
		{name: "yes/accelerator memory 0", yes: true, smi: smi5070, version: "0.9.1", contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "host", AcceleratorMemorySet: true},
			want: []string{"Model: qwen2.5:1.5b (suggested; set with --model)", "uses about 1.7 GB with a 8k context"}, wantAbsent: []string{"Warning:"}},
		{name: "yes/no server found", yes: true, smi: smi5070, noServer: true, contexts: matrixContexts,
			opts: Options{NewKind: true},
			want: []string{"No model server (Ollama or an OpenAI-compatible server) answered on this machine", "--model-endpoint, for example http://localhost:11435", "a small model on the CPU in the cluster (answers will be slow)"}},
		{name: "yes/docker down for a new kind cluster", yes: true, dockerDown: true, contexts: matrixContexts,
			opts: Options{NewKind: true, ModelServer: "cpu"}, wantErr: "needs Docker, and Docker is not running"},
		{name: "yes/context that already has Kubemoot", yes: true, contexts: matrixContexts,
			opts: Options{Context: "has", ModelServer: "cpu"}, wantErr: "Kubemoot is already installed in context has"},
		{name: "yes/unreachable docker-desktop", yes: true, contexts: map[string]string{"docker-desktop": "gone"},
			opts: Options{Context: "docker-desktop", ModelServer: "cpu"}, wantErr: "Start Docker Desktop and turn on its Kubernetes"},
		{name: "yes/unreachable kind-old", yes: true, contexts: map[string]string{"kind-old": "gone"},
			opts: Options{Context: "kind-old", ModelServer: "cpu"}, wantErr: "Start Docker (Docker Desktop, or the Docker engine in WSL)"},
	}
}

// matrixRig builds the machine of a row.
func matrixRig(t *testing.T, r dryRow) (*installRig, *ollamaFake) {
	t.Helper()
	ollama := &ollamaFake{tags: r.tags, version: r.version}
	d := r.depsOpts(t, ollama)
	rig := newRig(t, "ollama-host", d)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	rig.kube.current = "ok"
	rig.kube.clusters = map[string]Cluster{}
	for n, kind := range r.contexts {
		if c := matrixCluster(t, kind, release); c != nil {
			rig.kube.clusters[n] = c
		}
	}
	return rig, ollama
}

// depsOpts is the machine of a row: its platform, tools, accelerator, model server and contexts.
func (r dryRow) depsOpts(t *testing.T, ollama *ollamaFake) depsOpts {
	t.Helper()
	d := depsOpts{dockerDown: r.dockerDown, accel: map[string]string{}, goos: r.goos, dockerArch: r.dockerArch, have: map[string]bool{}}
	if r.goos == "darwin" {
		d.vmstat = "page size of 16384 bytes\nPages free: 900000.\n"
	}
	for _, tool := range r.noTools {
		d.have[tool] = false
	}
	if !r.noServer {
		d.http = ollama
	}
	if r.smi != "" {
		d.accel["nvidia-smi"] = r.smi
	}
	if len(r.candidates) > 0 {
		gh := defaultGitHub(t)
		gh.candidates = r.candidates
		d.github = gh
	}
	for n := range r.contexts {
		d.contexts = append(d.contexts, n)
	}
	sortStrings(d.contexts)
	return d
}

// matrixCluster is the cluster behind a kubeconfig context of a row: ok, has (Kubemoot is installed), arm, mixed or dead (hangs).
func matrixCluster(t *testing.T, kind string, release chan struct{}) Cluster {
	t.Helper()
	switch kind {
	case "ok":
		return newTestCluster(t, clusterOpts{})
	case "has":
		return newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}, objects: []runtime.Object{operatorDeployment("ghcr.io/kubemoot/operator:0.96.0")}})
	case "arm":
		return newTestCluster(t, clusterOpts{archs: []string{"arm64"}})
	case "mixed":
		return newTestCluster(t, clusterOpts{archs: []string{"arm64", "amd64"}})
	case "dead":
		return hangingCluster{release: release}
	}
	return nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// TestDryRunMatrix walks the choices of the install in a dry run, under --plain with scripted answers and
// under --yes. Each row checks that nothing changing ran (no kind create, helm, kubectl apply, no Ollama pull
// or create, no file) and that the plan names the target, the server, the model, the context window and the
// version, and ends with the line that runs it for real; a refusal names its cause and its way out.
// The huh menus are drawn only on a terminal; their labels are covered by the snapshot and label tests
// (TestTargetMenuSnapshot, TestModelMenuSnapshot, TestMenuWording), and --plain prints the same options.
func TestDryRunMatrix(t *testing.T) {
	old := contextCheckTimeout
	contextCheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { contextCheckTimeout = old })
	manifests, _ := filepath.Abs("testdata/manifests")
	for _, r := range dryRows(t, manifests) {
		t.Run(r.name, func(t *testing.T) {
			rig, ollama := matrixRig(t, r)
			o := r.opts
			o.DryRun, o.NoAsk, o.Yes = true, true, r.yes
			o.RealCommand = "kmctl install (" + strings.ReplaceAll(r.name, "+", " and ") + ")"
			if o.KindName == "" {
				o.KindName = DefaultKindName
			}
			err := (&Installer{D: rig.Deps, UI: plainUI(rig.testDeps, r.stdin), O: o}).Run(t.Context())
			checkDryRun(t, r, rig, ollama, o, err)
		})
	}
}

// checkDryRun holds a row to its two claims: nothing changed, and the plan (or the refusal) says what the row expects.
func checkDryRun(t *testing.T, r dryRow, rig *installRig, ollama *ollamaFake, o Options, err error) {
	t.Helper()
	out := flatten(rig.out.String())
	// 1. nothing changed
	expect(t, !rig.runner.has("kind", "create") && !rig.runner.has("helm", "install") && !rig.runner.has("helm", "upgrade") && !rig.runner.has("kubectl", "apply"),
		"a dry run changed something: %v", rig.runner.ran())
	expect(t, len(ollama.pulls) == 0 && len(ollama.creates) == 0 && len(ollama.deletes) == 0, "a dry run pulled, created or deleted: %v %v %v", ollama.pulls, ollama.creates, ollama.deletes)
	_, statErr := os.Stat(rig.ModelFilePath())
	expect(t, statErr != nil, "a dry run wrote the model file")
	// 2. the plan, or the refusal
	if r.wantErr != "" {
		expect(t, err != nil && strings.Contains(message(err)+" "+out, r.wantErr), "want a refusal with %q, got %v\n%s", r.wantErr, err, rig.out)
		expectAbsent(t, out, "To install for real")
	} else {
		expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
		lead := "To install for real, run: "
		if len(r.noTools) > 0 {
			lead = "Install these, then run: "
			expectContains(t, rig.out.String(), "Missing tools:")
		}
		expectContains(t, rig.out.String(), "Dry run: nothing was changed", lead+o.RealCommand)
		expect(t, strings.HasSuffix(strings.TrimRight(out, "- "), o.RealCommand), "the plan does not end with the line that runs it:\n%s", rig.out)
	}
	expectContains(t, rig.out.String(), r.want...)
	expectAbsent(t, out, r.wantAbsent...)
}

// dryRunAuthFile is a Docker config for harbor.test in the test's temporary directory.
func dryRunAuthFile(t *testing.T) string {
	t.Helper()
	return writeFile(t, filepath.Join(t.TempDir(), "config.json"), `{"auths":{"harbor.test":{"auth":"czNjcjN0OnMzY3IzdA=="}}}`)
}
