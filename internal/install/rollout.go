package install

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// blockingReasons are the waiting reasons of a container that waiting does not heal: the image cannot be had, or
// the container cannot be made or keeps crashing. A rollout that sees one ends at once and says which.
var blockingReasons = []string{reasonErrImagePull, reasonImagePullBackOff, "InvalidImageName", reasonCrashLoop, "CreateContainerConfigError"}

// The waiting reasons the install tells apart.
const (
	reasonErrImagePull     = "ErrImagePull"
	reasonImagePullBackOff = "ImagePullBackOff"
	reasonCrashLoop        = "CrashLoopBackOff"
)

// reasonUnschedulable is the reason a pod that no node can take gives.
const reasonUnschedulable = "Unschedulable"

// pullReasons are the blocking reasons that are about the image, for which the way out is registry access.
var pullReasons = []string{reasonErrImagePull, reasonImagePullBackOff, "InvalidImageName"}

// blockedPod is the error for the first pod of the namespaces that cannot make progress: a pod with a blocking
// reason or one no node can take. A pod that pulls its image, runs its init containers, or has started and waits for
// its probe is progressing, and gives nil.
func (r *run) blockedPod(ctx context.Context, namespaces []string) error {
	if r.cluster == nil {
		return nil
	}
	for _, ns := range namespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			continue
		}
		for i := range pods {
			if reason, image := blockReason(&pods[i]); reason != "" {
				return r.blockedError(ns, pods[i].GetName(), reason, image)
			}
		}
	}
	return nil
}

// blockReason is why a pod cannot start ("" when it can, or is done): its blocking waiting reason with the image,
// or Unschedulable.
func blockReason(pod *unstructured.Unstructured) (reason, image string) {
	if phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase"); phase == "Succeeded" || podReady(pod) {
		return "", ""
	}
	if waiting, img := waitingReason(pod); slices.Contains(blockingReasons, waiting) {
		return waiting, img
	}
	if scheduleFailure(pod) != "" {
		return reasonUnschedulable, ""
	}
	return "", ""
}

// blockedError names the pod and the reason, with what to do about it. An image that cannot be had is the same
// error as a pull that stays in back-off, with the pod and the reason added.
func (r *run) blockedError(ns, pod, reason, image string) error {
	name := ns + "/" + pod
	look := "Look closer with: kubectl --context " + r.target.Context + " describe pod " + pod + " -n " + ns
	switch {
	case slices.Contains(pullReasons, reason):
		return &pullStuck{host: imageHost(image), action: r.pullAction(image), pod: name, reason: reason}
	case reason == reasonUnschedulable:
		return stop(fmt.Sprintf("The pod %s cannot start: %s, the cluster has no room for it. Nothing was rolled back.", name, reason),
			"Give the cluster more memory or CPU. "+look)
	}
	return stop(fmt.Sprintf("The pod %s cannot start: %s. Nothing was rolled back.", name, reason), look)
}

// rollout waits for a workload to roll out, on the state of its pods. It keeps waiting while they progress (an
// image arriving, init containers running, a started container not yet Ready) and ends at once, naming the pod and
// the reason, on a pod that cannot start. --readiness-timeout bounds only the time without progress, a safety net.
// quiet leaves the live line to the step that paints it.
func (r *run) rollout(ctx context.Context, ns string, quiet bool, target ...string) error {
	w := podWatch{namespaces: []string{ns}, limit: r.in.O.readiness(), strict: true, quiet: quiet}
	return r.watched(ctx, w, func(ctx context.Context) error { return r.rolloutStatus(ctx, ns, target...) })
}

// progressDeadline is what kubectl says when the Deployment controller saw no progress for its own window (ten
// minutes by default): a long image pull is no failure, so it is asked again while the pods only pull.
const progressDeadline = "progress deadline"

// rolloutStatus runs `kubectl rollout status` with only the far safety net as its clock, and asks again when the
// Deployment's own progress window ran out while the pods are still pulling their images.
func (r *run) rolloutStatus(ctx context.Context, ns string, target ...string) error {
	args := append([]string{"rollout", "status"}, target...)
	args = append(args, "-n", ns, "--timeout="+outerTimeout)
	for {
		_, err := r.kubectl.Run(ctx, "", toolKubectl, args...)
		if err == nil || !strings.Contains(err.Error(), progressDeadline) || !r.onlyPulling(ctx, []string{ns}) {
			return err
		}
		r.in.D.Sleep(pollEvery)
	}
}
