package install

import (
	"context"
	"fmt"
	"time"
)

// The chart's cleanup hook (a pre-delete Job, templates/uninstall-cleanup.yaml of the operator chart) deletes every
// kubemoot.ai object while the operator still runs. Its pod has this component label, and so do the hook's
// ServiceAccount, ClusterRole and ClusterRoleBinding.
const (
	hookComponentLabel = "app.kubernetes.io/component"
	hookComponent      = "uninstall-cleanup"
	hookSelector       = hookComponentLabel + "=" + hookComponent
	flagLabel          = "-l"
	flagNoHooks        = "--no-hooks"
	instanceLabel      = "app.kubernetes.io/instance"
)

// hookLookEvery is how often the hook's pod is looked at while helm waits for the hook. It is the pace of looking, not a
// limit: the wait ends on the hook's state.
var hookLookEvery = 2 * time.Second

// hookPull is a hook pod whose image cannot be pulled.
type hookPull struct {
	pod, image, why string
}

// hookPullFailure looks at the cleanup hook's pod: it reports one in ImagePullBackOff, which is the kubelet giving up
// for now on an image it cannot pull. ErrImagePull is a first try that may still recover, so it is waited on. A pod that
// is starting, running, finished or gone is not a failure.
func (u *Uninstaller) hookPullFailure(ctx context.Context) (hookPull, bool) {
	if u.cluster == nil {
		return hookPull{}, false
	}
	pods, err := u.cluster.List(ctx, gvrPod, operatorNS)
	if err != nil {
		return hookPull{}, false
	}
	scope := podWatch{selector: map[string]string{hookComponentLabel: hookComponent}}
	for i := range pods {
		reason, image := waitingReason(&pods[i])
		if !scope.owns(&pods[i]) || reason != reasonImagePullBackOff {
			continue
		}
		events, _ := u.cluster.List(ctx, gvrEvent, operatorNS)
		why := latestWarning(events, pods[i].GetName())
		return hookPull{pod: pods[i].GetName(), image: image, why: cmpOr(why, reason)}, true
	}
	return hookPull{}, false
}

// uninstallRelease removes one Helm release. The operator release carries the cleanup hook: its objects are deleted first,
// and helm is watched while it waits for the hook, by the state of the hook's pod.
func (u *Uninstaller) uninstallRelease(ctx context.Context, r Runner, a []string, wait string) error {
	name, ns := a[0], a[1]
	if !releaseExists(ctx, r, name, ns) {
		return nil // already gone
	}
	if name != operatorRelease {
		_, err := r.Run(ctx, "", toolHelm, "uninstall", name, "-n", ns, flagWait, flagTimeout, wait)
		return err
	}
	if err := deleteKubemootObjects(ctx, r); err != nil {
		return err
	}
	return u.uninstallWatched(ctx, r, name, ns, wait)
}

// uninstallWatched runs helm uninstall and, while it waits for the cleanup hook, looks at the hook's pod. When the pod
// cannot pull its image the hook can never finish: it says so, ends helm's wait, and finishes the removal itself.
func (u *Uninstaller) uninstallWatched(ctx context.Context, r Runner, name, ns, wait string) error {
	helmCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := r.Run(helmCtx, "", toolHelm, "uninstall", name, "-n", ns, flagWait, flagTimeout, wait)
		done <- err
	}()
	tick := time.NewTicker(hookLookEvery)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			stop()
			<-done
			return ctx.Err()
		case <-tick.C:
			pull, stuck := u.hookPullFailure(ctx)
			if !stuck {
				continue
			}
			stop()
			<-done
			return u.finishWithoutHook(ctx, r, name, ns, wait, pull)
		}
	}
}

// finishWithoutHook says the hook cannot run, deletes what it would have deleted (every kubemoot.ai object, with the
// operator still there) and the hook's own leftovers, and removes the release without hooks.
func (u *Uninstaller) finishWithoutHook(ctx context.Context, r Runner, name, ns, wait string, pull hookPull) error {
	u.hookNote = hookPullNote(pull)
	u.UI.Detail("the cleanup hook cannot pull " + pull.image + "; removing what it would remove")
	if err := deleteKubemootObjects(ctx, r); err != nil {
		return err
	}
	if err := kubectl(ctx, r, wordDelete, "job,serviceaccount", flagLabel, hookSelector, "-n", ns, flagIgnoreNotFound); err != nil {
		return err
	}
	if err := kubectl(ctx, r, wordDelete, "clusterrolebinding,clusterrole", flagLabel, hookSelector+","+instanceLabel+"="+name, flagIgnoreNotFound); err != nil {
		return err
	}
	_, err := r.Run(ctx, "", toolHelm, "uninstall", name, "-n", ns, flagNoHooks, flagWait, flagTimeout, wait)
	return err
}

// hookPullNote is what the uninstall says about a hook that could not pull its image.
func hookPullNote(p hookPull) string {
	return fmt.Sprintf("The chart's cleanup hook (pod %s) cannot pull its image %s (%s). kubectl kmoot deleted the Kubemoot objects "+
		"the hook would delete, removed the hook's leftovers, and uninstalled the release without hooks. A plain helm uninstall "+
		"would have waited on the hook.", p.pod, cmpOr(p.image, "(unknown)"), p.why)
}
