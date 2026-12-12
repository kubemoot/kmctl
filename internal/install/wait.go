package install

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Defaults of the timeouts. None is hardcoded elsewhere: each is a flag, and each is a safety net, since
// every wait ends on the state it waits for, not on the clock.
const (
	DefaultReadinessTimeout = 45 * time.Minute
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
	pulls := map[string]time.Time{}
	for {
		ok, err := w.ready(ctx)
		if err == nil {
			seen = true
		}
		if err == nil && ok {
			return nil
		}
		r.reportProgress(ctx, w)
		var stop error
		if deadline, stop = r.endsWait(ctx, w, pulls, deadline); stop != nil {
			return stop
		}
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

// endsWait is what ends a wait early: an image that cannot be downloaded, a failed background download, or a download
// that stopped. It also moves the deadline out while a download progresses.
func (r *run) endsWait(ctx context.Context, w wait, pulls map[string]time.Time, deadline time.Time) (time.Time, error) {
	if stuck := r.pullStopsWait(ctx, w, pulls); stuck != nil {
		return deadline, stuck
	}
	if err := r.backgroundFailed(); err != nil {
		return deadline, err
	}
	return r.downloadProgress(ctx, w.pods, nil, deadline, w.timeout)
}

// pullStopsWait is the error that ends a wait whose pod cannot download its image, for a wait that asks for it.
func (r *run) pullStopsWait(ctx context.Context, w wait, seen map[string]time.Time) error {
	if len(w.pods) == 0 {
		return nil
	}
	if err := r.checkPullStuck(ctx, w.pods, seen); err != nil {
		return err
	}
	return nil
}

// reportProgress shows the progress bar of a wait that measures one.
func (r *run) reportProgress(ctx context.Context, w wait) {
	if len(w.pods) > 0 {
		r.in.UI.Detail(r.liveDetail(ctx, w.pods...))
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
	return fmt.Errorf("%s Raise the wait with %s if the machine is slow. To look closer: %s. The cluster is left as it is, for you to inspect; %s uninstall --context %s removes it",
		problem, w.flag, w.look, r.in.D.Self(), r.target.Context)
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
