package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

const (
	testOllamaImage = "ollama/ollama:0.34.4"
	testRolloutPod  = "ollama-1"
)

// ollamaSelector is the labels of the model server's pods, and ollamaPod makes one of them.
var (
	ollamaSelector = ollamaPodLabels
	ollamaWatch    = podWatch{namespaces: []string{ollamaNS}, selector: ollamaSelector}
)

func ollamaPod(name, phase, ready, waiting string) *unstructuredPod {
	pod := newPod(ollamaNS, name, phase, ready, waiting, testOllamaImage, "ollama-rs")
	pod.SetLabels(ollamaSelector)
	return pod
}

// rolloutKubectl is a kubectl whose `rollout status` runs a hook (it sees the context, so a wait that is cancelled
// returns), whose `get --raw` reports node bytes from a function, and that answers every other command with "".
type rolloutKubectl struct {
	rollout func(ctx context.Context, calls int) error
	rx      func() int64 // nil: the cluster gives no byte counter
	calls   atomic.Int64
}

func (k *rolloutKubectl) Run(ctx context.Context, _, _ string, args ...string) (string, error) {
	switch {
	case len(args) > 1 && args[0] == "rollout":
		return "", k.rollout(ctx, int(k.calls.Add(1)))
	case len(args) > 1 && args[0] == "get" && args[1] == "--raw" && k.rx != nil:
		return fmt.Sprintf(`{"node":{"network":{"rxBytes":%d}}}`, k.rx()), nil
	}
	return "", nil
}

func (k *rolloutKubectl) WithKubeconfig(string) Runner { return k }

// stepClock moves 30 s on every look, so a wait that polls for a while crosses minutes of install time in
// milliseconds of the test.
type stepClock struct {
	looks atomic.Int64
	step  time.Duration // how far one look moves it (30 s when zero)
}

func (c *stepClock) now() time.Time {
	return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(c.looks.Add(1)) * c.stepOf())
}

func (c *stepClock) elapsed() time.Duration { return time.Duration(c.looks.Load()) * c.stepOf() }

func (c *stepClock) stepOf() time.Duration {
	if c.step == 0 {
		return 30 * time.Second
	}
	return c.step
}

// rolloutRun is a run with fast ticks, a fake clock, a fake kubectl and the given pods in the ollama namespace.
func rolloutRun(t *testing.T, k *rolloutKubectl, limit time.Duration, pods ...runtime.Object) (*run, *stepClock) {
	t.Helper()
	old := detailEvery
	detailEvery = time.Millisecond
	t.Cleanup(func() { detailEvery = old })
	r := cpuRun(t, nil, pods...)
	clock := &stepClock{}
	r.in.D.Now = clock.now
	r.in.O.ReadinessTimeout = limit
	r.kubectl = k
	r.target = Target{Context: "prod"}
	return r, clock
}

// rollsOutWhenCancelled is a rollout that never finishes by itself: it returns when its wait is ended.
func rollsOutWhenCancelled(ctx context.Context, _ int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("the rollout was never ended: the wait did not stop it")
	}
}

// A long pull that ends Ready passes, though it takes longer than the old 300 s: bytes keep arriving, so the pod
// progresses, and the readiness timeout counts only time without progress.
func TestRolloutWaitsOutALongPull(t *testing.T) {
	var total atomic.Int64
	k := &rolloutKubectl{rx: func() int64 { return total.Add(64 << 20) }}
	pulling := ollamaPod(testRolloutPod, "Pending", "False", "ContainerCreating")
	r, clock := rolloutRun(t, k, 5*time.Minute, pulling)
	k.rollout = func(ctx context.Context, _ int) error {
		for clock.elapsed() < 20*time.Minute {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			time.Sleep(time.Millisecond)
		}
		return nil // Ready at last
	}
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err == nil, "a pull that progresses must not fail: %v", err)
	expect(t, clock.elapsed() >= 20*time.Minute, "waited %s, not past the old 300s", clock.elapsed())
}

