package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/clierr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func cpuRun(t *testing.T, respond func(call) (string, error), objs ...runtime.Object) *run {
	t.Helper()
	rig := newRig(t, "ollama-local", depsOpts{respond: respond})
	var nowMu sync.Mutex // the background waits read the clock from their own goroutines
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		now = now.Add(30 * time.Second)
		return now
	}
	return &run{
		in:        &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 30 * time.Minute}, embed: "nomic-embed-text", cpu: testCPUFacts(t, "testdata/manifests")},
		model:     ModelChoice{Pick: ModelPick{Names: []string{cpuTestModel}}},
		manifests: map[string]string{"ollama.yaml": "kind: Deployment\n"},
		kubectl:   rig.Run, runCtx: t.Context(),
		cluster: newTestCluster(t, clusterOpts{objects: objs}),
	}
}

// The CPU model server and its downloads start together, in the background, and each waits on the state of the one
// before: the rollout, then the embedding model, then the chat model.
func TestBackgroundDownloadsRunInOrderAndEndOnState(t *testing.T) {
	r := cpuRun(t, nil)
	expect(t, r.startModelServer() == nil, "start")
	expect(t, r.downloadModelServer(t.Context()) == nil, "the step ends when the job does")
	ran := strings.Join(r.in.D.Run.(*fakeRunner).ran(), "\n")
	expectInOrder(t, ran, "apply", "rollout status deployment/ollama -n ollama", "exec -n ollama deployment/ollama -- ollama pull nomic-embed-text", "ollama pull qwen2.5:1.5b")
	expect(t, r.job.current() == phaseModel, "the last phase is the chat model")
}

func TestHostServerStartsNoDownloads(t *testing.T) {
	r := cpuRun(t, nil)
	r.model.Host = &HostServer{Engine: EngineOllama}
	expect(t, r.startModelServer() == nil && r.job == nil, "no job for a host server")
	expect(t, r.downloadModelServer(t.Context()) == nil, "nothing to wait for")
	expect(t, !r.in.D.Run.(*fakeRunner).has("apply"), "nothing applied")
}

func TestBackgroundDownloadFailureEndsTheStepWithIt(t *testing.T) {
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "rollout" {
			return "", errors.New("deployment exceeded its progress deadline")
		}
		return "", nil
	})
	expect(t, r.startModelServer() == nil, "start")
	err := r.downloadModelServer(t.Context())
	expect(t, err != nil && strings.Contains(err.Error(), "progress deadline"), "err = %v", err)
	expect(t, !r.in.D.Run.(*fakeRunner).has("ollama pull"), "no pull before the server is up")
	// an apply that fails stops the install before any job exists
	bad := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "apply" {
			return "", errors.New("denied")
		}
		return "", nil
	})
	expect(t, bad.startModelServer() != nil && bad.job == nil, "a failed apply starts nothing")
}

// An image that stays in back-off past the limit ends the wait with the pull error, though the job is still going.
func TestBackgroundDownloadStopsOnAStuckPull(t *testing.T) {
	old, oldEvery := pullStuckAfter, detailEvery
	pullStuckAfter, detailEvery = time.Minute, 5*time.Millisecond
	t.Cleanup(func() { pullStuckAfter, detailEvery = old, oldEvery })
	block := make(chan struct{})
	pod := pendingPod(ollamaNS, "ollama-1", "harbor.test/ollama/ollama:0.34.4", "ImagePullBackOff", time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC))
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "rollout" {
			<-block
		}
		return "", nil
	}, pod)
	expect(t, r.startModelServer() == nil, "start")
	// the background job must end before the next test changes the globals it reads
	t.Cleanup(func() { close(block); <-r.job.done })
	err := r.downloadModelServer(t.Context())
	var stuck *pullStuck
	expect(t, errors.As(err, &stuck) && stuck.host == "harbor.test", "err = %v", err)
}

