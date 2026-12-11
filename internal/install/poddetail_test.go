package install

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"github.com/kubemoot/kmctl/internal/accel"
	"k8s.io/apimachinery/pkg/runtime"
)

// readyPod is a pod whose Ready condition is True, owned by a ReplicaSet.
func readyPod(name string) *unstructuredPod {
	return newPod("kubemoot", name, "Running", "True", "", "", "")
}

func warning(pod, reason, message string) runtime.Object {
	return &unstructuredPod{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": pod + "-" + reason, "namespace": "kubemoot"},
		"involvedObject": map[string]any{"name": pod},
		"type":           "Warning", "reason": reason, "message": message,
		"lastTimestamp": "2026-12-10T12:00:00Z",
	}}
}

func podRun(t *testing.T, objs ...runtime.Object) *run {
	t.Helper()
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.Now = func() time.Time { return time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC) }
	return &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{}}, cluster: newTestCluster(t, clusterOpts{objects: objs}), target: Target{Context: "prod"}}
}

func TestPodDetailForEachReason(t *testing.T) {
	secretEvent := warning("kubemoot-operator-dashboard-7d9-abc", "FailedMount", `MountVolume.SetUp failed for volume "creds" : secret "nats.k.observer" not found`)
	rows := []struct {
		name   string
		pod    *unstructuredPod
		more   []runtime.Object
		want   string
		absent []string
	}{
		{"a missing Secret is starting, not an error", newPod("kubemoot", "kubemoot-operator-dashboard-7d9-abc", "Pending", "False", "ContainerCreating", "dash:1", "kubemoot-operator-dashboard-7d9"),
			[]runtime.Object{secretEvent}, "starting Kubemoot (1 of 2 ready)", []string{"Secret", "nats.k.observer", "dashboard", "ContainerCreating"}},
		{"pulling", newPod("kubemoot", "op-7d9-abc", "Pending", "False", "ContainerCreating", "harbor/op:1", "op-7d9"), nil, "downloading Kubemoot images (1 of 2)", []string{"op-7d9"}},
		{"image pull backoff shows at once", newPod("kubemoot", "op-7d9-abc", "Pending", "False", "ImagePullBackOff", "harbor/op:1", "op-7d9"), nil, "Can't download images from the registry. Check access to the registry and the --registry-auth credentials.", nil},
		{"err image pull shows at once", newPod("kubemoot", "op-7d9-abc", "Pending", "False", "ErrImagePull", "harbor/op:1", "op-7d9"), nil, "Can't download images from the registry. Check access to the registry and the --registry-auth credentials.", nil},
		{"crash loop waits for the timeout to be reported", newPod("kubemoot", "op-7d9-abc", "Running", "False", "CrashLoopBackOff", "op:1", "op-7d9"), nil, "starting Kubemoot (1 of 2 ready)", []string{"Crash"}},
		{"readiness probe not yet passing", newPod("kubemoot", "op-7d9-abc", "Running", "False", "", "", "op-7d9"), nil, "starting Kubemoot (1 of 2 ready)", nil},
		{"unschedulable shows at once", unschedulablePod(), []runtime.Object{warning("u", "FailedScheduling", "0/1 nodes are available: 1 Insufficient memory.")}, "waiting for room on the cluster", []string{"Insufficient"}},
	}
	for _, r := range rows {
		objs := append([]runtime.Object{readyPod("other"), r.pod}, r.more...)
		got := podRun(t, objs...).podDetail(t.Context(), "kubemoot")
		expect(t, got == r.want, "%s: got %q, want %q", r.name, got, r.want)
		expectAbsent(t, got, r.absent...)
	}
}

func unschedulablePod() *unstructuredPod {
	p := newPod("kubemoot", "u", "Pending", "False", "", "", "")
	p.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}}
	return p
}

func TestPodDetailNamesTheNamespaceAsAPlainSubject(t *testing.T) {
	r := podRun(t, newPod("nats", "n-0", "Running", "False", "", "", ""), newPod("cnpg-system", "c-1", "Running", "False", "", "", ""))
	expect(t, r.podDetail(t.Context(), "nats") == "starting NATS (0 of 1 ready)", "%q", r.podDetail(t.Context(), "nats"))
	expect(t, r.podDetail(t.Context(), "cnpg-system") == "starting the document store (0 of 1 ready)", "%q", r.podDetail(t.Context(), "cnpg-system"))
	expect(t, subjectOf([]string{"ollama"}) == "the model server" && subjectOf([]string{"hello"}) == "the crew" && subjectOf([]string{"a", "b"}) == "Kubemoot", "subjects")
}

