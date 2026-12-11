package install

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"k8s.io/apimachinery/pkg/runtime"
)

// readyPod is a pod whose Ready condition is True, owned by a ReplicaSet.
func readyPod(name string) *unstructuredPod {
	return newPod("kubemoot", name, "Running", "True", "", "", "")
}

func warning(ns, pod, reason, message string) runtime.Object {
	return &unstructuredPod{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": pod + "-" + reason, "namespace": ns},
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
	rows := []struct {
		name string
		pod  *unstructuredPod
		more []runtime.Object
		want string
	}{
		{"missing Secret", newPod("kubemoot", "kubemoot-operator-dashboard-7d9-abc", "Pending", "False", "ContainerCreating", "dash:1", "kubemoot-operator-dashboard-7d9"),
			[]runtime.Object{warning("kubemoot", "kubemoot-operator-dashboard-7d9-abc", "FailedMount", `MountVolume.SetUp failed for volume "creds" : secret "nats.k.observer" not found`)},
			"1 of 2 pods ready; waiting on kubemoot-operator-dashboard (missing Secret nats.k.observer)"},
		{"pulling", newPod("kubemoot", "op-7d9-abc", "Pending", "False", "ContainerCreating", "harbor/op:1", "op-7d9"), nil, "waiting on op (pulling harbor/op:1)"},
		{"image pull backoff", newPod("kubemoot", "op-7d9-abc", "Pending", "False", "ImagePullBackOff", "harbor/op:1", "op-7d9"), nil, "waiting on op (ImagePullBackOff)"},
		{"crash loop", newPod("kubemoot", "op-7d9-abc", "Running", "False", "CrashLoopBackOff", "op:1", "op-7d9"), nil, "waiting on op (CrashLoopBackOff)"},
		{"no telling reason", newPod("kubemoot", "op-7d9-abc", "Running", "False", "", "", "op-7d9"), nil, "waiting on op and"},
	}
	for _, r := range rows {
		objs := append([]runtime.Object{readyPod("other"), r.pod}, r.more...)
		got := podRun(t, objs...).podDetail(t.Context(), "kubemoot")
		if r.name == "no telling reason" {
			expect(t, strings.Contains(got, "waiting on op") && !strings.Contains(got, "("), "%s: %q", r.name, got)
			continue
		}
		expectContains(t, got, r.want)
	}
}

func TestPodDetailCountsByTheReadyConditionOnly(t *testing.T) {
	r := podRun(t, readyPod("a"), readyPod("b"),
		newPod("kubemoot", "job-1", "Succeeded", "False", "", "", ""),
		newPod("kubemoot", "c", "Running", "False", "", "", ""))
	got := r.podDetail(t.Context(), "kubemoot")
	expectContains(t, got, "2 of 3 pods ready; waiting on c")
	all := podRun(t, readyPod("a"))
	expect(t, all.podDetail(t.Context(), "kubemoot") == "", "all ready, nothing to say")
	expect(t, podRun(t).podDetail(t.Context(), "kubemoot") == "", "no pods, nothing to say")
	unsched := newPod("kubemoot", "u", "Pending", "False", "", "", "")
	unsched.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}}
	expectContains(t, podRun(t, unsched).podDetail(t.Context(), "kubemoot"), "(Unschedulable)")
}

func TestTimeoutListsEachPodNotReadyWithItsReason(t *testing.T) {
	r := podRun(t,
		newPod("kubemoot", "dash-7-x", "Pending", "False", "ContainerCreating", "dash:1", "dash-7"),
		warning("kubemoot", "dash-7-x", "FailedMount", `secret "nats.k.observer" not found`),
		newPod("kubemoot", "plc-7-y", "Running", "False", "CrashLoopBackOff", "plc:1", "plc-7"),
		newPod("nats", "pulling-0", "Pending", "False", "ContainerCreating", "nats:2", ""),
		readyPod("fine"))
	err := r.timedOut(t.Context(), wait{what: "Kubemoot", timeout: time.Minute, flag: "--readiness-timeout"}, true, nil)
	expectContains(t, err.Error(), "pod kubemoot/dash-7-x is not ready: missing Secret nats.k.observer", "pod kubemoot/plc-7-y is not ready: CrashLoopBackOff", "pod nats/pulling-0 is still pulling nats:2")
	expectAbsent(t, err.Error(), "kubemoot/fine")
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
	expect(t, strings.Count(out.String(), "waiting on op (pulling op:1)") == 1, "detail lines:\n%s", out.String())
	expect(t, helmNamespace([]string{"upgrade", "-n", "x"}) == "x" && helmNamespace([]string{"upgrade", "--namespace", "y"}) == "y" && helmNamespace([]string{"show"}) == "", "helmNamespace")
}
