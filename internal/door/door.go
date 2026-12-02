// Package door finds the discussion gateway that serves a crew. Every namespace with a crew has a
// Moot (the operator creates one when none is declared), and its one door serves every crew in the
// namespace; the caller names the crew in each call.
package door

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/kubemoot/kmctl/internal/resource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

const (
	// MootName is the one name a Moot may have: a namespace holds at most one.
	MootName = resource.MootName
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
// deleted with the namespace's last crew.
var ErrMootBeingCreated = errors.New("the Moot is being created")

// Lookup reads the Moot of namespace. A Moot that does not exist yet, or one that is being deleted,
// is ErrMootBeingCreated: kmctl sends nothing until the Moot is there. Any other failure is returned
// as it is.
func Lookup(ctx context.Context, dc dynamic.Interface, namespace string) (*unstructured.Unstructured, error) {
	moot, err := resource.Get(ctx, dc, resource.Moot, namespace, MootName)
	switch {
	case apierrors.IsNotFound(err):
		return nil, ErrMootBeingCreated
	case err != nil:
		return nil, err
	case moot.GetDeletionTimestamp() != nil:
		return nil, ErrMootBeingCreated
	}
	return moot, nil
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