// The wait runs `kubectl rollout status` on the far safety net only, never on the readiness timeout.
func TestRolloutCarriesOnlyTheFarSafetyNetToKubectl(t *testing.T) {
	r := cpuRun(t, nil)
	r.in.O.ReadinessTimeout = 7 * time.Minute
	r.target = Target{Context: "prod"}
	expect(t, r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama") == nil, "rollout")
	expect(t, r.in.D.Run.(*fakeRunner).has("rollout status deployment/ollama -n ollama --timeout="+outerTimeout), "ran %v", r.in.D.Run.(*fakeRunner).ran())
}

// A pod that cannot start fails the wait at once, naming the pod and the reason.
func TestRolloutFailsAtOnceOnAPodThatCannotStart(t *testing.T) {
	for _, reason := range []string{reasonErrImagePull, reasonImagePullBackOff, reasonInvalidImage, reasonCrashLoop, reasonConfigError} {
		t.Run(reason, func(t *testing.T) {
			k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
			pod := ollamaPod(testRolloutPod, "Pending", "False", reason)
			r, clock := rolloutRun(t, k, 45*time.Minute, pod)
			err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
			expect(t, err != nil, "%s must fail the wait", reason)
			expectContains(t, err.Error(), "ollama/"+testRolloutPod, reason)
			expect(t, clock.elapsed() < 5*time.Minute, "%s ended after %s, not at once", reason, clock.elapsed())
		})
	}
}

// A pod that no node can take fails the wait at once with the reason the scheduler gave.
func TestRolloutFailsAtOnceOnAnUnschedulablePod(t *testing.T) {
	k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
	pod := ollamaPod(testRolloutPod, "Pending", "False", "")
	pod.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}}
	r, clock := rolloutRun(t, k, 45*time.Minute, pod)
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err != nil, "an unschedulable pod must fail the wait")
	expectContains(t, err.Error(), "ollama/"+testRolloutPod, "Unschedulable", "no room")
	expect(t, clock.elapsed() < 5*time.Minute, "ended after %s, not at once", clock.elapsed())
}

// Pods that progress are never refused: pulling, running init containers, and started but not yet Ready.
func TestBlockedPodIgnoresAPodThatProgresses(t *testing.T) {
	for _, waiting := range []string{"ContainerCreating", "PodInitializing", ""} {
		pod := ollamaPod(testRolloutPod, "Pending", "False", waiting)
		r := cpuRun(t, nil, pod)
		expect(t, r.blockedPod(t.Context(), ollamaWatch) == nil, "%q is progress, not a block", waiting)
	}
	ready := ollamaPod("ollama-2", "Running", "True", "")
	done := ollamaPod("ollama-3", "Succeeded", "False", reasonCrashLoop)
	r := cpuRun(t, nil, ready, done)
	expect(t, r.blockedPod(t.Context(), ollamaWatch) == nil, "a Ready pod and a finished pod are not blocks")
	expect(t, (&run{}).blockedPod(t.Context(), ollamaWatch) == nil, "no cluster, no block")
}

// A pod started but never Ready, with no bytes arriving, is stopped by the safety net, which says so.
func TestRolloutSafetyNetFiresWhenNothingProgresses(t *testing.T) {
	k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
	starting := ollamaPod(testRolloutPod, "Running", "False", "")
	r, clock := rolloutRun(t, k, 5*time.Minute, starting)
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err != nil, "no progress must end the wait")
	expectContains(t, err.Error(), "did not become ready within 5m0s without progress", "--readiness-timeout")
	expect(t, clock.elapsed() >= 5*time.Minute, "ended after %s, before the safety net", clock.elapsed())
}

// The Deployment's own ten-minute progress window runs out during a long pull: that is asked again while the
// pods only pull, and is a failure once they do not.
func TestRolloutAsksAgainWhenTheProgressDeadlinePassedDuringAPull(t *testing.T) {
	var total atomic.Int64
	k := &rolloutKubectl{rx: func() int64 { return total.Add(64 << 20) }}
	k.rollout = func(_ context.Context, call int) error {
		if call < 3 {
			return errors.New("error: deployment \"ollama\" exceeded its progress deadline")
		}
		return nil
	}
	pulling := ollamaPod(testRolloutPod, "Pending", "False", "ContainerCreating")
	r, _ := rolloutRun(t, k, 45*time.Minute, pulling)
	r.in.D.Sleep = func(time.Duration) {}
	expect(t, r.rolloutStatus(t.Context(), ollamaNS, ollamaSelector, "deployment/ollama") == nil, "asked again until it rolled out")
	expect(t, k.calls.Load() == 3, "kubectl asked %d times", k.calls.Load())

	// with nothing pulling the same message is the answer
	k.calls.Store(0)
	k.rollout = func(context.Context, int) error { return errors.New("exceeded its progress deadline") }
	r2, _ := rolloutRun(t, k, 45*time.Minute)
	err := r2.rolloutStatus(t.Context(), ollamaNS, ollamaSelector, "deployment/ollama")
	expect(t, err != nil && strings.Contains(err.Error(), progressDeadline) && k.calls.Load() == 1, "err = %v after %d asks", err, k.calls.Load())
}

