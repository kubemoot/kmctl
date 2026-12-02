// Package door finds the discussion gateway that serves a crew. A namespace with a Moot has one
// door, the Moot's, which serves every crew in it and which the caller names the crew to; a
// namespace with no Moot keeps one gateway per crew, on the built-in defaults.
package door

import (
	"context"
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
	// Port is the port of every gateway Service, the Moot's door and a crew's own.
	Port = "80"
	// MootService is the name of the Service the operator makes for a Moot's door. It is used
	// only when the Moot's door address is not an in-cluster Service address kmctl can read the
	// name from, such as the address of a shared Gateway.
	MootService = "moot-door"
)

// Target is the gateway Service to port-forward to for one crew.
type Target struct {
	// Service is the gateway Service in the crew's namespace.
	Service string
	// Port is its port.
	Port string
	// Moot is true when the Service is a Moot's door, false for a crew's own gateway.
	Moot bool
}

// CrewService is the Service of a crew's own gateway in a namespace with no Moot.
func CrewService(crew string) string { return crew + "-discussion" }

// noMootReason is the reason of a crew's Moot condition when its namespace has no Moot, so the
// crew runs its own door.
const noMootReason = "Defaulted"

// crewHasNoMoot reports whether the crew says its namespace has no Moot. A crew that cannot be
// read, or says nothing, is not "no Moot": the Moot decides.
func crewHasNoMoot(ctx context.Context, dc dynamic.Interface, namespace, crew string) bool {
	if crew == "" {
		return false
	}
	found, err := resource.Get(ctx, dc, resource.Crew, namespace, crew)
	if err != nil {
		return false
	}
	conditions, _, _ := unstructured.NestedSlice(found.Object, "status", "conditions")
	for _, c := range conditions {
		if m, ok := c.(map[string]any); ok && m["type"] == "Moot" {
			return m["reason"] == noMootReason
		}
	}
	return false
}

// Lookup reads the Moot of namespace. A namespace with no Moot, or one whose Moot is being
// deleted (its crews take their own gateways back), yields nil and no error. Any other failure is
// an error and never "no Moot": kmctl would otherwise ask a gateway that is not there.
//
// The crew, which a person must be allowed to get to ask it, says whether its namespace has a Moot
// (its Moot condition), so a namespace with none needs no right to read Moots. A crew of "" asks
// the Moot alone.
func Lookup(ctx context.Context, dc dynamic.Interface, namespace, crew string) (*unstructured.Unstructured, error) {
	if crewHasNoMoot(ctx, dc, namespace, crew) {
		return nil, nil
	}
	moot, err := resource.Get(ctx, dc, resource.Moot, namespace, MootName)
	switch {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, err
	case moot.GetDeletionTimestamp() != nil:
		return nil, nil
	}
	return moot, nil
}

// For is the gateway that serves crew in namespace, given the namespace's Moot (nil for none). A
// Moot's door is found from the address the Moot reports in status.doorAddress; a Moot that
// reports none yet is an error, since the door is still starting.
func For(moot *unstructured.Unstructured, crew, namespace string) (Target, error) {
	if moot == nil {
		return Target{Service: CrewService(crew), Port: Port}, nil
	}
	address, _, _ := unstructured.NestedString(moot.Object, "status", "doorAddress")
	if address == "" {
		return Target{}, fmt.Errorf("the Moot of namespace %q has no door address yet: its door is still starting", namespace)
	}
	return Target{Service: serviceOf(address, namespace), Port: Port, Moot: true}, nil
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
