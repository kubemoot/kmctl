package install

import (
	"context"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	gvrEvent          = schema.GroupVersionResource{Version: "v1", Resource: "events"}
	gvrEmbeddingModel = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "embeddingmodels"}
)

// detailEvery is how often the live detail of a wait is refreshed: it only paints the line, no step ends on it.
var detailEvery = 3 * time.Second

// podReady is true when the pod's Ready condition is True: the state, never a clock.
func podReady(pod *unstructured.Unstructured) bool {
	conds, _, _ := unstructured.NestedSlice(pod.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == condReady {
			return m["status"] == condTrue
		}
	}
	return false
}

// waitingReason is the waiting reason of the pod's containers (init containers first) and its image; a
// plain PodInitializing yields to a more telling reason.
func waitingReason(pod *unstructured.Unstructured) (reason, image string) {
	for _, key := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, _, _ := unstructured.NestedSlice(pod.Object, "status", key)
		for _, st := range statuses {
			m, _ := st.(map[string]any)
			r, _, _ := unstructured.NestedString(m, "state", "waiting", "reason")
			img, _, _ := unstructured.NestedString(m, "image")
			if r != "" && (reason == "" || reason == reasonPodInit) {
				reason, image = r, img
			}
		}
	}
	return reason, image
}

// latestWarning is the message of the newest Warning event of the pod, or "".
func latestWarning(events []unstructured.Unstructured, pod string) string {
	var msg, stamp string
	for i := range events {
		e := &events[i]
		if kind, _, _ := unstructured.NestedString(e.Object, "involvedObject", "name"); kind != pod {
			continue
		}
		if t, _, _ := unstructured.NestedString(e.Object, "type"); t != "Warning" {
			continue
		}
		last, _, _ := unstructured.NestedString(e.Object, "lastTimestamp")
		if last == "" {
			last = e.GetCreationTimestamp().UTC().Format(time.RFC3339)
		}
		m, _, _ := unstructured.NestedString(e.Object, "message")
		if strings.HasPrefix(m, "Error: ") && msg != "" {
			continue // "Error: ImagePullBackOff" repeats the reason; the message before it says why
		}
		if last >= stamp || strings.HasPrefix(msg, "Error: ") {
			stamp = last
			msg = m
		}
	}
	return msg
}

// scheduleFailure is the reason of a PodScheduled condition that is False ("Unschedulable"), or "".
func scheduleFailure(pod *unstructured.Unstructured) string {
	conds, _, _ := unstructured.NestedSlice(pod.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "PodScheduled" && m["status"] == "False" {
			reason, _ := m["reason"].(string)
			return reason
		}
	}
	return ""
}

// withDetail runs fn while the live detail of the pods in namespaces is shown on the step, refreshed every
// few seconds. fn ends on its own state; the deadline here counts only time without download progress (limit; 0 is
// none), and a stall of the download, or a failed background download, ends it early.
func (r *run) withDetail(ctx context.Context, namespaces []string, limit time.Duration, fn func(context.Context) error) error {
	return r.watched(ctx, podWatch{namespaces: namespaces, limit: limit}, fn)
}

// podWatch is how a wait on pods is watched: the namespaces, the limit on time without download progress, and two
// switches. strict ends the wait at once on a pod that cannot start (a bad image, a crash loop, no room); quiet
// leaves the live line to another wait that paints it.
type podWatch struct {
	namespaces    []string
	limit         time.Duration
	strict, quiet bool
	selector      map[string]string // labels of the pods the wait is for (nil: every pod of the namespaces)
}

// watchState is what a watch remembers between its looks: the deadline, the grace of back-off pulls, and the
// milestones of the containers seen so far.
type watchState struct {
	since    map[string]time.Time
	deadline time.Time
	seen     map[string]bool // the milestones seen so far
	looked   bool            // the first look is done
}

// watched is withDetail with its switches.
func (r *run) watched(ctx context.Context, w podWatch, fn func(context.Context) error) error {
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	stopped := make(chan struct{})
	var stuck error
	go func() {
		defer close(stopped)
		tick := time.NewTicker(detailEvery)
		defer tick.Stop()
		st := &watchState{since: map[string]time.Time{}, seen: map[string]bool{}, deadline: r.in.D.Now().Add(w.limit)}
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if stuck = r.detailTick(inner, w, st); stuck != nil {
					cancel()
					return
				}
			}
		}
	}()
	err := fn(inner)
	close(done)
	<-stopped
	if !w.quiet {
		r.in.UI.Detail("")
	}
	if stuck != nil {
		return stuck
	}
	return err
}

// detailTick is one look of a watch: progress first (bytes at the nodes, or a container that moved on), then what
// ends the wait.
func (r *run) detailTick(ctx context.Context, w podWatch, st *watchState) error {
	var err error
	if st.deadline, err = r.downloadProgress(ctx, w.namespaces, w.selector, st.deadline, w.limit); err != nil {
		return err
	}
	r.noteStatus(ctx, w, st)
	if w.strict {
		if err := r.blockedPod(ctx, w); err != nil {
			return err
		}
	}
	if !w.quiet {
		r.in.UI.Detail(r.liveDetail(ctx, w.namespaces...))
	}
	if err := r.checkPullStuck(ctx, w.namespaces, st.since); err != nil {
		return err
	}
	if err := r.backgroundFailed(); err != nil {
		return err
	}
	if w.limit > 0 && !r.in.D.Now().Before(st.deadline) {
		return fmt.Errorf("did not become ready within %s without progress (--readiness-timeout, a safety net)", w.limit)
	}
	return nil
}

// noteStatus counts a forward move of the watched pods' containers as progress, with or without a byte counter: the
// deadline moves out. Only a milestone not seen before counts (an init container completed, a container newly running
// or Ready): restarts, exit codes, a Ready that drops and returns and a pod made again add none, so a pod that loops
// without getting anywhere cannot hold the wait open. A pod that waits unchanged (a volume or Secret that is not
// there) is none either.
func (r *run) noteStatus(ctx context.Context, w podWatch, st *watchState) {
	moved := false
	for m := range r.statusMilestones(ctx, w) {
		if !st.seen[m] {
			st.seen[m] = true
			moved = moved || st.looked
		}
	}
	st.looked = true // the first look is the baseline: what is already so is no progress
	if moved && w.limit > 0 {
		st.deadline = r.in.D.Now().Add(w.limit)
	}
}

// helmNamespace is the namespace a helm command acts on, from its arguments ("" when none).
func helmNamespace(args []string) string {
	for i, a := range args {
		if (a == flagNamespace || a == "-n") && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
