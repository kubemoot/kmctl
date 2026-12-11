package install

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ollamaClaim is the PersistentVolumeClaim the in-cluster Ollama keeps its models on (the release's ollama.yaml).
// An older release has none, and nothing here applies to it.
const ollamaClaim = "ollama-models"

var gvrPVC = schema.GroupVersionResource{Version: "v1", Resource: "persistentvolumeclaims"}

// claimStuck is the error of a volume claim that is Pending with a warning that says why: the model server's pod
// can never start, so the install says so at once instead of waiting on a download that cannot begin.
type claimStuck struct{ name, said string }

func (e *claimStuck) Error() string {
	return fmt.Sprintf("The model server cannot get storage for its models: the volume claim %s is Pending.\nThe cluster said: %s\n"+
		"Set a default StorageClass (kubectl patch storageclass NAME -p '{\"metadata\":{\"annotations\":{\"storageclass.kubernetes.io/is-default-class\":\"true\"}}}'), "+
		"or run with --model-server host to use a model server on your machine.", e.name, tail(e.said, 300))
}

// checkClaimStuck is nil unless the Ollama models claim is Pending and the cluster has kept warning about it for
// pullStuckAfter, the way checkPullStuck waits on a pull: a provisioner often warns once and then succeeds, so a
// warning that clears never fails the install. since remembers, by the claim's UID, when the warning was first seen;
// a warning older than the claim belongs to an earlier claim of the same name (a reinstall) and is ignored. A claim
// that is only Pending (a StorageClass that binds when the pod is scheduled says so with a normal event) is the
// normal state before the pod starts, so what is read is the warning, never a clock alone.
func (r *run) checkClaimStuck(ctx context.Context, since map[string]time.Time) error {
	if r.cluster == nil {
		return nil
	}
	claim, err := r.cluster.Get(ctx, gvrPVC, ollamaNS, ollamaClaim)
	if err != nil {
		// Not found is an older release's manifest, which has no claim; any other error is a read that failed this poll,
		// and the next poll reads again. Neither says the claim is stuck, so neither ends the install.
		return nil
	}
	key := string(claim.GetUID())
	if key == "" {
		key = ollamaClaim
	}
	if phase, _, _ := unstructured.NestedString(claim.Object, "status", "phase"); phase != "Pending" {
		delete(since, key)
		return nil
	}
	events, _ := r.cluster.List(ctx, gvrEvent, ollamaNS)
	said := claimWarning(events, ollamaClaim, claim.GetCreationTimestamp().Time)
	if said == "" {
		delete(since, key)
		return nil
	}
	now := r.in.D.Now()
	if _, ok := since[key]; !ok {
		since[key] = now
	}
	if now.Sub(since[key]) >= pullStuckAfter {
		return &claimStuck{name: ollamaClaim, said: said}
	}
	return nil
}

// claimWarning is the message of the newest Warning event of the claim made at or after created, or "".
func claimWarning(events []unstructured.Unstructured, claim string, created time.Time) string {
	var current []unstructured.Unstructured
	for i := range events {
		stamp, _, _ := unstructured.NestedString(events[i].Object, "lastTimestamp")
		if t, err := time.Parse(time.RFC3339, stamp); err == nil && t.Before(created) {
			continue
		}
		current = append(current, events[i])
	}
	return latestWarning(current, claim)
}
