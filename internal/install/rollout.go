package install

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// blockedPod is the error for the first pod of the watched workload that cannot make progress, by the same
// classification the timeout report uses: a container that crashes or cannot be configured, a pod no node can take,
// an image name that is invalid. An image that cannot be downloaded otherwise goes through checkPullStuck, which
// gives a registry being fixed its grace. A pod that pulls its image, runs its init containers, or has started and
// waits for its probe is progressing, and gives nil.
func (r *run) blockedPod(ctx context.Context, w podWatch) error {
	if r.cluster == nil {
		return nil
	}
	for _, ns := range w.namespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			r.in.debugf("the pods of %s cannot be listed: %v", ns, err)
			continue
		}
		events, _ := r.cluster.List(ctx, gvrEvent, ns)
		for i := range pods {
			if !w.owns(&pods[i]) || podDone(&pods[i]) {
				continue
			}
			if err := r.blockedBy(&pods[i], events); err != nil {
				return err
			}
		}
	}
	return nil
}

// podDone is true for a pod that is finished, Ready or going away: none of them is waited for.
func podDone(pod *unstructured.Unstructured) bool {
	phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
	return phase == "Succeeded" || pod.GetDeletionTimestamp() != nil || podReady(pod)
}

// owns is true when the pod carries every label of the watch's selector (a watch with none owns every pod).
func (w podWatch) owns(pod *unstructured.Unstructured) bool {
	labels := pod.GetLabels()
	for k, v := range w.selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// blockedBy is the error for one pod that is not Ready, nil when it can still become Ready.
func (r *run) blockedBy(pod *unstructured.Unstructured, events []unstructured.Unstructured) error {
	kind, image, detail := classify(pod, events)
	name := pod.GetNamespace() + "/" + pod.GetName()
	look := "Look closer with: kubectl --context " + r.target.Context + " describe pod " + pod.GetName() + " -n " + pod.GetNamespace()
	switch kind {
	case probCrash:
		return stop(fmt.Sprintf("The pod %s cannot start: %s. Nothing was rolled back.", name, detail), look)
	case probNoRoom:
		return stop(fmt.Sprintf("The pod %s cannot start: %s, the cluster has no room for it. Nothing was rolled back.", name, scheduleFailure(pod)),
			"Give the cluster more memory or CPU. "+look)
	case probPullFail:
		if waiting, _ := waitingReason(pod); waiting == reasonInvalidImage {
			return &pullStuck{host: imageHost(image), action: r.pullAction(image), pod: name, reason: waiting}
		}
	}
	return nil
}

// podPrint is the state of a pod's containers as one string: each container's state, restarts, readiness and start,
// init containers first. It changes when a container moves on (an init container completes, a container starts,
// restarts or becomes Ready) and stays the same while a pod waits (ContainerCreating for a volume that is not there).
func podPrint(pod *unstructured.Unstructured) string {
	var b strings.Builder
	b.WriteString(pod.GetName())
	for _, key := range []string{"initContainerStatuses", "containerStatuses"} {
		statuses, _, _ := unstructured.NestedSlice(pod.Object, "status", key)
		for _, st := range statuses {
			m, _ := st.(map[string]any)
			state, _ := m["state"].(map[string]any)
			fmt.Fprintf(&b, "|%v:%s:%v:%v:%v", m["name"], stateWords(state), m["restartCount"], m["ready"], m["started"])
		}
	}
	return b.String()
}

// stateWords is a container state as words without a clock: waiting with its reason, running, terminated with its
// exit code.
func stateWords(state map[string]any) string {
	for _, kind := range []string{"waiting", "running", "terminated"} {
		if m, ok := state[kind].(map[string]any); ok {
			return fmt.Sprintf("%s/%v/%v", kind, m["reason"], m["exitCode"])
		}
	}
	return ""
}

// statusPrint is the podPrint of the watched workload's pods, in name order; "" when there are none.
func (r *run) statusPrint(ctx context.Context, w podWatch) string {
	if r.cluster == nil {
		return ""
	}
	var prints []string
	for _, ns := range w.namespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			continue
		}
		for i := range pods {
			if w.owns(&pods[i]) && !podDone(&pods[i]) {
				prints = append(prints, podPrint(&pods[i]))
			}
		}
	}
	sort.Strings(prints)
	return strings.Join(prints, "\n")
}

// rollout waits for a workload to roll out, on the state of its pods (those with the labels of selector). It keeps
// waiting while they progress (an image arriving, a container moving on, init containers running, a started container
// not yet Ready) and ends at once, naming the pod and the reason, on a pod that cannot start. --readiness-timeout
// bounds only the time without progress, a safety net. quiet leaves the live line to the step that paints it.
func (r *run) rollout(ctx context.Context, ns string, quiet bool, selector map[string]string, target ...string) error {
	w := podWatch{namespaces: []string{ns}, limit: r.in.O.readiness(), strict: true, quiet: quiet, selector: selector}
	return r.watched(ctx, w, func(ctx context.Context) error { return r.rolloutStatus(ctx, ns, target...) })
}

// progressDeadline is what kubectl says when the Deployment controller saw no progress for its own window (ten
// minutes by default): a long image pull is no failure, so it is asked again while the pods only pull.
const progressDeadline = "progress deadline"

// rolloutStatus runs `kubectl rollout status` with only the far safety net as its clock, and asks again when the
// Deployment's own progress window ran out while the pods are still pulling their images. It ends with the context.
func (r *run) rolloutStatus(ctx context.Context, ns string, target ...string) error {
	args := append([]string{"rollout", "status"}, target...)
	args = append(args, "-n", ns, "--timeout="+outerTimeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := r.kubectl.Run(ctx, "", toolKubectl, args...)
		if err == nil || !strings.Contains(err.Error(), progressDeadline) || !r.onlyPulling(ctx, []string{ns}) {
			return err
		}
		if err := r.sleepOrDone(ctx, pollEvery); err != nil {
			return err
		}
	}
}

// sleepOrDone sleeps (on the install's clock) and returns early with the context's error when it ends.
func (r *run) sleepOrDone(ctx context.Context, d time.Duration) error {
	slept := make(chan struct{})
	go func() {
		r.in.D.Sleep(d)
		close(slept)
	}()
	select {
	case <-slept:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