func TestPodDetailCountsByTheReadyConditionOnly(t *testing.T) {
	r := podRun(t, readyPod("a"), readyPod("b"),
		newPod("kubemoot", "job-1", "Succeeded", "False", "", "", ""),
		newPod("kubemoot", "c", "Running", "False", "", "", ""))
	expect(t, r.podDetail(t.Context(), "kubemoot") == "starting Kubemoot (2 of 3 ready)", "got %q", r.podDetail(t.Context(), "kubemoot"))
	expect(t, podRun(t, readyPod("a")).podDetail(t.Context(), "kubemoot") == "", "all ready, nothing to say")
	expect(t, podRun(t).podDetail(t.Context(), "kubemoot") == "", "no pods, nothing to say")
}

func TestTimeoutReportsEachCauseWithTheActionToTake(t *testing.T) {
	r := podRun(t,
		newPod("kubemoot", "dash-7-x", "Pending", "False", "ContainerCreating", "dash:1", "dash-7"),
		warning("dash-7-x", "FailedMount", `secret "nats.k.observer" not found`),
		newPod("kubemoot", "plc-7-y", "Running", "False", "CrashLoopBackOff", "plc:1", "plc-7"),
		newPod("nats", "pulling-0", "Pending", "False", "ContainerCreating", "nats:2", ""),
		newPod("cnpg-system", "bad-0", "Pending", "False", "ImagePullBackOff", "private/pg:1", ""),
		readyPod("fine"))
	err := r.timedOut(t.Context(), wait{what: "Kubemoot", timeout: time.Minute, flag: "--readiness-timeout"}, true, nil)
	msg := err.Error()
	expectContains(t, msg, "nats:2 is still downloading after", "Check your network, or rerun with a longer --readiness-timeout",
		"Can't download images from the registry. Check access to the registry and the --registry-auth credentials",
		"Kubemoot did not start; this is a problem in Kubemoot, not in your setup", "kubectl --context prod logs dash-7-x -n kubemoot --all-containers",
		issuesURL, "Details for a bug report: pod kubemoot/dash-7-x: Secret nats.k.observer; pod kubemoot/plc-7-y: CrashLoopBackOff")
	expectAbsent(t, msg, "kubemoot/fine")
}

func TestTimeoutReportsAMissingConfigMapAsAKubemootProblem(t *testing.T) {
	r := podRun(t, newPod("kubemoot", "p-1", "Pending", "False", "ContainerCreating", "p:1", "p"), warning("p-1", "FailedMount", `configmap "kubemoot-ca" not found`))
	expectContains(t, r.notReadyNote(t.Context()), "not in your setup", "Details for a bug report: pod kubemoot/p-1: Configmap kubemoot-ca")
}

func TestTimeoutReportsNoRoomWithTheShortfall(t *testing.T) {
	objs := []runtime.Object{unschedulablePod(), warning("u", "FailedScheduling", "0/1 nodes are available: 1 Insufficient memory")}
	generic := podRun(t, objs...)
	expectContains(t, generic.notReadyNote(t.Context()), "The cluster needs more memory or CPU.", "The cluster says: 0/1 nodes are available: 1 Insufficient memory.")
	dd := podRun(t, objs...)
	dd.target = Target{Context: contextDockerDesktop}
	expectContains(t, dd.notReadyNote(t.Context()), "Docker Desktop needs more memory or CPU (Settings, Resources).", "Insufficient memory")
}

func TestTimeoutNamesTheEmbeddingModelAndHowToPullIt(t *testing.T) {
	em := embeddingModelObject("False", "NoServer")
	em.(*unstructuredPod).Object["spec"] = map[string]any{"model": "nomic-embed-text"}
	note := podRun(t, readyPod("a"), em).notReadyNote(t.Context())
	expectContains(t, note, "No model server has the embedding model nomic-embed-text: pull it on your model server (ollama pull nomic-embed-text).")
	expect(t, podRun(t, readyPod("a"), embeddingModelObject("False", "Other")).notReadyNote(t.Context()) == "", "another reason says nothing")
}