func TestJobDetailNamesWhatIsDownloading(t *testing.T) {
	r := cpuRun(t, nil)
	r.job = &downloadJob{done: make(chan struct{})}
	expectContains(t, r.jobDetail(t.Context()), "pulling the ollama/ollama image (about 3.8 GB, this takes a few minutes)")
	r.job.setPhase(phaseEmbedding)
	expectContains(t, r.jobDetail(t.Context()), "downloading the embedding model nomic-embed-text")
	r.job.setPhase(phaseModel)
	expectContains(t, r.jobDetail(t.Context()), "downloading qwen2.5:1.5b")
	expect(t, r.downloadLabel() == "Downloading the model server (about 3.8 GB)", "label %q", r.downloadLabel())
}

func TestDownloadsRowSumsWhatComesOverTheNetwork(t *testing.T) {
	in := &Installer{embed: "nomic-embed-text", cpu: testCPUFacts(t, "testdata/manifests")}
	cpu := ModelChoice{Pick: ModelPick{Names: []string{cpuTestModel}, Known: &KnownModel{SizeGB: 1}}}
	row := in.downloadsRow(cpu)
	expectContains(t, row, "about 5.1 GB", "the model server 3.8 GB", "the model 1 GB", "embeddings 274 MB", "a few minutes on a fast connection")
	expectAbsent(t, row, "MB/s")
	// the chat model counts even when the list gave no size for it
	noList := ModelChoice{Pick: ModelPick{Names: []string{cpuTestModel}}}
	expectContains(t, in.downloadsRow(noList), "the model size not known")
	expectAbsent(t, in.downloadsRow(noList), "0 MB", "about")
	host := ModelChoice{Host: &HostServer{Engine: EngineOllama, Models: []string{"nomic-embed-text:latest"}}, Pick: ModelPick{Pull: true, Known: &KnownModel{SizeGB: 5.2}}}
	row = in.downloadsRow(host)
	expectContains(t, row, "the model 5.2 GB")
	expectAbsent(t, row, "model server", "embeddings")
	have := ModelChoice{Host: &HostServer{Engine: EngineOllama}, Pick: ModelPick{Pull: false, Known: &KnownModel{SizeGB: 5.2}}}
	expect(t, (&Installer{}).downloadsRow(have) == "", "nothing to download, no row")
	expect(t, sizeWords(0.268) == "274 MB" && sizeWords(3.8) == "3.8 GB", "size words")
}

func TestPlanRowsMergeBracketsAndNameTheUnusedAccelerator(t *testing.T) {
	expect(t, withHow("a model (answers will be slow)", "set by --model-server") == "a model (answers will be slow; set by --model-server)", "merged")
	expect(t, withHow("Kubemoot 0.99.0", "set by --version") == "Kubemoot 0.99.0 (set by --version)", "plain value")
}

// A context that did not answer is named by the checks and left out of the menu; one with another note stays.
func TestTargetOptionsLeaveOutContextsThatDidNotAnswer(t *testing.T) {
	notes := map[string]string{"gone": "not reachable", "slow": "did not answer in 300ms", "full": "too little memory"}
	var keys []string
	for _, o := range targetOptions("kubemoot", []string{"ok", "gone", "slow", "full"}, "ok", notes) {
		keys = append(keys, o.Key)
	}
	got := strings.Join(keys, "|")
	expectContains(t, got, "context ok", "context full")
	expectAbsent(t, got, "context gone", "context slow")
	expect(t, noAnswer("not reachable") && noAnswer("did not answer in 3 s") && !noAnswer("") && !noAnswer("too little memory"), "noAnswer")
}

func events(rows ...[3]string) []unstructured.Unstructured {
	var out []unstructured.Unstructured
	for _, r := range rows {
		out = append(out, unstructured.Unstructured{Object: map[string]any{
			"involvedObject": map[string]any{"name": "p"}, "type": "Warning", "lastTimestamp": r[0], "reason": r[1], "message": r[2],
		}})
	}
	return out
}

