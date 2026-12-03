package door

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// mootObj is a cluster-scoped Moot named for its project (not its namespace) that owns namespace.
func mootObj(name, namespace, doorAddress string) *unstructured.Unstructured {
	status := map[string]any{}
	if namespace != "" {
		status["namespace"] = namespace
	}
	if doorAddress != "" {
		status["doorAddress"] = doorAddress
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1",
		"kind":       "Moot",
		"metadata":   map[string]any{"name": name},
		"status":     status,
	}}
}

func listing(moots ...*unstructured.Unstructured) Lister {
	return func(context.Context) ([]unstructured.Unstructured, error) {
		out := make([]unstructured.Unstructured, 0, len(moots))
		for _, m := range moots {
			out = append(out, *m)
		}
		return out, nil
	}
}

func TestLookup_FindsTheMootByStatusNamespaceNotByName(t *testing.T) {
	moot, err := Lookup(context.Background(), listing(
		mootObj("team-b", "", ""), // named like the namespace, owns none yet
		mootObj("pilot", "team-a", "http://moot-door.team-a.svc.cluster.local"),
		mootObj("other", "team-c", ""),
	), "team-a")
	if err != nil || moot == nil || moot.GetName() != "pilot" {
		t.Fatalf("%v %v", moot, err)
	}
}

func TestLookup_NoMootYetIsBeingCreated(t *testing.T) {
	moot, err := Lookup(context.Background(), listing(mootObj("pilot", "team-a", "x")), "team-b")
	if !errors.Is(err, ErrMootBeingCreated) || moot != nil {
		t.Fatalf("%v %v", moot, err)
	}
}

func TestLookup_AMootBeingDeletedIsBeingCreated(t *testing.T) {
	m := mootObj("pilot", "team-a", "http://moot-door.team-a.svc.cluster.local")
	now := metav1.NewTime(time.Now())
	m.SetDeletionTimestamp(&now)
	moot, err := Lookup(context.Background(), listing(m), "team-a")
	if !errors.Is(err, ErrMootBeingCreated) || moot != nil {
		t.Fatalf("a Moot on its way out is not one to send to: %v %v", moot, err)
	}
}

func TestLookup_AFailedListIsItsOwnErrorNeverBeingCreated(t *testing.T) {
	for name, fail := range map[string]error{
		"forbidden":   apierrors.NewForbidden(schema.GroupResource{Group: "kubemoot.ai", Resource: "moots"}, "", errors.New("no")),
		"unreachable": errors.New("connection refused"),
	} {
		moot, err := Lookup(context.Background(), func(context.Context) ([]unstructured.Unstructured, error) { return nil, fail }, "team-a")
		if err == nil || moot != nil || errors.Is(err, ErrMootBeingCreated) {
			t.Errorf("%s: %v %v", name, moot, err)
		}
	}
}

func TestFor_AMootIsOneDoorForEveryCrew(t *testing.T) {
	moot := mootObj("pilot", "ns", "http://moot-door.ns.svc.cluster.local")
	for _, crew := range []string{"one", "two"} {
		got, err := For(moot, "ns")
		if err != nil || got != (Target{Service: "moot-door", Port: "80"}) {
			t.Fatalf("%s: %+v %v", crew, got, err)
		}
	}
}

func TestFor_TheServiceComesFromTheReportedAddress(t *testing.T) {
	got, err := For(mootObj("pilot", "ns", "http://front.ns.svc"), "ns")
	if err != nil || got.Service != "front" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFor_AMootWithNoDoorAddressIsAnErrorNotAGuess(t *testing.T) {
	if _, err := For(mootObj("pilot", "ns", ""), "ns"); err == nil {
		t.Fatal("a Moot whose door is still starting has no address to forward to")
	}
}

func TestServiceOf(t *testing.T) {
	for address, want := range map[string]string{
		"http://moot-door.ns.svc.cluster.local":          "moot-door",
		"https://moot-door.ns.svc":                       "moot-door",
		"http://moot-door.ns.svc.cluster.local:80":       "moot-door",
		"https://gateway.example.org/api/v1/namespaces/": MootService,
		"http://moot-door.other.svc.cluster.local":       MootService,
		"http://moot-door.ns.svc.example":                MootService,
		"http://moot-door":                               MootService,
		"::":                                             MootService,
		"":                                               MootService,
	} {
		if got := serviceOf(address, "ns"); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}
