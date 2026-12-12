package install

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// stallWindow is how long no bytes may arrive at the nodes, while images are the only thing a wait is for, before
// the wait gives up: a slow download goes on for as long as it progresses, and the readiness timeout counts only
// time without progress.
var stallWindow = 2 * time.Minute

// rxSample is the bytes the nodes had received at a moment.
type rxSample struct {
	at    time.Time
	bytes int64
}

// rxWatch follows the bytes the cluster's nodes have received, the one state signal of a download in progress that
// every cluster offers (the kubelet's stats summary).
type rxWatch struct {
	mu      sync.Mutex
	base    rxSample   // the first reading: "so far" counts from here
	last    rxSample   // the newest reading
	grew    time.Time  // when the count last rose
	samples []rxSample // the recent readings, for the rate
	off     bool       // the stats cannot be read on this cluster: waits fall back to the clock alone
}

// observe records a reading and says whether the count rose since the last one.
func (w *rxWatch) observe(at time.Time, bytes int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.base.at.IsZero() {
		w.base, w.grew = rxSample{at, bytes}, at
	}
	rose := bytes > w.last.bytes && !w.last.at.IsZero()
	if rose {
		w.grew = at
	}
	w.last = rxSample{at, bytes}
	w.samples = append(w.samples, w.last)
	if len(w.samples) > 8 {
		w.samples = w.samples[1:]
	}
	return rose
}

// stalledFor is how long the count has not risen, as of the newest reading.
func (w *rxWatch) stalledFor() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last.at.IsZero() {
		return 0
	}
	return w.last.at.Sub(w.grew)
}

// soFar is the bytes received since the first reading, and the rate over the recent readings (0 when unknown).
func (w *rxWatch) soFar() (bytes int64, perSecond float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last.at.IsZero() {
		return 0, 0
	}
	bytes = w.last.bytes - w.base.bytes
	if len(w.samples) >= 2 {
		first := w.samples[0]
		if dt := w.last.at.Sub(first.at).Seconds(); dt > 0 {
			perSecond = float64(w.last.bytes-first.bytes) / dt
		}
	}
	return bytes, perSecond
}

// watch is the run's byte counter, made on first use.
func (r *run) watch() *rxWatch {
	if r.rx == nil {
		r.rx = &rxWatch{}
	}
	return r.rx
}

// nodeRxBytes is the bytes received by every node, from the kubelet stats summary the API server proxies.
func (r *run) nodeRxBytes(ctx context.Context) (int64, bool) {
	if r.cluster == nil || r.kubectl == nil {
		return 0, false
	}
	nodes, err := r.cluster.Nodes(ctx)
	if err != nil || len(nodes) == 0 {
		return 0, false
	}
	var total int64
	for _, n := range nodes {
		out, err := r.kubectl.Run(ctx, "", toolKubectl, "get", "--raw", "/api/v1/nodes/"+n.Name+"/proxy/stats/summary")
		if err != nil {
			return 0, false
		}
		var s struct {
			Node struct {
				Network struct {
					RxBytes *int64 `json:"rxBytes"`
				} `json:"network"`
			} `json:"node"`
		}
		if json.Unmarshal([]byte(out), &s) != nil || s.Node.Network.RxBytes == nil {
			return 0, false
		}
		total += *s.Node.Network.RxBytes
	}
	return total, true
}

// sample reads the counter into the watch; false when the cluster does not give it.
func (r *run) sample(ctx context.Context) bool {
	w := r.watch()
	w.mu.Lock()
	off := w.off
	w.mu.Unlock()
	if off {
		return false
	}
	bytes, ok := r.nodeRxBytes(ctx)
	if !ok {
		w.mu.Lock()
		w.off = true
		w.mu.Unlock()
		return false
	}
	w.observe(r.in.D.Now(), bytes)
	return true
}

// onlyPulling is true when the pods of the namespaces (those with the labels of selector, when it has any) are not ready only because their images are still arriving.
func (r *run) onlyPulling(ctx context.Context, namespaces []string, selector map[string]string) bool {
	problems, _ := r.notReadyIn(ctx, selector, namespaces...)
	if len(problems) == 0 {
		return false
	}
	for _, p := range problems {
		if p.kind != probPulling {
			return false
		}
	}
	return true
}

// downloadProgress is the one rule of a wait on pods: while the only thing they wait for is images, and bytes keep
// arriving, the deadline moves out (it counts time without progress); when no bytes arrive for the stall window it
// ends the wait with that said. Anything else, and a cluster that gives no counter, leaves the deadline as it is.
func (r *run) downloadProgress(ctx context.Context, namespaces []string, selector map[string]string, deadline time.Time, limit time.Duration) (time.Time, error) {
	if len(namespaces) == 0 || !r.onlyPulling(ctx, namespaces, selector) || !r.sample(ctx) {
		return deadline, nil
	}
	w := r.watch()
	if stalled := w.stalledFor(); stalled >= stallWindow {
		return deadline, stop(fmt.Sprintf("No bytes arrived at the cluster's nodes for %s while %s images were downloading. Nothing was rolled back.",
			minutesWords(stalled), subjectOf(namespaces)), "Check your network and the registry, then run the install again.")
	}
	return r.in.D.Now().Add(limit), nil
}

// minutesWords is a duration in whole minutes ("2 minutes"), at least one.
func minutesWords(d time.Duration) string {
	return plural(max(1, int(math.Floor(d.Minutes()))), "minute")
}

// bytesWords is "2.1 GB" or "480 MB".
func bytesWords(n int64) string { return sizeWords(float64(n) / (1 << 30)) }

// rateWords is "13 MB/s", or "" when the rate is not known.
func rateWords(perSecond float64) string {
	if perSecond < 1<<20/10 {
		return ""
	}
	return fmt.Sprintf("%.0f MB/s", perSecond/(1<<20))
}

// pullingWords is the live line of images arriving: what is downloading, and the bytes so far and the rate. The
// bytes are the nodes' totals, so it says "so far", never a share of a size nobody knows.
func (r *run) pullingWords(problems []podProblem) string {
	var names []string
	for _, p := range problems {
		if p.kind == probPulling {
			if n := shortImage(p.image); n != "" && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	// the byte counter is the nodes' total: with another download running (the model server's), it belongs to no
	// one image, so no image is named
	text := "downloading " + strings.Join(names, " and ")
	if len(names) == 0 || r.backgroundRunning() {
		text = "downloading images"
	}
	if count := r.receivedWords(); count != "" {
		return text + " " + count
	}
	return text
}

// shortImage is an image's name as the person reads it, repository:tag: no registry host, no digest.
func shortImage(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if host := imageHost(image); host != "the registry" {
		image = strings.TrimPrefix(image, host+"/")
	}
	return image
}

// outerTimeout is the timeout given to helm and kubectl on a wait that withDetail watches: the clock is not the
// limit there (time without download progress is), so theirs is only a far safety net.
const outerTimeout = "6h"

// withoutClock is helm's arguments with its --timeout moved out to the far safety net.
func withoutClock(args []string) []string {
	out := append([]string(nil), args...)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == "--timeout" {
			out[i+1] = outerTimeout
		}
	}
	return out
}

// receivedWords is "(this machine has received 2.1 GB so far, 13 MB/s)" once bytes were seen, else "".
func (r *run) receivedWords() string {
	if r.rx == nil {
		return ""
	}
	bytes, rate := r.rx.soFar()
	if bytes <= 0 {
		return ""
	}
	count := "this machine has received " + bytesWords(bytes) + " so far"
	if rw := rateWords(rate); rw != "" {
		count += ", " + rw
	}
	return "(" + count + ")"
}