func TestDetailIsPrintedInPlainModeOnlyWhenItChanges(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	u := plainUI(rig.testDeps, "")
	err := u.Step(t.Context(), 4, 8, "Installing Kubemoot", func(context.Context) error {
		for _, d := range []string{"1 of 3 pods ready; waiting on a", "1 of 3 pods ready; waiting on a", "2 of 3 pods ready; waiting on b", "", "2 of 3 pods ready; waiting on b"} {
			u.Detail(d)
		}
		return nil
	})
	expect(t, err == nil, "step: %v", err)
	out := rig.out.String()
	expect(t, strings.Count(out, "1 of 3 pods ready; waiting on a") == 1, "repeated detail printed:\n%s", out)
	expect(t, strings.Count(out, "2 of 3 pods ready; waiting on b") == 1, "second detail printed %d times:\n%s", strings.Count(out, "2 of 3 pods ready; waiting on b"), out)
	u.Detail("outside a step") // ignored
}

func TestFrameShowsTheDetailAndKeepsItWhenTheWordsDoNotFit(t *testing.T) {
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	st := &stepState{n: 4, total: 8, label: "Installing Kubemoot", detail: "4 of 6 pods ready; waiting on dashboard (missing Secret nats.k.observer)"}
	wide := fitFrame(200, "⠋", st, time.Second, bar)
	expectContains(t, wide, "Installing Kubemoot - 4 of 6 pods ready", "missing Secret nats.k.observer", "0:01")
	mid := fitFrame(95, "⠋", st, time.Second, bar)
	expectContains(t, mid, "4 of 6 pods ready", "0:01")
	expectAbsent(t, mid, "Installing Kubemoot")
	for _, w := range []int{40, 60, 95, 200} {
		expect(t, len(strings.ReplaceAll(fitFrame(w, "⠋", st, time.Second, bar), "\n", "")) > 0 && !strings.Contains(fitFrame(w, "⠋", st, time.Second, bar), "\n"), "width %d", w)
	}
}

func TestWithDetailRefreshesWhileTheCommandRuns(t *testing.T) {
	old := detailEvery
	detailEvery = 5 * time.Millisecond
	t.Cleanup(func() { detailEvery = old })
	r := podRun(t, newPod("kubemoot", "op-7-x", "Pending", "False", "ContainerCreating", "op:1", "op-7"))
	var out strings.Builder
	r.in.UI = &UI{Plain: true, Out: &out}
	err := r.in.UI.Step(t.Context(), 1, 1, "Installing", func(ctx context.Context) error {
		return r.withDetail(ctx, []string{"kubemoot"}, func() error { time.Sleep(60 * time.Millisecond); return nil })
	})
	expect(t, err == nil, "step: %v", err)
	expect(t, strings.Count(out.String(), "downloading Kubemoot images (0 of 1)") == 1, "detail lines:\n%s", out.String())
	expect(t, helmNamespace([]string{"upgrade", "-n", "x"}) == "x" && helmNamespace([]string{"upgrade", "--namespace", "y"}) == "y" && helmNamespace([]string{"show"}) == "", "helmNamespace")
}

func TestStepWordsFollowTheModelChoice(t *testing.T) {
	cpu := &run{}
	host := &run{model: ModelChoice{Host: &HostServer{Engine: EngineOllama}}}
	hostAcc := &run{model: host.model, in: &Installer{acc: accel.Result{Kind: accel.NVIDIA}}}
	hostNone := &run{model: host.model, in: &Installer{}}
	expect(t, cpu.waitLabel() == "Downloading the model and starting the model server", "cpu wait: %q", cpu.waitLabel())
	expect(t, host.waitLabel() == "Starting the document store and connecting the model server", "host wait: %q", host.waitLabel())
	expectAbsent(t, host.waitLabel(), "download")
	expect(t, cpu.askLabel() == "Asking the crew a question (a small CPU model can take a minute or two)", "cpu ask: %q", cpu.askLabel())
	expectContains(t, hostAcc.askLabel(), "the first answer loads the model into the accelerator's memory, which can take a minute")
	expectAbsent(t, hostAcc.askLabel(), "CPU")
	expectAbsent(t, hostNone.askLabel(), "CPU", "accelerator")
}
