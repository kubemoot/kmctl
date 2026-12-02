package cmd

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/svcforward"
)

// moveGatewayToService serves demo's gateway handlers at service instead of demo-discussion, as
// the operator's Service for a Moot's door does, so a command that reaches the old name fails.
func moveGatewayToService(s *fakeAPIServer, service string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, h := range s.proxy {
		if rest, ok := strings.CutPrefix(key, "demo-discussion/"); ok {
			s.proxy[service+"/"+rest] = h
			delete(s.proxy, key)
		}
	}
}

func mootWithDoor(address string, deleting bool) map[string]any {
	meta := map[string]any{"name": "moot", "namespace": contextNS, "creationTimestamp": "2026-01-01T00:00:00Z"}
	if deleting {
		meta["deletionTimestamp"] = "2026-12-01T00:00:00Z"
	}
	obj := map[string]any{"metadata": meta, "spec": map[string]any{"door": map[string]any{"access": map[string]any{"allowAnonymous": true}}}}
	if address != "" {
		obj["status"] = map[string]any{"doorAddress": address}
	}
	return obj
}

func TestDoor_AMootIsAskedAtItsDoorAndTheCrewIsNamedInTheCall(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	moveGatewayToService(s, "moot-door")
	out, _, err := s.kmctl(t, "conversation", "ask", "demo", "how are the pods?")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "ask at the door", out, "ANSWER:\nAll pods are Running.")
	if len(*seen) != 2 {
		t.Errorf("the door saw %d request(s), want the turn and its stream (demo-discussion is no longer served)", len(*seen))
	}
}

func TestDoor_EveryCrewOfTheNamespaceIsAskedAtTheSameDoor(t *testing.T) {
	s := newFakeAPIServer(t)
	var asked []string
	for _, crew := range []string{"demo", "other"} {
		path := "moot-door/api/v1/discussions/" + crew
		s.proxy[path] = func(w http.ResponseWriter, _ *http.Request) {
			asked = append(asked, path)
			writeJSON(w, http.StatusOK, map[string]string{"conversationId": convID})
		}
		s.proxy[path+"/"+convID+"/stream"] = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, discussionEvents)
		}
	}
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	for _, crew := range []string{"demo", "other"} {
		if _, _, err := s.kmctl(t, "conversation", "ask", crew, "hi"); err != nil {
			t.Fatalf("%s: %v", crew, err)
		}
	}
	if strings.Join(asked, ",") != "moot-door/api/v1/discussions/demo,moot-door/api/v1/discussions/other" {
		t.Errorf("asked %v", asked)
	}
}

func TestDoor_ANamespaceWithNoMootKeepsTheCrewsOwnGateway(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	if _, _, err := s.kmctl(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 {
		t.Errorf("demo-discussion saw %d request(s), want the turn and its stream", len(*seen))
	}
}

func TestDoor_AMootBeingDeletedGivesTheCrewsTheirOwnGatewaysBack(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	s.add("moots", contextNS, "moot", mootWithDoor("http://moot-door."+contextNS+".svc.cluster.local", true))
	if _, _, err := s.kmctl(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 {
		t.Errorf("demo-discussion saw %d request(s)", len(*seen))
	}
}

func TestDoor_TheServiceIsTheOneTheMootReports(t *testing.T) {
	s, _ := gatewayWithHeaders(t)
	moveGatewayToService(s, "front-door")
	s.add("moots", contextNS, "moot", mootWithDoor("http://front-door."+contextNS+".svc.cluster.local", false))
	if _, _, err := s.kmctl(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatalf("the Service named in status.doorAddress was not used: %v", err)
	}
}

func TestDoor_AnAddressThatIsNoServiceFallsBackToTheOperatorsDoorService(t *testing.T) {
	s, _ := gatewayWithHeaders(t)
	moveGatewayToService(s, "moot-door")
	s.add("moots", contextNS, "moot", mootWithDoor("https://gateway.example.org/api/v1/namespaces/"+contextNS, false))
	if _, _, err := s.kmctl(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
}

func TestDoor_AMootWhoseDoorIsStartingIsSaidSoAndNotGuessedAt(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	s.add("moots", contextNS, "moot", mootWithDoor("", false))
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"has no door address yet", "kubectl get moot moot -n " + contextNS}, nil)
	if len(*seen) != 0 {
		t.Error("a gateway was called without a door address")
	}
}

func TestDoor_AMootThatCannotBeReadIsNeverTakenForNoMoot(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/moots/moot") {
			return http.StatusForbidden, `moots.kubemoot.ai "moot" is forbidden: User "dev" cannot get resource "moots"`
		}
		return 0, ""
	}
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{`could not read the Moot of namespace "team-a"`, "kubectl auth can-i get moots.kubemoot.ai/moot -n team-a"}, nil)
	if len(*seen) != 0 {
		t.Error("the crew's own gateway was asked although the Moot could not be read")
	}
}

func TestDoor_TheHintsNameTheDoorServiceForAMoot(t *testing.T) {
	s := newFakeAPIServer(t)
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	s.openErr = fmt.Errorf("the service team-a/moot-door %w", svcforward.ErrNoPodsSelected)
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"selects no pods", "the operator defines the Moot's door moot-door"}, []string{"demo-discussion"})

	gatewayAnswers(s, http.StatusInternalServerError)
	s.openErr = nil
	s.mu.Lock()
	s.proxy["moot-door/api/v1/discussions/demo"] = s.proxy["demo-discussion/api/v1/discussions/demo"]
	s.mu.Unlock()
	stderr, code = s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"kubectl logs -n team-a svc/moot-door"}, []string{"demo-discussion"})
}

// The crew, which the person may already read, says its namespace has no Moot, so no right on Moots
// is needed there; a crew in a Moot needs the right, and the error says so.
func TestDoor_ANamespaceWithNoMootNeedsNoRightOnMoots(t *testing.T) {
	s, seen := gatewayWithHeaders(t)
	s.add("crews", contextNS, "demo", map[string]any{"status": map[string]any{"conditions": []any{
		map[string]any{"type": "Moot", "status": "False", "reason": "Defaulted"}}}})
	s.refuse = func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/moots/moot") {
			return http.StatusForbidden, "moots forbidden"
		}
		return 0, ""
	}
	if _, _, err := s.kmctl(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 {
		t.Errorf("demo-discussion saw %d request(s)", len(*seen))
	}

	s.add("crews", contextNS, "demo", map[string]any{"status": map[string]any{"conditions": []any{
		map[string]any{"type": "Moot", "status": "True", "reason": "InMoot"}}}})
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"kubectl auth can-i get moots.kubemoot.ai/moot -n team-a"}, nil)
}
