package install

import (
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func cpuRun(t *testing.T, respond func(call) (string, error), objs ...runtime.Object) *run {
	t.Helper()
	rig := newRig(t, "ollama-local", depsOpts{respond: respond})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { now = now.Add(30 * time.Second); return now }
	return &run{
		in:        &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 30 * time.Minute}, embed: "nomic-embed-text"},
		model:     ModelChoice{Pick: ModelPick{Names: []string{CPUModel}}},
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
	t.Cleanup(func() { close(block) })
	pod := pendingPod(ollamaNS, "ollama-1", "harbor.test/ollama/ollama:0.34.4", "ImagePullBackOff", time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC))
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "rollout" {
			<-block
		}
		return "", nil
	}, pod)
	expect(t, r.startModelServer() == nil, "start")
	err := r.downloadModelServer(t.Context())
	var stuck *pullStuck
	expect(t, errors.As(err, &stuck) && stuck.host == "harbor.test", "err = %v", err)
}

func TestJobDetailNamesWhatIsDownloading(t *testing.T) {
	r := cpuRun(t, nil)
	r.job = &downloadJob{done: make(chan struct{})}
	expectContains(t, r.jobDetail(t.Context()), "downloading the model server image (about 3.8 GB, this takes a few minutes)")
	r.job.setPhase(phaseEmbedding)
	expectContains(t, r.jobDetail(t.Context()), "downloading the embedding model nomic-embed-text")
	r.job.setPhase(phaseModel)
	expectContains(t, r.jobDetail(t.Context()), "downloading qwen2.5:1.5b")
	expect(t, r.downloadLabel() == "Downloading the model server (about 3.8 GB)", "label %q", r.downloadLabel())
}

func TestDownloadsRowSumsWhatComesOverTheNetwork(t *testing.T) {
	in := &Installer{embed: "nomic-embed-text"}
	cpu := ModelChoice{Pick: ModelPick{Names: []string{CPUModel}, Known: &KnownModel{SizeGB: 1}}}
	row := in.downloadsRow(cpu)
	expectContains(t, row, "about 5.1 GB", "the model server 3.8 GB", "the model 1 GB", "embeddings 274 MB", "a few minutes on a fast connection")
	expectAbsent(t, row, "MB/s")
	// the chat model counts even when the list gave no size for it
	noList := ModelChoice{Pick: ModelPick{Names: []string{CPUModel}}}
	expectContains(t, in.downloadsRow(noList), "about 5.1 GB", "the model 1 GB")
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

// A kind cluster kmctl makes pulls images in parallel, with or without a registry: the large image of the model
// server must not hold the bus and the document store behind it.
func TestKindConfigPullsImagesInParallel(t *testing.T) {
	for name, cfg := range map[string]string{"base": kindBaseConfig, "registry": kindRegistryConfig()} {
		expectContains(t, cfg, "kind: Cluster", "kubeadmConfigPatches", "kind: KubeletConfiguration", "serializeImagePulls: false")
		expect(t, strings.Contains(cfg, "containerdConfigPatches") == (name == "registry"), "%s: containerd patch only with a registry", name)
	}
	rig := newRig(t, "ollama-local", depsOpts{})
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, tmp: t.TempDir(), target: Target{KindName: "kubemoot", New: true}}
	args, err := r.kindCreateArgs()
	expect(t, err == nil && strings.Contains(strings.Join(args, " "), "--config"), "the config is always passed: %v %v", args, err)
}

// On a new kind cluster the model server starts with the cluster; on one kmctl did not make, only after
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
	expect(t, r.liveDetail(t.Context(), "kubemoot") == "", "no job, no word")
	r.job = &downloadJob{done: make(chan struct{})}
	expect(t, r.liveDetail(t.Context(), "kubemoot") == "the model server downloads in the background (3.8 GB)", "got %q", r.liveDetail(t.Context(), "kubemoot"))
	r.cluster = newTestCluster(t, clusterOpts{objects: []runtime.Object{newPod("kubemoot", "op-7-x", "Pending", "False", "ContainerCreating", "op:1", "op-7")}})
	expectContains(t, r.liveDetail(t.Context(), "kubemoot"), "downloading Kubemoot images", "; the model server downloads in the background (3.8 GB)")
	close(r.job.done)
	expectAbsent(t, r.liveDetail(t.Context(), "kubemoot"), "background")
}
