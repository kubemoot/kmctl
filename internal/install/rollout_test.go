package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
)

const (
	testOllamaImage = "ollama/ollama:0.34.4"
	testRolloutPod  = "ollama-1"
)

// rolloutKubectl is a kubectl whose `rollout status` runs a hook (it sees the context, so a wait that is cancelled
// returns), whose `get --raw` reports node bytes from a function, and that answers every other command with "".
type rolloutKubectl struct {
	rollout func(ctx context.Context, calls int) error
	rx      func() int64
	calls   atomic.Int64
}

func (k *rolloutKubectl) Run(ctx context.Context, _, _ string, args ...string) (string, error) {
	switch {
	case len(args) > 1 && args[0] == "rollout":
		return "", k.rollout(ctx, int(k.calls.Add(1)))
	case len(args) > 1 && args[0] == "get" && args[1] == "--raw":
		return fmt.Sprintf(`{"node":{"network":{"rxBytes":%d}}}`, k.rx()), nil
	}
	return "", nil
}

func (k *rolloutKubectl) WithKubeconfig(string) Runner { return k }

// stepClock moves 30 s on every look, so a wait that polls for a while crosses minutes of install time in
// milliseconds of the test.
type stepClock struct{ looks atomic.Int64 }

func (c *stepClock) now() time.Time {
	return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(c.looks.Add(1)) * 30 * time.Second)
}

func (c *stepClock) elapsed() time.Duration { return time.Duration(c.looks.Load()) * 30 * time.Second }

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
	pulling := newPod(ollamaNS, testRolloutPod, "Pending", "False", "ContainerCreating", testOllamaImage, "ollama-rs")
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
	err := r.rollout(t.Context(), ollamaNS, true, "deployment/ollama")
	expect(t, err == nil, "a pull that progresses must not fail: %v", err)
	expect(t, clock.elapsed() >= 20*time.Minute, "waited %s, not past the old 300s", clock.elapsed())
}

// The wait runs `kubectl rollout status` on the far safety net only, never on the readiness timeout.
func TestRolloutCarriesOnlyTheFarSafetyNetToKubectl(t *testing.T) {
	r := cpuRun(t, nil)
	r.in.O.ReadinessTimeout = 7 * time.Minute
	r.target = Target{Context: "prod"}
	expect(t, r.rollout(t.Context(), ollamaNS, true, "deployment/ollama") == nil, "rollout")
	expect(t, r.in.D.Run.(*fakeRunner).has("rollout status deployment/ollama -n ollama --timeout="+outerTimeout), "ran %v", r.in.D.Run.(*fakeRunner).ran())
}

// A pod that cannot start fails the wait at once, naming the pod and the reason.
func TestRolloutFailsAtOnceOnAPodThatCannotStart(t *testing.T) {
	for _, reason := range []string{"ErrImagePull", "ImagePullBackOff", "InvalidImageName", "CrashLoopBackOff", "CreateContainerConfigError"} {
		t.Run(reason, func(t *testing.T) {
			k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
			pod := newPod(ollamaNS, testRolloutPod, "Pending", "False", reason, testOllamaImage, "ollama-rs")
			r, clock := rolloutRun(t, k, 45*time.Minute, pod)
			err := r.rollout(t.Context(), ollamaNS, true, "deployment/ollama")
			expect(t, err != nil, "%s must fail the wait", reason)
			expectContains(t, err.Error(), "ollama/"+testRolloutPod, reason)
			expect(t, clock.elapsed() < 5*time.Minute, "%s ended after %s, not at once", reason, clock.elapsed())
		})
	}
}

// A pod that no node can take fails the wait at once with the reason the scheduler gave.
func TestRolloutFailsAtOnceOnAnUnschedulablePod(t *testing.T) {
	k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
	pod := newPod(ollamaNS, testRolloutPod, "Pending", "False", "", testOllamaImage, "ollama-rs")
	pod.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable"}}
	r, clock := rolloutRun(t, k, 45*time.Minute, pod)
	err := r.rollout(t.Context(), ollamaNS, true, "deployment/ollama")
	expect(t, err != nil, "an unschedulable pod must fail the wait")
	expectContains(t, err.Error(), "ollama/"+testRolloutPod, "Unschedulable", "no room")
	expect(t, clock.elapsed() < 5*time.Minute, "ended after %s, not at once", clock.elapsed())
}

// Pods that progress are never refused: pulling, running init containers, and started but not yet Ready.
func TestBlockedPodIgnoresAPodThatProgresses(t *testing.T) {
	for _, waiting := range []string{"ContainerCreating", "PodInitializing", ""} {
		pod := newPod(ollamaNS, testRolloutPod, "Pending", "False", waiting, testOllamaImage, "ollama-rs")
		r := cpuRun(t, nil, pod)
		expect(t, r.blockedPod(t.Context(), []string{ollamaNS}) == nil, "%q is progress, not a block", waiting)
	}
	ready := newPod(ollamaNS, "ollama-2", "Running", "True", "", testOllamaImage, "ollama-rs")
	done := newPod(ollamaNS, "ollama-3", "Succeeded", "False", "CrashLoopBackOff", testOllamaImage, "")
	r := cpuRun(t, nil, ready, done)
	expect(t, r.blockedPod(t.Context(), []string{ollamaNS}) == nil, "a Ready pod and a finished pod are not blocks")
	expect(t, (&run{}).blockedPod(t.Context(), []string{ollamaNS}) == nil, "no cluster, no block")
}

// A pod started but never Ready, with no bytes arriving, is stopped by the safety net, which says so.
func TestRolloutSafetyNetFiresWhenNothingProgresses(t *testing.T) {
	k := &rolloutKubectl{rollout: rollsOutWhenCancelled, rx: func() int64 { return 1 }}
	starting := newPod(ollamaNS, testRolloutPod, "Running", "False", "", testOllamaImage, "ollama-rs")
	r, clock := rolloutRun(t, k, 5*time.Minute, starting)
	err := r.rollout(t.Context(), ollamaNS, true, "deployment/ollama")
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
	pulling := newPod(ollamaNS, testRolloutPod, "Pending", "False", "ContainerCreating", testOllamaImage, "ollama-rs")
	r, _ := rolloutRun(t, k, 45*time.Minute, pulling)
	r.in.D.Sleep = func(time.Duration) {}
	expect(t, r.rolloutStatus(t.Context(), ollamaNS, "deployment/ollama") == nil, "asked again until it rolled out")
	expect(t, k.calls.Load() == 3, "kubectl asked %d times", k.calls.Load())

	// with nothing pulling the same message is the answer
	k.calls.Store(0)
	k.rollout = func(context.Context, int) error { return errors.New("exceeded its progress deadline") }
	r2, _ := rolloutRun(t, k, 45*time.Minute)
	err := r2.rolloutStatus(t.Context(), ollamaNS, "deployment/ollama")
	expect(t, err != nil && strings.Contains(err.Error(), progressDeadline) && k.calls.Load() == 1, "err = %v after %d asks", err, k.calls.Load())
}