// "Error: ImagePullBackOff" repeats the reason and comes last; the message before it says why.
func TestLatestWarningPrefersTheRealPullError(t *testing.T) {
	cause := `Failed to pull image "harbor.test/x:1": unauthorized: authentication required`
	got := latestWarning(events(
		[3]string{"2026-12-10T12:00:00Z", "Failed", cause},
		[3]string{"2026-12-10T12:00:05Z", "Failed", "Error: ImagePullBackOff"}), "p")
	expect(t, got == cause, "got %q", got)
	got = latestWarning(events([3]string{"2026-12-10T12:00:05Z", "Failed", "Error: ImagePullBackOff"}), "p")
	expect(t, got == "Error: ImagePullBackOff", "alone, it is still said: %q", got)
	got = latestWarning(events(
		[3]string{"2026-12-10T12:00:05Z", "Failed", "Error: ImagePullBackOff"},
		[3]string{"2026-12-10T12:00:00Z", "Failed", cause}), "p")
	expect(t, got == cause, "in either order: %q", got)
	expect(t, latestWarning(events([3]string{"2026-12-10T12:00:00Z", "Failed", cause}), "other") == "", "another pod's events")
}

// A kind cluster kmoot makes pulls images in parallel, with or without a registry: the large image of the model
// server must not hold the bus and the document store behind it.
func TestKindConfigPullsImagesInParallel(t *testing.T) {
	for name, cfg := range map[string]string{"base": kindBaseConfig, "registry": kindRegistryConfig()} {
		expectContains(t, cfg, "kind: Cluster", "kubeadmConfigPatches", "kind: KubeletConfiguration", "serializeImagePulls: false")
		expect(t, strings.Contains(cfg, "containerdConfigPatches") == (name == "registry"), "%s: containerd patch only with a registry", name)
	}
	rig := newRig(t, "ollama-local", depsOpts{})
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, tmp: t.TempDir(), target: Target{KindName: "kubemoot", New: true}}
	args, err := r.kindCreateArgs(t.Context())
	expect(t, err == nil && strings.Contains(strings.Join(args, " "), "--config"), "the config is always passed: %v %v", args, err)
}

// On a new kind cluster the model server starts with the cluster; on one kmoot did not make, only after
// Kubemoot, so the images of the bus, the document store and Kubemoot come first.
func TestModelServerStartsAfterKubemootOnAnExistingCluster(t *testing.T) {
	existing := cpuRun(t, nil)
	existing.target = Target{Context: "prod"}
	expect(t, existing.job == nil, "nothing started yet")
	expect(t, existing.startModelServer() == nil && existing.job != nil, "started when asked")
	<-existing.job.done
}

func TestLiveDetailMentionsTheBackgroundDownloadWhileItRuns(t *testing.T) {
	r := cpuRun(t, nil)
	r.in.UI.Plain = false // a terminal's one live line keeps the word
	expect(t, r.liveDetail(t.Context(), "kubemoot") == "", "no job, no word")
	r.job = &downloadJob{done: make(chan struct{})}
	expect(t, r.liveDetail(t.Context(), "kubemoot") == "the model server downloads in the background (3.8 GB)", "got %q", r.liveDetail(t.Context(), "kubemoot"))
	r.cluster = newTestCluster(t, clusterOpts{objects: []runtime.Object{newPod("kubemoot", "op-7-x", "Pending", "False", "ContainerCreating", "op:1", "op-7")}})
	expectContains(t, r.liveDetail(t.Context(), "kubemoot"), "downloading Kubemoot images", "; the model server downloads in the background (3.8 GB)")
	close(r.job.done)
	expectAbsent(t, r.liveDetail(t.Context(), "kubemoot"), "background")
}

