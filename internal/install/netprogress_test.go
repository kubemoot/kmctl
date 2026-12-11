package install

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// pullingRun is a run with an image still arriving, whose node reports the bytes it received: each look at the
// counter adds step bytes (0 for a download that has stopped).
func pullingRun(t *testing.T, step int64) (*run, *time.Time) {
	t.Helper()
	var total int64 = 1 << 30
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 1 && c.Args[0] == "get" && c.Args[1] == "--raw" {
			total += step
			return fmt.Sprintf(`{"node":{"network":{"rxBytes":%d}}}`, total), nil
		}
		return "", nil
	}, newPod("kubemoot", "op-7-x", "Pending", "False", "ContainerCreating", "harbor.test/ollama/ollama:0.34.4", "op-7"))
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	r.in.D.Now = func() time.Time { return now }
	r.in.D.Sleep = func(d time.Duration) { now = now.Add(d) }
	return r, &now
}

// A download that keeps receiving bytes goes on past the readiness timeout: the timeout counts time without progress.
func TestWaitGoesOnWhileBytesKeepArriving(t *testing.T) {
	r, now := pullingRun(t, 64<<20)
	r.in.O.ReadinessTimeout = 5 * time.Minute
	start := *now
	polls := 0
	err := r.waitFor(t.Context(), wait{what: "Kubemoot", pods: []string{"kubemoot"}, ready: func(context.Context) (bool, error) {
		polls++
		return polls > 100, nil // 100 polls of 5 s: well past the 5 minutes
	}})
	expect(t, err == nil, "a progressing download must not time out: %v", err)
	expect(t, now.Sub(start) > 5*time.Minute, "waited %s", now.Sub(start))
}

// No bytes for the stall window ends the wait, and the message says so.
func TestWaitFailsWhenNoBytesArriveForTheStallWindow(t *testing.T) {
	r, now := pullingRun(t, 0)
	r.in.O.ReadinessTimeout = 30 * time.Minute
	start := *now
	err := r.waitFor(t.Context(), wait{what: "Kubemoot", pods: []string{"kubemoot"}, ready: func(context.Context) (bool, error) { return false, nil }})
	expect(t, err != nil && strings.Contains(err.Error(), "No bytes arrived") && strings.Contains(err.Error(), "2 minutes"), "err = %v", err)
	expect(t, now.Sub(start) < 4*time.Minute, "stopped at %s, long before the readiness timeout", now.Sub(start))
}

// Without the counter (the stats cannot be read) the clock alone ends the wait, as before.
func TestWaitFallsBackToTheClockWithoutACounter(t *testing.T) {
	r, now := pullingRun(t, 0)
	r.kubectl = &deadlineRunner{} // answers "" for the stats: not JSON
	r.in.O.ReadinessTimeout = 3 * time.Minute
	start := *now
	err := r.waitFor(t.Context(), wait{what: "Kubemoot", pods: []string{"kubemoot"}, ready: func(context.Context) (bool, error) { return false, nil }})
	expect(t, err != nil && strings.Contains(err.Error(), "did not become ready within 3m0s"), "err = %v", err)
	expect(t, now.Sub(start) >= 3*time.Minute, "waited %s", now.Sub(start))
}

// The live line names what downloads and the bytes so far and the rate, never a share of an unknown size.
func TestLiveLineSaysBytesSoFarAndTheRate(t *testing.T) {
	r, now := pullingRun(t, 65<<20)
	for i := 0; i < 4; i++ {
		r.sample(t.Context())
		*now = now.Add(5 * time.Second)
	}
	line := r.podDetail(t.Context(), "kubemoot")
	expectContains(t, line, "downloading ollama/ollama:0.34.4", "so far", "13 MB/s")
	expectAbsent(t, line, "%", "(0 of")
	expect(t, rateWords(0) == "" && bytesWords(2254857830) == "2.1 GB", "words: %q %q", rateWords(0), bytesWords(2254857830))
}
