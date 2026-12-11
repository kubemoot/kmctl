package install

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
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

// missingSecretRe finds the Secret a FailedMount event says is not there.
var missingSecretRe = regexp.MustCompile(`secret "([^"]+)" not found`)

// podProblem is a pod of the install that is not Ready, with what keeps it so.
type podProblem struct {
	ns, name, display string
	reason            string // what the pod waits on, "" when nothing telling shows
	pulling           bool   // the reason is an image that is not there yet
	image             string
	age               time.Duration
}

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

// podDisplayName is the name of what the pod belongs to (a Deployment's pod without its hash), else its own.
func podDisplayName(pod *unstructured.Unstructured) string {
	owners := pod.GetOwnerReferences()
	if len(owners) == 0 {
		return pod.GetName()
	}
	name := owners[0].Name
	if owners[0].Kind == "ReplicaSet" {
		if i := strings.LastIndex(name, "-"); i > 0 {
			name = name[:i]
		}
	}
	return name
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
		if last >= stamp {
			stamp = last
			msg, _, _ = unstructured.NestedString(e.Object, "message")
		}
	}
	return msg
}

// problemOf says why a pod that is not Ready is not: a missing Secret its volume needs, an image that is
// not there, a crash loop, or a node it cannot be placed on.
func problemOf(pod *unstructured.Unstructured, events []unstructured.Unstructured) (reason string, pulling bool, image string) {
	waiting, image := waitingReason(pod)
	if m := missingSecretRe.FindStringSubmatch(latestWarning(events, pod.GetName())); m != nil && waiting != "CrashLoopBackOff" {
		return "missing Secret " + m[1], false, image
	}
	switch waiting {
	case "ErrImagePull", "ImagePullBackOff":
		return waiting, true, image
	case "ContainerCreating", reasonPodInit:
		return "pulling " + image, true, image
	case "CrashLoopBackOff", "CreateContainerConfigError":
		return waiting, false, image
	}
	if phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase"); phase == "Pending" {
		if cond := scheduleFailure(pod); cond != "" {
			return cond, false, image
		}
	}
	return "", false, image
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

// notReady lists the pods of the namespaces that are not Ready (a finished pod is not waited for), each with
// its problem.
func (r *run) notReady(ctx context.Context, namespaces ...string) (problems []podProblem, total int) {
	if r.cluster == nil {
		return nil, 0
	}
	for _, ns := range namespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			continue
		}
		events, _ := r.cluster.List(ctx, gvrEvent, ns)
		for i := range pods {
			if phase, _, _ := unstructured.NestedString(pods[i].Object, "status", "phase"); phase == "Succeeded" {
				continue // a finished pod is not waited for
			}
			total++
			if podReady(&pods[i]) {
				continue
			}
			p := podProblem{ns: ns, name: pods[i].GetName(), display: podDisplayName(&pods[i]), age: r.in.D.Now().Sub(pods[i].GetCreationTimestamp().Time)}
			p.reason, p.pulling, p.image = problemOf(&pods[i], events)
			problems = append(problems, p)
		}
	}
	return problems, total
}

// podDetail is the live line of a wait: "4 of 6 pods ready; waiting on kubemoot-operator-dashboard (missing
// Secret nats.k.observer)". It is empty when there is nothing to say.
func (r *run) podDetail(ctx context.Context, namespaces ...string) string {
	problems, total := r.notReady(ctx, namespaces...)
	if len(problems) == 0 {
		return r.crDetail(ctx, namespaces...)
	}
	first := problems[0]
	for _, p := range problems {
		if p.reason != "" {
			first = p
			break
		}
	}
	text := fmt.Sprintf("%d of %d pods ready; waiting on %s", total-len(problems), total, first.display)
	if first.reason != "" {
		text += " (" + first.reason + ")"
	}
	if more := len(problems) - 1; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

// notReadyNote lists each pod not Ready with its reason, for a wait that ran out of time. Pods that are only
// still pulling are named by pullingNote.
func (r *run) notReadyNote(ctx context.Context) string {
	problems, _ := r.notReady(ctx, installNamespaces...)
	var lines []string
	for _, p := range problems {
		if p.reason != "" && !p.pulling {
			lines = append(lines, fmt.Sprintf("pod %s/%s is not ready: %s", p.ns, p.name, p.reason))
		}
	}
	note := r.pullingNote(ctx)
	if len(lines) > 0 {
		note += " " + strings.Join(lines, "; ") + "."
	}
	return note
}

// withDetail runs fn while the live detail of the pods in namespaces is shown on the step, refreshed every
// few seconds. The detail is for the eye: fn ends on its own state.
func (r *run) withDetail(ctx context.Context, namespaces []string, fn func() error) error {
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(detailEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				r.in.UI.Detail(r.podDetail(ctx, namespaces...))
			}
		}
	}()
	err := fn()
	close(done)
	<-stopped
	r.in.UI.Detail("")
	return err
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

// crDetail names the custom resources of the release whose Ready condition is False and why, for the time when
// every pod is ready and the wait still goes on: "waiting on EmbeddingModel nomic-embed: NoServer".
func (r *run) crDetail(ctx context.Context, namespaces ...string) string {
	if r.cluster == nil {
		return ""
	}
	for _, ns := range namespaces {
		objs, err := r.cluster.List(ctx, gvrEmbeddingModel, ns)
		if err != nil {
			continue
		}
		for i := range objs {
			conds, _, _ := unstructured.NestedSlice(objs[i].Object, "status", "conditions")
			for _, c := range conds {
				if m, ok := c.(map[string]any); ok && m["type"] == condReady && m["status"] == "False" {
					reason, _ := m["reason"].(string)
					return fmt.Sprintf("waiting on EmbeddingModel %s: %s", objs[i].GetName(), cmp.Or(reason, "not ready"))
				}
			}
		}
	}
	return ""
}
