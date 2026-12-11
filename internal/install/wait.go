package install

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Defaults of the timeouts. None is hardcoded elsewhere: each is a flag, and each is a safety net, since
// every wait ends on the state it waits for, not on the clock.
const (
	DefaultReadinessTimeout = 5 * time.Minute
	DefaultAskTimeout       = 15 * time.Minute
	pollEvery               = 5 * time.Second
)

// wait is one thing the install waits to become ready.
type wait struct {
	what    string // in plain words: "the model server"
	look    string // the command that looks closer, with the real names
	timeout time.Duration
	flag    string // the flag that raises the timeout
	ready   func(context.Context) (bool, error)
	measure func(context.Context) (Measure, bool) // optional: progress for the bar
	pods    []string                              // optional: the namespaces whose pods give the live detail
}

// waitFor polls until the state holds. A timeout says in plain words what did not become ready (or never
// appeared), names the flag that raises it, gives the command to look closer, and says the cluster is left
// as it is.
func (r *run) waitFor(ctx context.Context, w wait) error {
	if w.timeout <= 0 {
		w.timeout = r.in.O.readiness()
		w.flag = "--readiness-timeout"
	}
	deadline := r.in.D.Now().Add(w.timeout)
	seen := false
	for {
		ok, err := w.ready(ctx)
		if err == nil {
			seen = true
		}
		if err == nil && ok {
			return nil
		}
		r.reportProgress(ctx, w)
		if r.in.D.Now().After(deadline) {
			return r.timedOut(ctx, w, seen, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		r.in.D.Sleep(pollEvery)
	}
}

// reportProgress shows the progress bar of a wait that measures one.
func (r *run) reportProgress(ctx context.Context, w wait) {
	if len(w.pods) > 0 {
		r.in.UI.Detail(r.podDetail(ctx, w.pods...))
	}
	if w.measure == nil {
		return
	}
	if m, has := w.measure(ctx); has {
		r.in.UI.Report(m)
	}
}

// timedOut is the refusal at the deadline.
func (r *run) timedOut(ctx context.Context, w wait, seen bool, last error) error {
	problem := fmt.Sprintf("%s did not become ready within %s.", w.what, w.timeout)
	if !seen {
		problem = fmt.Sprintf("%s did not appear within %s.", w.what, w.timeout)
		if last != nil {
			problem += " The last answer was: " + last.Error() + "."
		}
	}
	problem += r.notReadyNote(ctx)
	return fmt.Errorf("%s Raise the wait with %s if the machine is slow. To look closer: %s. The cluster is left as it is, for you to inspect; kmctl uninstall --context %s removes it",
		problem, w.flag, w.look, r.target.Context)
}

// podsReady counts the pods of a namespace that are Ready.
func (r *run) podsReady(ctx context.Context, ns string) (Measure, bool) {
	pods, err := r.cluster.List(ctx, gvrPod, ns)
	if err != nil || len(pods) == 0 {
		return Measure{}, false
	}
	ready := 0
	for i := range pods {
		conds, _, _ := unstructured.NestedSlice(pods[i].Object, "status", "conditions")
		for _, c := range conds {
			if m, ok := c.(map[string]any); ok && m["type"] == condReady && m["status"] == condTrue {
				ready++
			}
		}
	}
	return Measure{Done: int64(ready), Total: int64(len(pods)), Noun: "pods ready"}, true
}

// modelPull is how much of the model the server has downloaded, from the status the operator keeps.
func (r *run) modelPull(ctx context.Context) (Measure, bool) {
	models, err := r.cluster.List(ctx, gvrModel, operatorNS)
	if err != nil {
		return Measure{}, false
	}
	for i := range models {
		done, _, _ := unstructured.NestedInt64(models[i].Object, "status", "pull", "completedBytes")
		total, _, _ := unstructured.NestedInt64(models[i].Object, "status", "pull", "totalBytes")
		if total > 0 {
			return Measure{Done: done, Total: total, Bytes: true}, true
		}
	}
	return Measure{}, false
}

// installNamespaces are the namespaces whose pods the install waits on.
var installNamespaces = []string{operatorNS, natsNS, cnpgNS, ollamaNS, crewNamespace}

// pullingStates are the waiting reasons of a container whose image is not there yet.
var pullingStates = []string{"ErrImagePull", "ImagePullBackOff", "ContainerCreating", reasonPodInit}

// pullingNote names each pod of the install that is still pulling its image and for how long, read from the
// pods' status, and says a slow network and --readiness-timeout are the usual cause. It is empty when no pod
// is pulling, and it reads nothing it cannot (a cluster error gives no note).
func (r *run) pullingNote(ctx context.Context) string {
	if r.cluster == nil {
		return ""
	}
	var found []string
	for _, ns := range installNamespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			continue
		}
		for i := range pods {
			if image, ok := pullingImage(&pods[i]); ok {
				age := r.in.D.Now().Sub(pods[i].GetCreationTimestamp().Time)
				found = append(found, fmt.Sprintf("pod %s/%s is still pulling %s after %s", ns, pods[i].GetName(), image, clock(age)))
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	return " " + strings.Join(found, "; ") + ". A slow network is the usual cause: raise --readiness-timeout."
}

// pullingImage is the image of a pending pod's container that waits for it, and whether there is one.
func pullingImage(pod *unstructured.Unstructured) (string, bool) {
	if phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase"); phase != "Pending" {
		return "", false
	}
	for _, key := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, _, _ := unstructured.NestedSlice(pod.Object, "status", key)
		for _, st := range statuses {
			m, _ := st.(map[string]any)
			reason, _, _ := unstructured.NestedString(m, "state", "waiting", "reason")
			if slices.Contains(pullingStates, reason) {
				image, _, _ := unstructured.NestedString(m, "image")
				return image, true
			}
		}
	}
	return "", false
}