// deadlineRunner records the deadline of the context each command runs under.
type deadlineRunner struct{ deadlines []time.Time }

func (d *deadlineRunner) Run(ctx context.Context, _, _ string, _ ...string) (string, error) {
	at, _ := ctx.Deadline()
	d.deadlines = append(d.deadlines, at)
	return "", nil
}

func (d *deadlineRunner) WithKubeconfig(string) Runner { return d }

// The background pulls end at the download timeout: a stalled one cannot hold "Downloading the model server" forever.
func TestInClusterPullHasADeadline(t *testing.T) {
	d := &deadlineRunner{}
	r := cpuRun(t, nil)
	r.kubectl = d
	r.in.O.DownloadTimeout = 90 * time.Minute
	before := time.Now()
	expect(t, r.pullInCluster(t.Context(), "qwen2.5:1.5b") == nil && len(d.deadlines) == 1, "pull ran")
	expect(t, !d.deadlines[0].IsZero() && d.deadlines[0].Sub(before) > 80*time.Minute && d.deadlines[0].Sub(before) < 100*time.Minute, "deadline %v", d.deadlines[0])
}

// A failed background download stops whatever wait is running, not only the step that waits for it.
func TestAFailedBackgroundDownloadStopsTheRunningWait(t *testing.T) {
	r := cpuRun(t, nil)
	r.job = &downloadJob{done: make(chan struct{}), err: errors.New("ollama pull qwen2.5:1.5b: exit status 1")}
	close(r.job.done)
	err := r.waitFor(t.Context(), wait{what: "The document store", ready: func(context.Context) (bool, error) { return false, nil }})
	expect(t, err != nil && strings.Contains(err.Error(), "ollama pull"), "err = %v", err)
	expect(t, (&run{}).backgroundFailed() == nil, "no job, no failure")
	ok := cpuRun(t, nil)
	ok.job = &downloadJob{done: make(chan struct{})}
	expect(t, ok.backgroundFailed() == nil, "running is not failed")
	close(ok.job.done)
	expect(t, ok.backgroundFailed() == nil, "finished well is not failed")
}

// Teardown waits for the job, so no pull runs after the install returns.
func TestTeardownWaitsForTheBackgroundJob(t *testing.T) {
	r := cpuRun(t, nil)
	r.job = &downloadJob{done: make(chan struct{})}
	cancelled := false
	go func() { time.Sleep(30 * time.Millisecond); close(r.job.done) }()
	start := time.Now()
	r.stopBackground(func() { cancelled = true })
	expect(t, cancelled && time.Since(start) >= 25*time.Millisecond, "waited for the job")
	old := teardownWait
	teardownWait = 20 * time.Millisecond
	t.Cleanup(func() { teardownWait = old })
	stuck := cpuRun(t, nil)
	stuck.job = &downloadJob{done: make(chan struct{})}
	stuck.stopBackground(func() {})
}

// The plan names the node image of the installed kind; the create command passes that same image, so the cluster
// runs the Kubernetes the plan said (an alpha kind has another built-in default).
func TestKindCreatePassesTheImageThePlanNamed(t *testing.T) {
	ownTools(t)
	for out, image := range map[string]string{
		"kind v0.32.0-alpha+008f8dfe458ec1 go1.25.5 linux/amd64": "kindest/node:v1.36.1",
		"kind v0.33.0 go1.26 linux/amd64":                        "kindest/node:v1.37.0",
	} {
		rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
			if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "version" {
				return out + "\n", nil
			}
			return "", nil
		}})
		r := &run{in: &Installer{D: rig.Deps, O: Options{}}, tmp: t.TempDir(), target: Target{KindName: "kubemoot", New: true}}
		args, err := r.kindCreateArgs(t.Context())
		line := strings.Join(args, " ")
		expect(t, err == nil && strings.Contains(line, "--image "+image), "%s: %v %v", out, args, err)
		expectContains(t, rig.KindKubernetes(t.Context()), image)
	}
	unknown := newRig(t, "ollama-local", depsOpts{respond: func(call) (string, error) { return "kind v0.99.0 go1.40 linux/amd64\n", nil }})
	r := &run{in: &Installer{D: unknown.Deps, O: Options{}}, tmp: t.TempDir(), target: Target{KindName: "kubemoot", New: true}}
	args, _ := r.kindCreateArgs(t.Context())
	expectAbsent(t, strings.Join(args, " "), "--image")
}