// A pod of another workload that crashes does not fail this rollout; one of its own does.
func TestBlockedPodIsScopedToTheRollingWorkload(t *testing.T) {
	other := newPod(ollamaNS, "other-1", "Pending", "False", reasonCrashLoop, "x:1", "other-rs")
	other.SetLabels(map[string]string{"app": "other"})
	r := cpuRun(t, nil, other)
	r.target = Target{Context: "prod"}
	expect(t, r.blockedPod(t.Context(), ollamaWatch) == nil, "an unrelated pod must not fail the rollout")
	expect(t, r.blockedPod(t.Context(), podWatch{namespaces: []string{ollamaNS}}) != nil, "with no selector every pod counts")
}

// A pod list that fails is said under KMCTL_DEBUG, not skipped in silence.
func TestBlockedPodSaysAListErrorUnderDebug(t *testing.T) {
	t.Setenv("KMCTL_DEBUG", "1")
	r := cpuRun(t, nil)
	r.cluster = listFails{r.cluster}
	expect(t, r.blockedPod(t.Context(), ollamaWatch) == nil, "an error does not block")
	expectContains(t, flatten(r.in.UI.Out.(fmt.Stringer).String()), "debug: the pods of ollama cannot be listed")
}

// A pod no node takes is named with the scheduler's own reason.
func TestBlockedPodNamesTheSchedulersReason(t *testing.T) {
	pod := ollamaPod(testRolloutPod, "Pending", "False", "")
	pod.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "SchedulingGated"}}
	r := cpuRun(t, nil, pod)
	r.target = Target{Context: "prod"}
	err := r.blockedPod(t.Context(), ollamaWatch)
	expect(t, err != nil, "a pod no node takes blocks")
	expectContains(t, err.Error(), "SchedulingGated", "ollama/"+testRolloutPod)
}

// withInit is a pod whose init containers are in the given states, each "terminated", "running" or "waiting".
func withInit(name string, states ...string) *unstructuredPod {
	pod := ollamaPod(name, "Pending", "False", "PodInitializing")
	var statuses []any
	for i, state := range states {
		st := map[string]any{state: map[string]any{}}
		if state == "terminated" {
			st = map[string]any{state: map[string]any{"exitCode": int64(0), "reason": "Completed"}}
		}
		statuses = append(statuses, map[string]any{"name": fmt.Sprintf("init-%d", i), "state": st})
	}
	pod.Object["status"].(map[string]any)["initContainerStatuses"] = statuses
	return pod
}

// setPod replaces the pod in the fake cluster, as the kubelet moving a container on would.
func setPod(t *testing.T, r *run, pod *unstructuredPod) {
	t.Helper()
	_, err := r.cluster.(*KubeCluster).Dyn.Resource(gvrPod).Namespace(ollamaNS).Update(context.Background(), pod, metav1.UpdateOptions{})
	expect(t, err == nil, "update the pod: %v", err)
}

// Init containers that complete one after the other are progress with no byte counter at all: the rollout goes on
// past the readiness timeout.
func TestRolloutCountsAnInitContainerProgressing(t *testing.T) {
	const inits = 12
	stage := func(k int) []string { // the first k init containers completed, the next one running
		states := make([]string, inits)
		for i := range states {
			states[i] = map[bool]string{true: "terminated", false: "waiting"}[i < k]
		}
		if k < inits {
			states[k] = "running"
		}
		return states
	}
	k := &rolloutKubectl{} // no counter: the stats are not JSON
	r, clock := rolloutRun(t, k, 5*time.Minute, withInit(testRolloutPod, stage(0)...))
	clock.step = 2 * time.Second // a look is short, so a change is seen within a few seconds of install time
	k.rollout = func(ctx context.Context, _ int) error {
		for step := 1; step <= inits; step++ {
			until := clock.elapsed() + time.Minute
			for clock.elapsed() < until {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				time.Sleep(time.Millisecond)
			}
			setPod(t, r, withInit(testRolloutPod, stage(step)...))
		}
		return nil
	}
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err == nil, "a pod whose containers keep moving on must not time out: %v (elapsed %s)", err, clock.elapsed())
	expect(t, clock.elapsed() >= 10*time.Minute, "waited %s", clock.elapsed())
}

