package install

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	hookImage    = "ghcr.io/kubemoot/test-runner:1.2.3"
	opHelmLine   = "helm uninstall kubemoot-operator -n kubemoot"
	hookCleanup  = "delete job,serviceaccount -l app.kubernetes.io/component=uninstall-cleanup -n kubemoot"
	hookRoleGone = "delete clusterrolebinding,clusterrole -l app.kubernetes.io/component=uninstall-cleanup,app.kubernetes.io/instance=kubemoot-operator"
)

// scriptedCluster answers the pod list of the operator namespace from a script, one entry per look at it; every
// other question goes to the cluster it wraps.
type scriptedCluster struct {
	Cluster
	mu     sync.Mutex
	looks  int
	script func(look int) []unstructured.Unstructured
}

func (c *scriptedCluster) List(ctx context.Context, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, error) {
	if gvr != gvrPod || ns != operatorNS {
		return c.Cluster.List(ctx, gvr, ns)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.looks++
	return c.script(c.looks), nil
}

func (c *scriptedCluster) looked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.looks
}

// hookPod is the cleanup hook's pod, waiting for a reason.
func hookPod(reason string) unstructured.Unstructured {
	pod := pendingPod(operatorNS, "kubemoot-uninstall-abc", hookImage, reason, time.Unix(1_800_000_000, 0))
	pod.SetLabels(map[string]string{hookComponentLabel: hookComponent})
	return *pod
}

// helmHook is a Runner whose helm uninstall of the operator waits for its hook: it returns when hold is closed, or
// with the error of its cancelled context. Every command is still recorded by the runner it wraps.
type helmHook struct {
	Runner
	hold chan struct{}
}

func (h *helmHook) Run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	if name != toolHelm || !slices.Contains(args, "uninstall") || !slices.Contains(args, operatorRelease) || slices.Contains(args, flagNoHooks) {
		return h.Runner.Run(ctx, stdin, name, args...)
	}
	_, _ = h.Runner.Run(ctx, stdin, name, args...)
	select {
	case <-h.hold:
		return "", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (h *helmHook) WithKubeconfig(path string) Runner {
	return &helmHook{Runner: h.Runner.WithKubeconfig(path), hold: h.hold}
}

// hookRig is an uninstall of an existing install whose operator release waits for its cleanup hook.
func hookRig(t *testing.T, script func(look int, finish func()) []unstructured.Unstructured) (*installRig, *scriptedCluster) {
	t.Helper()
	old := hookLookEvery
	hookLookEvery = time.Millisecond
	t.Cleanup(func() { hookLookEvery = old })
	rig := newRig(t, "ollama-local", depsOpts{helmInstalled: true, respond: crdsUntilDeleted("customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\n")})
	hold := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(hold) }) }
	cluster := &scriptedCluster{Cluster: rig.kube.pinned, script: func(look int) []unstructured.Unstructured { return script(look, finish) }}
	rig.kube.pinned = cluster
	rig.Run = &helmHook{Runner: rig.runner, hold: hold}
	writeRecord(t, rig, "prod", existingInstall...)
	return rig, cluster
}

func expectHookFinished(t *testing.T, rig *installRig) {
	t.Helper()
	ran := strings.Join(rig.runner.ran(), "\n")
	expect(t, strings.Contains(ran, opHelmLine) && !strings.Contains(ran, flagNoHooks), "the release was uninstalled with its hook:\n%s", ran)
	expectAbsent(t, ran, hookCleanup, hookRoleGone)
	expectAbsent(t, rig.out.String(), "cleanup hook", "cannot pull")
}

// The hook runs and succeeds: helm's wait ends by itself and nothing is done around it.
func TestUninstallHookSucceedsNormally(t *testing.T) {
	rig, _ := hookRig(t, func(_ int, finish func()) []unstructured.Unstructured {
		finish()
		return nil
	})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectHookFinished(t, rig)
}

// A hook that is only starting is waited on, however long it takes: helm ends the wait when the hook finishes.
func TestUninstallWaitsOnAHookThatIsStarting(t *testing.T) {
	const startingLooks = 5
	rig, cluster := hookRig(t, func(look int, finish func()) []unstructured.Unstructured {
		if look <= startingLooks {
			return []unstructured.Unstructured{hookPod("ContainerCreating")}
		}
		finish()
		return nil
	})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expect(t, cluster.looked() > startingLooks, "the hook was not watched while it started: %d looks", cluster.looked())
	expectHookFinished(t, rig)
}

// The hook's pod is gone (removed after it succeeded, or not made yet): that is not a failure.
func TestUninstallHookPodGoneIsNotAFailure(t *testing.T) {
	rig, _ := hookRig(t, func(look int, finish func()) []unstructured.Unstructured {
		if look >= 3 {
			finish()
		}
		return nil
	})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectHookFinished(t, rig)
}

