package client

import (
	"context"
	"encoding/json"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// mootsResource is the path, under ReportsAPIPath, of the Moots the caller may see.
const mootsResource = "moots"

// MootGVR is the cluster-scoped Moot resource.
var MootGVR = schema.GroupVersionResource{Group: KubemootGroup, Version: "v1alpha1", Resource: "moots"}

// Moots lists the Moots the caller may see. A Moot is cluster scoped, and a person needs no
// cluster-wide grant on moots: the operator's reports API lists them as the caller, and only
// those whose namespace the caller may view. Where that API is not installed, the cluster's own
// Moot list is read, which needs the right to list moots.
func (f *Factory) Moots(ctx context.Context) ([]unstructured.Unstructured, error) {
	rc, ok, err := f.ReportsClient(ctx)
	if err != nil {
		return nil, err
	}
	if ok {
		raw, err := rc.Get().Suffix(mootsResource).Do(ctx).Raw()
		if err != nil {
			return nil, fmt.Errorf("list the Moots through the reports API: %w", err)
		}
		return decodeMootList(raw)
	}
	dc, err := f.Dynamic()
	if err != nil {
		return nil, err
	}
	list, err := dc.Resource(MootGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// decodeMootList reads a MootList.
func decodeMootList(raw []byte) ([]unstructured.Unstructured, error) {
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("the reports API's Moot list is not readable: %w", err)
	}
	out := make([]unstructured.Unstructured, 0, len(list.Items))
	for _, item := range list.Items {
		out = append(out, unstructured.Unstructured{Object: item})
	}
	return out, nil
}

// IsMootListForbidden reports whether err is the API server refusing the caller the Moot list.
func IsMootListForbidden(err error) bool {
	return apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err)
}
