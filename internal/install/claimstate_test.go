package install

import (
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

func claim(phase string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"metadata": map[string]any{"name": ollamaClaim, "namespace": ollamaNS},
		"status":   map[string]any{"phase": phase},
	}}
}

func claimEvent(kind, message string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Event",
		"metadata":       map[string]any{"name": "ev-" + kind, "namespace": ollamaNS},
		"involvedObject": map[string]any{"kind": "PersistentVolumeClaim", "name": ollamaClaim},
		"type":           kind, "lastTimestamp": "2026-12-11T12:00:00Z", "message": message,
	}}
}

// The claim's own state decides: Pending with a warning that says why stops the install with that reason; Pending
// with only a normal event (a class that binds when the pod is scheduled), Bound, absent, or no cluster read does not.
func TestCheckClaimStuckReadsTheClaimAndItsWarning(t *testing.T) {
	why := "no persistent volumes available for this claim and no storage class is set"
	for _, tc := range []struct {
		name string
		objs []runtime.Object
		want string
	}{
		{"pending with a warning", []runtime.Object{claim("Pending"), claimEvent("Warning", why)}, why},
		{"pending, only a normal event", []runtime.Object{claim("Pending"), claimEvent("Normal", "waiting for first consumer to be created before binding")}, ""},
		{"pending, no event yet", []runtime.Object{claim("Pending")}, ""},
		{"bound, an old warning", []runtime.Object{claim("Bound"), claimEvent("Warning", why)}, ""},
		{"an older release has no claim", nil, ""},
	} {
		r := cpuRun(t, nil, tc.objs...)
		err := r.checkClaimStuck(t.Context())
		if tc.want == "" {
			expect(t, err == nil, "%s: err = %v", tc.name, err)
			continue
		}
		var stuck *claimStuck
		expect(t, errors.As(err, &stuck), "%s: err = %v", tc.name, err)
		expectContains(t, err.Error(), tc.want, "the volume claim ollama-models is Pending", "default StorageClass", "--model-server host")
	}
	expect(t, (&run{}).checkClaimStuck(t.Context()) == nil, "no cluster, no check")
}

// The download wait ends on the claim, though the job is still going, and says why.
func TestBackgroundDownloadStopsOnAPendingClaim(t *testing.T) {
	old := detailEvery
	detailEvery = 5 * time.Millisecond
	t.Cleanup(func() { detailEvery = old })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	r := cpuRun(t, func(c call) (string, error) {
		if len(c.Args) > 0 && c.Args[0] == "rollout" {
			<-block
		}
		return "", nil
	}, claim("Pending"), claimEvent("Warning", "storageclass.storage.k8s.io \"std\" not found"))
	expect(t, r.startModelServer() == nil, "start")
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