// A hook that cannot pull its image never finishes: kmoot says which image and why, deletes what is left itself and
// uninstalls the release without hooks.
func TestUninstallFinishesWhenTheHookCannotPullItsImage(t *testing.T) {
	for _, first := range []string{"ContainerCreating", reasonErrImagePull} {
		t.Run(first, func(t *testing.T) {
			reason := reasonImagePullBackOff
			rig, _ := hookRig(t, func(look int, _ func()) []unstructured.Unstructured {
				if look == 1 {
					return []unstructured.Unstructured{hookPod(first)}
				}
				return []unstructured.Unstructured{hookPod(reason)}
			})
			err := rig.uninstall("", UninstallOptions{Yes: true})
			expect(t, err == nil, "%v\n%s", err, rig.out)
			ran := strings.Join(rig.runner.ran(), "\n")
			expectInOrder(t, ran, "delete moot hello", opHelmLine, hookCleanup, hookRoleGone, opHelmLine+" --no-hooks", "helm uninstall nats -n nats")
			expect(t, strings.Count(ran, "delete crews.kubemoot.ai --all -A") == 2, "the objects were not deleted again after the hook failed:\n%s", ran)
			out := flatten(rig.out.String())
			expectContains(t, out, hookImage, "cannot pull", "kubemoot-uninstall-abc", reason, "A plain helm uninstall would have waited on the hook")
			expect(t, !rig.record(t, "prod").Exists(), "the record was not forgotten")
		})
	}
}

// Another pod's image failing is not the hook's: only the hook's pod decides.
func TestUninstallIgnoresAnotherPodThatCannotPull(t *testing.T) {
	rig, _ := hookRig(t, func(look int, finish func()) []unstructured.Unstructured {
		other := pendingPod(operatorNS, "kubemoot-operator-1", "img:1", reasonImagePullBackOff, time.Unix(1_800_000_000, 0))
		if look >= 3 {
			finish()
		}
		return []unstructured.Unstructured{*other}
	})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectHookFinished(t, rig)
}

// ErrImagePull is a first try: the hook is waited on, and when the pull then recovers nothing is done around helm.
func TestUninstallLeavesAnErrImagePullThatRecovers(t *testing.T) {
	rig, cluster := hookRig(t, func(look int, finish func()) []unstructured.Unstructured {
		if look <= 4 {
			return []unstructured.Unstructured{hookPod(reasonErrImagePull)}
		}
		finish()
		return []unstructured.Unstructured{hookPod("Running")}
	})
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expect(t, cluster.looked() > 4, "the pod was not watched through ErrImagePull")
	expectHookFinished(t, rig)
}

// A pod list that fails, and no cluster at all, are not a pull failure: helm's own end decides.
func TestUninstallWithoutAReadablePodListWaitsOnHelm(t *testing.T) {
	rig, _ := hookRig(t, func(_ int, finish func()) []unstructured.Unstructured {
		finish()
		return nil
	})
	u := &Uninstaller{D: rig.Deps, UI: plainUI(rig.testDeps, ""), cluster: failingCluster{rig.kube.pinned}}
	_, stuck := u.hookPullFailure(t.Context())
	expect(t, !stuck, "a failed list was read as a pull failure")
	_, stuck = (&Uninstaller{}).hookPullFailure(t.Context())
	expect(t, !stuck, "no cluster was read as a pull failure")
}

type failingCluster struct{ Cluster }

func (failingCluster) List(context.Context, schema.GroupVersionResource, string) ([]unstructured.Unstructured, error) {
	return nil, errors.New("the API server is unreachable")
}

// The objects the hook would delete cannot be deleted: the failure is returned and the release is not removed without hooks.
func TestFinishWithoutHookStopsWhenTheObjectsStay(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kubectl" && len(c.Args) > 0 && c.Args[0] == "get" {
			return "", errors.New("forbidden")
		}
		return "", nil
	}})
	u := &Uninstaller{D: rig.Deps, UI: plainUI(rig.testDeps, "")}
	err := u.finishWithoutHook(t.Context(), rig.runner, operatorRelease, operatorNS, "10s", hookPull{pod: "p", image: hookImage, why: "x"})
	expect(t, err != nil, "the failure was lost")
	expect(t, !rig.runner.has(flagNoHooks), "the release was removed without hooks over objects that stay: %v", rig.runner.ran())
}

// A cancelled uninstall ends helm's wait and returns the context's error, without cleaning around the hook.
func TestUninstallWatchedStopsOnCancel(t *testing.T) {
	rig, _ := hookRig(t, func(int, func()) []unstructured.Unstructured { return nil })
	u := &Uninstaller{D: rig.Deps, UI: plainUI(rig.testDeps, ""), cluster: rig.kube.pinned}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := u.uninstallWatched(ctx, rig.Run, operatorRelease, operatorNS, "10s")
	expect(t, errors.Is(err, context.Canceled), "err = %v", err)
	expect(t, !rig.runner.has(flagNoHooks, "delete job"), "cleanup ran after cancel: %v", rig.runner.ran())
}
