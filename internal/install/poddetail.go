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
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	stopped := make(chan struct{})
	var stuck error
	go func() {
		defer close(stopped)
		tick := time.NewTicker(detailEvery)
		defer tick.Stop()
		since := map[string]time.Time{}
		deadline := r.in.D.Now().Add(limit)
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if stuck = r.detailTick(inner, namespaces, since, &deadline, limit); stuck != nil {
					cancel()
					return
				}
			}
		}
	}()
	err := fn(inner)
	close(done)
	<-stopped
	r.in.UI.Detail("")
	if stuck != nil {
		return stuck
	}
	return err
}

// detailTick is one look of withDetail: the progress of the downloads first, then the line, then what ends the wait.
func (r *run) detailTick(ctx context.Context, namespaces []string, since map[string]time.Time, deadline *time.Time, limit time.Duration) error {
	var err error
	if *deadline, err = r.downloadProgress(ctx, namespaces, *deadline, limit); err != nil {
		return err
	}
	r.in.UI.Detail(r.liveDetail(ctx, namespaces...))
	if err := r.checkPullStuck(ctx, namespaces, since); err != nil {
		return err
	}
	if err := r.backgroundFailed(); err != nil {
		return err
	}
	if limit > 0 && !r.in.D.Now().Before(*deadline) {
		return fmt.Errorf("did not become ready within %s without download progress", limit)
	}
	return nil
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