// A flag value that is wrong is refused before anything is probed or printed: the error is the whole output.
func TestABadModelServerFlagIsRefusedBeforeAnyProbe(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpuu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, `--model-server "cpuu" is not host or cpu`), "err = %v", err)
	expect(t, strings.TrimSpace(rig.out.String()) == "", "nothing printed before the error:\n%s", rig.out)
	expect(t, len(rig.runner.ran()) == 0, "nothing probed: %v", rig.runner.ran())
}

func TestInstallerFilesCheckSaysWhereTheyCameFrom(t *testing.T) {
	expect(t, (&Installer{}).installerFilesCheck() == "Installer files: downloaded and verified", "release")
	got := (&Installer{O: Options{Manifests: "/m/dir"}}).installerFilesCheck()
	expect(t, got == "Installer files: from /m/dir (not verified against a release)", "manifests: %q", got)
}

// A note about the accelerator is a row of the plan: no line of the choices starts at column 0.
func TestNoStrayLinesBetweenTheChoicesAndThePlan(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{accel: map[string]string{"nvidia-smi": smi5070}})
	err := rig.install("", Options{NewKind: true, ModelServer: "", Yes: true, DryRun: true})
	expect(t, err == nil || strings.Contains(err.Error(), "model server"), "err = %v", err)
	out := rig.out.String()
	for _, line := range strings.Split(out, "\n") {
		expect(t, !strings.HasPrefix(line, "No model server") && !strings.HasPrefix(line, "Not using"), "a loose line: %q", line)
	}
}

// A failure after the cluster exists says how to go on and what a rerun keeps.
func TestFailureScreenSaysWhatARerunKeeps(t *testing.T) {
	r := &run{in: &Installer{D: newRig(t, "ollama-local", depsOpts{}).Deps, UI: &UI{Plain: true, Out: &strings.Builder{}}}, target: Target{Context: "kind-kubemoot", New: true}}
	expect(t, !strings.Contains(r.in.UI.failureText(errors.New("x")), "left in place"), "no cluster yet: no hint")
	r.offerResume()
	got := r.in.UI.failureText(errors.New("x"))
	expectContains(t, got, "The cluster is left in place.\n  To go on: ", "install --context kind-kubemoot --rerun", "\n  Images already downloaded stay on the cluster.")
}

func pullingPods(t *testing.T, image string) *KubeCluster {
	return newTestCluster(t, clusterOpts{objects: []runtime.Object{newPod("kubemoot", "op-7-x", "Pending", "False", "ContainerCreating", image, "op-7")}})
}

// Plain output says the background download once, with the first line, and never as a line of its own.
func TestPlainOutputSaysTheBackgroundDownloadOnce(t *testing.T) {
	r := cpuRun(t, nil)
	r.in.UI.Plain = true
	r.job = &downloadJob{done: make(chan struct{})}
	r.cluster = pullingPods(t, "op:1")
	expectContains(t, r.liveDetail(t.Context(), "kubemoot"), "; the model server downloads in the background (3.8 GB)")
	expectAbsent(t, r.liveDetail(t.Context(), "kubemoot"), "background")
	r.cluster = nil
	expect(t, r.liveDetail(t.Context(), "kubemoot") == "", "never alone as a line")
	fresh := cpuRun(t, nil)
	fresh.in.UI.Plain = true
	fresh.job = &downloadJob{done: make(chan struct{})}
	expect(t, fresh.liveDetail(t.Context(), "kubemoot") == "", "not alone even the first time")
}

