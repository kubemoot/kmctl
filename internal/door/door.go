// Package door finds the discussion gateway that serves a crew. Every namespace with a crew has a
// Moot (the operator creates one when none is declared), found as the Moot whose status.namespace is
// the namespace, and its one door serves every crew in the namespace; the caller names the crew in
// each call.
package door

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	// Port is the port of the Moot's door Service.
	Port = "80"
	// MootService is the name of the Service the operator makes for a Moot's door. It is used
	// only when the Moot's door address is not an in-cluster Service address kmctl can read the
	// name from, such as the address of a shared Gateway.
	MootService = "moot-door"
)

// Target is the gateway Service to port-forward to: the namespace's Moot door.
type Target struct {
	// Service is the Moot's door Service in the namespace.
	Service string
	// Port is its port.
	Port string
}

// ErrMootBeingCreated is returned when a namespace has no Moot to read: the operator creates the
// namespace's Moot when a crew appears and none is declared, so the Moot is on its way, or is being
// deleted with the namespace.
var ErrMootBeingCreated = errors.New("the Moot is being created")

// Lister lists the Moots the caller may see (client.Factory.Moots).
type Lister func(ctx context.Context) ([]unstructured.Unstructured, error)

// Lookup finds the Moot of namespace: the Moot whose status.namespace is the namespace, whatever its
// own name. A Moot that does not exist yet, or one that is being deleted, is ErrMootBeingCreated:
// kmctl sends nothing until the Moot is there. Any other failure is returned as it is.
func Lookup(ctx context.Context, list Lister, namespace string) (*unstructured.Unstructured, error) {
	moots, err := list(ctx)
	if err != nil {
		return nil, err
	}
	moot := Owner(moots, namespace)
	if moot == nil || moot.GetDeletionTimestamp() != nil {
		return nil, ErrMootBeingCreated
	}
	return moot, nil
}

// Owner is the Moot among moots whose status.namespace is namespace, or nil.
func Owner(moots []unstructured.Unstructured, namespace string) *unstructured.Unstructured {
	for i := range moots {
		if ns, _, _ := unstructured.NestedString(moots[i].Object, "status", "namespace"); ns == namespace {
			return &moots[i]
		}
	}
	return nil
}

// For is the door of the namespace's Moot. It is found from the address the Moot reports in
// status.doorAddress; a Moot that reports none yet is an error, since the door is still starting.
func For(moot *unstructured.Unstructured, namespace string) (Target, error) {
	address, _, _ := unstructured.NestedString(moot.Object, "status", "doorAddress")
	if address == "" {
		return Target{}, fmt.Errorf("the Moot of namespace %q has no door address yet: its door is still starting", namespace)
	}
	return Target{Service: serviceOf(address, namespace), Port: Port}, nil
}

// serviceOf is the Service the door address names, when it is an in-cluster Service of the
// namespace (<service>.<namespace>.svc, with or without .cluster.local), else the operator's
// standard door Service.
func serviceOf(address, namespace string) string {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return MootService
	}
	service, rest, found := strings.Cut(u.Hostname(), ".")
	if !found || service == "" {
		return MootService
	}
	ns, domain, _ := strings.Cut(rest, ".")
	if ns != namespace || (domain != "svc" && domain != "svc.cluster.local") {
		return MootService
	}
	return service
}
