package door

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/resource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func mootObj(namespace, doorAddress string) *unstructured.Unstructured {
	obj := map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1",
		"kind":       "Moot",
		"metadata":   map[string]any{"name": MootName, "namespace": namespace},
	}
	if doorAddress != "" {
		obj["status"] = map[string]any{"doorAddress": doorAddress}
	}
	return &unstructured.Unstructured{Object: obj}
}

func fakeDynamic(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	listKinds := map[schema.GroupVersionResource]string{resource.Moot.GVR(): "MootList", resource.Crew.GVR(): "CrewList"}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, objs...)
}

func TestLookup_FindsTheNamespacesMoot(t *testing.T) {
	dc := fakeDynamic(mootObj("team-a", "http://moot-door.team-a.svc.cluster.local"), mootObj("team-b", ""))
	moot, err := Lookup(context.Background(), dc, "team-a", "")
	if err != nil || moot == nil || moot.GetNamespace() != "team-a" {
		t.Fatalf("%v %v", moot, err)
	}
}

func TestLookup_NoMootIsNilNotAnError(t *testing.T) {
	moot, err := Lookup(context.Background(), fakeDynamic(mootObj("team-a", "x")), "team-b", "")
	if err != nil || moot != nil {
		t.Fatalf("%v %v", moot, err)
	}
}

func TestLookup_AMootBeingDeletedCountsAsNone(t *testing.T) {
	m := mootObj("team-a", "http://moot-door.team-a.svc.cluster.local")
	now := metav1.NewTime(time.Now())
	m.SetDeletionTimestamp(&now)
	moot, err := Lookup(context.Background(), fakeDynamic(m), "team-a", "")
	if err != nil || moot != nil {
		t.Fatalf("the crews take their own gateways back: %v %v", moot, err)
	}
}

func TestLookup_AFailedReadIsAnErrorNeverNoMoot(t *testing.T) {
	for name, fail := range map[string]error{
		"forbidden":   apierrors.NewForbidden(schema.GroupResource{Group: "kubemoot.ai", Resource: "moots"}, "moot", errors.New("no")),
		"unreachable": errors.New("connection refused"),
	} {
		dc := fakeDynamic()
		dc.PrependReactor("get", "moots", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, fail })
		moot, err := Lookup(context.Background(), dc, "team-a", "")
		if err == nil || moot != nil {
			t.Errorf("%s: %v %v", name, moot, err)
		}
	}
}

func TestFor_NoMootIsTheCrewsOwnGateway(t *testing.T) {
	got, err := For(nil, "homelab-pilot", "ns")
	if err != nil || got != (Target{Service: "homelab-pilot-discussion", Port: "80"}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFor_AMootIsOneDoorForEveryCrew(t *testing.T) {
	moot := mootObj("ns", "http://moot-door.ns.svc.cluster.local")
	for _, crew := range []string{"one", "two"} {
		got, err := For(moot, crew, "ns")
		if err != nil || got != (Target{Service: "moot-door", Port: "80", Moot: true}) {
			t.Fatalf("%s: %+v %v", crew, got, err)
		}
	}
}

func TestFor_TheServiceComesFromTheReportedAddress(t *testing.T) {
	got, err := For(mootObj("ns", "http://front.ns.svc"), "c", "ns")
	if err != nil || got.Service != "front" || !got.Moot {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFor_AMootWithNoDoorAddressIsAnErrorNotAGuess(t *testing.T) {
	if _, err := For(mootObj("ns", ""), "c", "ns"); err == nil {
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

func crewObj(name, reason string) *unstructured.Unstructured {
	conditions := []any{}
	if reason != "" {
		conditions = append(conditions, map[string]any{"type": "Moot", "status": "False", "reason": reason})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": "Crew",
		"metadata": map[string]any{"name": name, "namespace": "team-a"},
		"status":   map[string]any{"conditions": conditions},
	}}
}

func forbidMoots(dc *dynamicfake.FakeDynamicClient) {
	dc.PrependReactor("get", "moots", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "kubemoot.ai", Resource: "moots"}, "moot", errors.New("no"))
	})
}

func TestLookup_TheCrewSaysThereIsNoMootSoNoRightOnMootsIsNeeded(t *testing.T) {
	dc := fakeDynamic(crewObj("pilot", "Defaulted"))
	forbidMoots(dc)
	moot, err := Lookup(context.Background(), dc, "team-a", "pilot")
	if err != nil || moot != nil {
		t.Fatalf("a namespace the crew says has no Moot: %v %v", moot, err)
	}
}

func TestLookup_ACrewInAMootOrSayingNothingLeavesItToTheMoot(t *testing.T) {
	for name, crew := range map[string]*unstructured.Unstructured{
		"in a Moot":    crewObj("pilot", "InMoot"),
		"says nothing": crewObj("pilot", ""),
		"not disabled": crewObj("pilot", "DiscussionDisabled"),
		"other crew":   crewObj("other", "Defaulted"),
		"unreadable":   mootObj("team-b", "x"),
	} {
		dc := fakeDynamic(crew)
		forbidMoots(dc)
		if _, err := Lookup(context.Background(), dc, "team-a", "pilot"); err == nil {
			t.Errorf("%s: a Moot that cannot be read was taken for no Moot", name)
		}
	}
	dc := fakeDynamic(crewObj("pilot", "InMoot"), mootObj("team-a", "http://moot-door.team-a.svc.cluster.local"))
	if moot, err := Lookup(context.Background(), dc, "team-a", "pilot"); err != nil || moot == nil {
		t.Fatalf("a crew in a Moot: %v %v", moot, err)
	}
}