// The byte counter is the nodes' total: with the background download running no image is named; alone, the one
// image is, and the count is said to be the machine's.
func TestLiveLineDoesNotTieTheNodeTotalToOneImage(t *testing.T) {
	r, now := pullingRun(t, 65<<20)
	r.cluster = pullingPods(t, "harbor.test/nats:2.15.3-alpine")
	for i := 0; i < 3; i++ {
		r.sample(t.Context())
		*now = now.Add(5 * time.Second)
	}
	alone := r.podDetail(t.Context(), "kubemoot")
	expectContains(t, alone, "downloading nats:2.15.3-alpine (this machine has received", "so far, 13 MB/s)")
	r.job = &downloadJob{done: make(chan struct{})}
	both := r.podDetail(t.Context(), "kubemoot")
	expectContains(t, both, "downloading images (this machine has received")
	expectAbsent(t, both, "nats")
}

func TestImageNamesInTextAreRepositoryAndTag(t *testing.T) {
	for in, want := range map[string]string{
		"ghcr.io/cloudnative-pg/postgresql:18-minimal-trixie@sha256:84dec7a9aa": "cloudnative-pg/postgresql:18-minimal-trixie",
		"harbor.test:8080/ollama/ollama:0.34.4":                                 "ollama/ollama:0.34.4",
		"nats:2.15.3-alpine":                                                    "nats:2.15.3-alpine",
		"ollama/ollama:0.34.4":                                                  "ollama/ollama:0.34.4",
	} {
		expect(t, shortImage(in) == want, "%s -> %s", in, shortImage(in))
	}
}

// A plain log prints a detail line only when it changes: not the same line again, nor one that comes back right
// after the line between.
func TestPlainDetailLinesAreNotRepeated(t *testing.T) {
	var out strings.Builder
	ui := &UI{Plain: true, Out: &out}
	_ = ui.Step(t.Context(), 1, 2, "Installing Kubemoot", func(context.Context) error {
		for _, d := range []string{"downloading images (1 GB so far)", "downloading images (1 GB so far)", "starting Kubemoot (1 of 5 ready)", "downloading images (1 GB so far)", "starting Kubemoot (1 of 5 ready)", "downloading images (2 GB so far)"} {
			ui.Detail(d)
		}
		return nil
	})
	expect(t, strings.Count(out.String(), "downloading images (1 GB so far)") == 1, "repeated:\n%s", out.String())
	expect(t, strings.Count(out.String(), "starting Kubemoot") == 1 && strings.Contains(out.String(), "2 GB so far"), "lines:\n%s", out.String())
}

// Ctrl-C ends the step with ErrStopped, the trail says who stopped it, and the left-in-place block follows.
func TestACancelledStepClosesTheTrailAndSaysWhatIsLeft(t *testing.T) {
	var out strings.Builder
	ui := &UI{Plain: true, Out: &out, Resume: "kubectl kmoot install --context kind-kubemoot --rerun", Remove: "kubectl kmoot uninstall --context kind-kubemoot",
		LogPath: func() string { return "/home/u/.config/kubemoot/logs/kmoot-1.log" }}
	ctx, cancel := context.WithCancel(t.Context())
	err := ui.Step(ctx, 4, 8, "Installing Kubemoot", func(context.Context) error {
		cancel()
		return errors.New("signal: killed")
	})
	expect(t, errors.Is(err, ErrStopped), "err = %v", err)
	expectContains(t, flatten(out.String()), "Stopped during Installing Kubemoot (you pressed Ctrl-C)", "The cluster is left in place.", "To go on: kubectl kmoot install --context kind-kubemoot --rerun",
		"Images already downloaded stay on the cluster.", "To remove it: kubectl kmoot uninstall --context kind-kubemoot", "kmoot-1.log", "Install stopped at step 4 of 8")
	expectAbsent(t, out.String(), "signal: killed")
}

