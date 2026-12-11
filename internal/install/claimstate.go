package install

import (
	"context"
	"fmt"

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

// checkClaimStuck is nil unless the Ollama models claim is Pending and the cluster has warned about it. A claim
// that is only Pending (a StorageClass that binds when the pod is scheduled says so with a normal event) is the
// normal state before the pod starts, so the state it reads is the warning, never a clock.
func (r *run) checkClaimStuck(ctx context.Context) error {
	if r.cluster == nil {
		return nil
	}
	claim, err := r.cluster.Get(ctx, gvrPVC, ollamaNS, ollamaClaim)
	if err != nil {
		return nil // no claim (an older release's manifest) or not readable yet
	}
	if phase, _, _ := unstructured.NestedString(claim.Object, "status", "phase"); phase != "Pending" {
		return nil
	}
	events, _ := r.cluster.List(ctx, gvrEvent, ollamaNS)
	if said := latestWarning(events, ollamaClaim); said != "" {
		return &claimStuck{name: ollamaClaim, said: said}
	}
	return nil
}