// A pod that sits in ContainerCreating (a volume or Secret that is not there) is no progress: with no byte counter
// the safety net ends it.
func TestRolloutStuckVolumeIsNoProgress(t *testing.T) {
	k := &rolloutKubectl{rollout: rollsOutWhenCancelled}
	stuck := ollamaPod(testRolloutPod, "Pending", "False", "ContainerCreating")
	r, clock := rolloutRun(t, k, 5*time.Minute, stuck)
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err != nil, "an unchanging pod must end at the safety net")
	expectContains(t, err.Error(), "without progress", "--readiness-timeout")
	expect(t, clock.elapsed() >= 5*time.Minute, "ended after %s", clock.elapsed())
}

// The re-ask loop ends with the context, also while it sleeps between asks.
func TestRolloutStatusEndsWithTheContextMidLoop(t *testing.T) {
	k := &rolloutKubectl{rx: func() int64 { return 1 }}
	k.rollout = func(context.Context, int) error { return errors.New("exceeded its progress deadline") }
	r, _ := rolloutRun(t, k, 45*time.Minute, ollamaPod(testRolloutPod, "Pending", "False", "ContainerCreating"))
	ctx, cancel := context.WithCancel(t.Context())
	r.in.D.Sleep = func(time.Duration) { cancel(); time.Sleep(time.Second) }
	err := r.rolloutStatus(ctx, ollamaNS, ollamaSelector, "deployment/ollama")
	expect(t, errors.Is(err, context.Canceled), "err = %v", err)
	expect(t, k.calls.Load() == 1, "asked %d times after the cancel", k.calls.Load())
	// a context that ended before the first ask asks nothing
	k.calls.Store(0)
	expect(t, errors.Is(r.rolloutStatus(ctx, ollamaNS, ollamaSelector, "deployment/ollama"), context.Canceled) && k.calls.Load() == 0, "asked on an ended context")
}

// The error of a pull that cannot be had names the host and says nothing of a pod when none is known.
func TestPullStuckErrorWithoutAPod(t *testing.T) {
	e := &pullStuck{host: "harbor.test", action: "Check access to harbor.test.", said: "pull access denied"}
	expect(t, e.Error() == "Can't download images from harbor.test.\nCheck access to harbor.test.\nThe cluster said: pull access denied", "text %q", e.Error())
	e.pod, e.reason = "ollama/ollama-1", reasonImagePullBackOff
	expectContains(t, e.Error(), "The pod ollama/ollama-1 is in ImagePullBackOff.")
}

// A quiet wait leaves the live line to others; a wait that is not quiet paints it.
func TestQuietRolloutPaintsNoDetail(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		var total atomic.Int64
		k := &rolloutKubectl{rx: func() int64 { return total.Add(64 << 20) }}
		r, clock := rolloutRun(t, k, 45*time.Minute, ollamaPod(testRolloutPod, "Pending", "False", "ContainerCreating"))
		k.rollout = func(ctx context.Context, _ int) error {
			for clock.elapsed() < 3*time.Minute && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			return nil
		}
		err := r.in.UI.Step(t.Context(), 1, 1, "Waiting", func(ctx context.Context) error {
			return r.rollout(ctx, ollamaNS, quiet, ollamaSelector, "deployment/ollama")
		})
		expect(t, err == nil, "rollout: %v", err)
		out := r.in.UI.Out.(fmt.Stringer).String()
		expect(t, strings.Contains(out, "downloading") == !quiet, "quiet=%v printed %q", quiet, out)
	}
}

// listFails is a cluster whose lists are refused.
type listFails struct{ Cluster }

func (listFails) List(context.Context, schema.GroupVersionResource, string) ([]unstructured.Unstructured, error) {
	return nil, errors.New("forbidden")
}

// containerPod is an ollama pod whose container runs but is not Ready, with the given restarts and container Ready flag.
func containerPod(name string, restarts int64, containerReady bool) *unstructuredPod {
	pod := ollamaPod(name, "Running", "False", "")
	pod.Object["status"].(map[string]any)["containerStatuses"] = []any{map[string]any{
		"name": "ollama", "ready": containerReady, "restartCount": restarts, "state": map[string]any{"running": map[string]any{}}}}
	return pod
}

// loopsUntilEnded runs change once per minute of install time until the wait ends.
func loopsUntilEnded(clock *stepClock, change func(i int)) func(context.Context, int) error {
	return func(ctx context.Context, _ int) error {
		for i := 1; ctx.Err() == nil; i++ {
			until := clock.elapsed() + time.Minute
			for clock.elapsed() < until && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
			change(i)
		}
		return ctx.Err()
	}
}