// A rerun into a kind cluster the record says kmoot made: no warning, the nodes' hosts.toml is checked and written
// where missing, and the model server download starts with the cluster.
func TestARerunIntoAClusterKmctlMadeTrustsTheRecord(t *testing.T) {
	var wrote []string
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		line := c.String()
		switch {
		case strings.HasPrefix(line, "kind get nodes"):
			return "kubemoot-control-plane\nkubemoot-worker\n", nil
		case strings.Contains(line, "docker exec kubemoot-worker test -f"):
			return "", errors.New("exit 1")
		case strings.Contains(line, "docker exec -i"):
			wrote = append(wrote, line)
		}
		return "ok", nil
	}})
	rec, err := LoadRecord(writeRecord(t, rig, "kind-kubemoot", "cluster_created=true", "kind_name=kubemoot", "context=kind-kubemoot"))
	expect(t, err == nil, "record: %v", err)
	var out strings.Builder
	r := &run{in: &Installer{D: rig.Deps, UI: &UI{Plain: true, Out: &out}, O: Options{Source: "oci+http://harbor.test/p", InsecureRegistry: true}}, tmp: t.TempDir(),
		target: Target{Context: "kind-kubemoot"}, rec: rec}
	expect(t, r.madeByKmctl(), "the record says kmoot made it")
	_ = r.in.UI.Step(t.Context(), 2, 8, "Preparing the cluster", func(ctx context.Context) error {
		r.noteExistingRegistry(ctx)
		return nil
	})
	expect(t, len(wrote) == 1 && strings.Contains(wrote[0], "kubemoot-worker"), "hosts.toml written only where missing: %v", wrote)
	expectAbsent(t, out.String(), "Warning", "WARNING", "did not make")
	other := &run{in: r.in, target: Target{Context: "prod"}}
	expect(t, !other.madeByKmctl(), "a context the record does not name")
}

// The model server step shows the bytes the node has received, and the existing-cluster path shows them too.
func TestTheDownloadStepShowsBytesAndRate(t *testing.T) {
	r, now := pullingRun(t, 65<<20)
	r.job = &downloadJob{done: make(chan struct{})}
	r.cluster = pullingPods(t, "harbor.test/ollama/ollama:0.34.4")
	for i := 0; i < 3; i++ {
		r.sample(t.Context())
		*now = now.Add(5 * time.Second)
	}
	expectContains(t, r.jobDetail(t.Context()), "(this machine has received", "so far, 13 MB/s)")
	r.cluster = nil
	r.job.setPhase(phaseModel)
	expectContains(t, r.jobDetail(t.Context()), "downloading ", "(this machine has received")
}

// A rerun into a cluster kmoot made starts the model server download with the cluster, as a new kind cluster does.
func TestARerunStartsTheModelServerDownloadWithTheCluster(t *testing.T) {
	r := cpuRun(t, nil)
	rec, err := LoadRecord(writeRecord(t, newRig(t, "ollama-local", depsOpts{}), "kind-kubemoot", "cluster_created=true", "kind_name=kubemoot", "context=kind-kubemoot"))
	expect(t, err == nil, "record: %v", err)
	r.rec, r.target = rec, Target{Context: "kind-kubemoot"}
	expect(t, r.startAfterKubemoot() == nil && r.job == nil, "not started late")
	expect(t, r.startWithCluster() == nil && r.job != nil, "started with the cluster")
	<-r.job.done
}

// testCPUFacts reads the CPU facts from a directory of installer files.
func testCPUFacts(t *testing.T, dir string) CPUFacts {
	t.Helper()
	files := testFiles(t, dir)
	_, downloads, err := loadKnownList(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	return loadCPUFacts(files, downloads)
}

func testFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, f := range installerFiles {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = string(data)
	}
	return files
}
