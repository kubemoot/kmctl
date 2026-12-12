package install

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

var claimMade = time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)

func claim(phase string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{"name": ollamaClaim, "namespace": ollamaNS, "uid": "uid-1", "creationTimestamp": claimMade.Format(time.RFC3339)},
		"status":   map[string]any{"phase": phase},
	}}
}

// claimEvent is an event of the claim at the time given; "" is a moment after the claim was made.
func claimEvent(kind, message string, at ...time.Time) *unstructured.Unstructured {
	when := claimMade.Add(time.Minute)
	if len(at) > 0 {
		when = at[0]
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": "ev-" + kind + when.Format("150405"), "namespace": ollamaNS},
		"involvedObject": map[string]any{"kind": "PersistentVolumeClaim", "name": ollamaClaim},
		"type":           kind, "lastTimestamp": when.Format(time.RFC3339), "message": message,
	}}
}

// polls reads the claim's state n times; the rig's clock moves 30 s on every read of the time, and the claim check
// reads it once, so two polls are a warning seen and half a minute later, and pullStuckAfter is a minute.
func polls(r *run, n int) (since map[string]time.Time, err error) {
	since = map[string]time.Time{}
	for i := 0; i < n && err == nil; i++ {
		err = r.checkClaimStuck(context.Background(), since)
	}
	return since, err
}

// The claim's own state decides, and only a warning that lasts: Pending with a Warning that persists stops the
// install with that reason; a normal event, no event, a bound claim, no claim, a warning from an earlier claim of
// the same name, and a warning that clears do not.
func TestCheckClaimStuckReadsTheClaimAndAWarningThatLasts(t *testing.T) {
	why := "no persistent volumes available for this claim and no storage class is set"
	stuck := func(t *testing.T, name string, err error) {
		t.Helper()
		var cs *claimStuck
		expect(t, errors.As(err, &cs), "%s: err = %v", name, err)
		expectContains(t, err.Error(), why, "the volume claim ollama-models is Pending", "default StorageClass", "--model-server host")
	}
	r := cpuRun(t, nil, claim("Pending"), claimEvent("Warning", why))
	_, err := polls(r, 1)
	expect(t, err == nil, "a warning seen once does not fail: %v", err)
	_, err = polls(r, 5)
	stuck(t, "a persistent warning", err)

	for _, tc := range []struct {
		name string
		objs []runtime.Object
	}{
		{"pending, only a normal event", []runtime.Object{claim("Pending"), claimEvent("Normal", "waiting for first consumer to be created before binding")}},
		{"pending, no event yet", []runtime.Object{claim("Pending")}},
		{"bound, an old warning", []runtime.Object{claim("Bound"), claimEvent("Warning", why)}},
		{"an older release has no claim", nil},
		{"a warning left by an earlier claim of the same name", []runtime.Object{claim("Pending"), claimEvent("Warning", why, claimMade.Add(-time.Hour))}},
	} {
		since, err := polls(cpuRun(t, nil, tc.objs...), 6)
		expect(t, err == nil && len(since) == 0, "%s: err = %v, remembered = %v", tc.name, err, since)
	}
	expect(t, (&run{}).checkClaimStuck(t.Context(), map[string]time.Time{}) == nil, "no cluster, no check")
}

// A warning that is seen and then clears (the provisioner succeeded) is forgotten and never fails the install.
func TestCheckClaimStuckForgetsAWarningThatClears(t *testing.T) {
	r := cpuRun(t, nil, claim("Pending"), claimEvent("Warning", "provisioning failed, retrying"))
	since, err := polls(r, 1)
	expect(t, err == nil && len(since) == 1, "first sight: err = %v, since = %v", err, since)
	bound := cpuRun(t, nil, claim("Bound"), claimEvent("Warning", "provisioning failed, retrying"))
	err = bound.checkClaimStuck(t.Context(), since)
	expect(t, err == nil && len(since) == 0, "the claim bound: err = %v, remembered = %v", err, since)
	for i := 0; i < 6; i++ {
		expect(t, bound.checkClaimStuck(t.Context(), since) == nil, "poll %d", i)
	}
}

// The download wait ends on the claim, though the job is still going, and says why.
func TestBackgroundDownloadStopsOnAPendingClaim(t *testing.T) {
	old := detailEvery
	detailEvery = 5 * time.Millisecond
	t.Cleanup(func() { detailEvery = old })
	block := make(chan struct{})
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "rollout" {
			<-block
		}
		return "", nil
	}, claim("Pending"), claimEvent("Warning", "storageclass.storage.k8s.io \"std\" not found"))
	expect(t, r.startModelServer() == nil, "start")
	// the background job must end before the next test changes the globals it reads
	t.Cleanup(func() { close(block); <-r.job.done })
	err := r.downloadModelServer(t.Context())
	var stuck *claimStuck
	expect(t, errors.As(err, &stuck) && strings.Contains(err.Error(), "not found"), "err = %v", err)
}

// A StorageClass that is not marked default does not count: the claim would stay Pending.
func TestOnlyAMarkedStorageClassIsTheDefault(t *testing.T) {
	plain := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}}
	no := &KubeCluster{Core: kubefake.NewClientset(plain)}
	ok, err := no.HasDefaultStorageClass(t.Context())
	expect(t, err == nil && !ok, "an unmarked class is not a default (ok=%v err=%v)", ok, err)
	marked := plain.DeepCopy()
	marked.Annotations = map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}
	yes := &KubeCluster{Core: kubefake.NewClientset(plain, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "std", Annotations: marked.Annotations}})}
	ok, err = yes.HasDefaultStorageClass(t.Context())
	expect(t, err == nil && ok, "a marked class is the default (ok=%v err=%v)", ok, err)
}