// expectNetFires is the shared end of the three loops: the wait ends at the safety net, with no progress counted.
func expectNetFires(t *testing.T, r *run, clock *stepClock) {
	t.Helper()
	err := r.rollout(t.Context(), ollamaNS, true, ollamaSelector, "deployment/ollama")
	expect(t, err != nil, "a pod going nowhere must end at the safety net")
	expectContains(t, err.Error(), "did not become ready within 5m0s without progress")
	expect(t, clock.elapsed() < 30*time.Minute, "the net held for %s: something counted as progress", clock.elapsed())
}

// Restarts are no progress: a pod that restarts every minute and never reaches CrashLoopBackOff ends at the net.
func TestRolloutNetFiresWhileTheRestartCountRises(t *testing.T) {
	k := &rolloutKubectl{}
	r, clock := rolloutRun(t, k, 5*time.Minute, containerPod(testRolloutPod, 0, false))
	clock.step = 2 * time.Second
	k.rollout = loopsUntilEnded(clock, func(i int) { setPod(t, r, containerPod(testRolloutPod, int64(i), false)) })
	expectNetFires(t, r, clock)
}

// A Ready that drops and returns is no progress after the first time it was Ready.
func TestRolloutNetFiresWhileReadyFlaps(t *testing.T) {
	k := &rolloutKubectl{}
	r, clock := rolloutRun(t, k, 5*time.Minute, containerPod(testRolloutPod, 0, false))
	clock.step = 2 * time.Second
	k.rollout = loopsUntilEnded(clock, func(i int) { setPod(t, r, containerPod(testRolloutPod, 0, i%2 == 1)) })
	expectNetFires(t, r, clock)
}

// A pod made again and again (ReplicaSet churn) is no progress: the milestones are the containers', not the pod's.
func TestRolloutNetFiresWhileThePodIsRecreated(t *testing.T) {
	k := &rolloutKubectl{}
	r, clock := rolloutRun(t, k, 5*time.Minute, containerPod("ollama-0", 0, false))
	clock.step = 2 * time.Second
	k.rollout = loopsUntilEnded(clock, func(i int) {
		pods := r.cluster.(*KubeCluster).Dyn.Resource(gvrPod).Namespace(ollamaNS)
		_ = pods.Delete(context.Background(), fmt.Sprintf("ollama-%d", i-1), metav1.DeleteOptions{})
		_, err := pods.Create(context.Background(), containerPod(fmt.Sprintf("ollama-%d", i), 0, false), metav1.CreateOptions{})
		expect(t, err == nil, "create: %v", err)
	})
	expectNetFires(t, r, clock)
}

// The selector is the label of the pods in the release's ollama.yaml (the fixture is a copy of it): the Deployment's
// selector and its pod template both carry it.
func TestOllamaSelectorMatchesTheManifestsPodLabels(t *testing.T) {
	text, err := os.ReadFile("testdata/manifests/ollama.yaml")
	expect(t, err == nil, "read: %v", err)
	var found bool
	for _, doc := range strings.Split(string(text), "\n---") {
		var d struct {
			Kind string `json:"kind"`
			Spec struct {
				Selector struct {
					MatchLabels map[string]string `json:"matchLabels"`
				} `json:"selector"`
				Template struct {
					Metadata struct {
						Labels map[string]string `json:"labels"`
					} `json:"metadata"`
				} `json:"template"`
			} `json:"spec"`
		}
		if yaml.Unmarshal([]byte(doc), &d) != nil || d.Kind != "Deployment" {
			continue
		}
		found = true
		for k, v := range ollamaPodLabels {
			expect(t, d.Spec.Template.Metadata.Labels[k] == v && d.Spec.Selector.MatchLabels[k] == v, "label %s=%s is not on the Deployment's pods", k, v)
		}
	}
	expect(t, found, "no Deployment in ollama.yaml")
}

// A pod of another workload that pulls does not make "only pulling" true, and one of the workload's own does.
func TestOnlyPullingIsScopedToTheWorkload(t *testing.T) {
	other := newPod(ollamaNS, "other-1", "Pending", "False", "ContainerCreating", "x:1", "other-rs")
	other.SetLabels(map[string]string{"app": "other"})
	r := cpuRun(t, nil, other, ollamaPod(testRolloutPod, "Running", "False", ""))
	expect(t, !r.onlyPulling(t.Context(), []string{ollamaNS}, ollamaSelector), "the workload's pod is not pulling")
	expect(t, r.onlyPulling(t.Context(), []string{ollamaNS}, map[string]string{"app": "other"}), "the other pod is")
}
