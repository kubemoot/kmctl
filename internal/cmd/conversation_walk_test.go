package cmd

import (
	"net/http"
	"strings"
	"testing"
)

// The door answers a refusal as JSON, {"error": "..."}, as the discussion gateway does.
func serveDoorError(s *fakeAPIServer, key string, code int, message string) *int {
	calls := new(int)
	s.setProxy(key, func(w http.ResponseWriter, _ *http.Request) {
		*calls++
		writeJSON(w, code, map[string]string{"error": message})
	})
	return calls
}

func TestConversationList_AllRefusedByTheDoorSaysWhatIsNeeded(t *testing.T) {
	for name, code := range map[string]int{"404": http.StatusNotFound, "403": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			s := newFakeAPIServer(t)
			s.add("crews", contextNS, "demo", nil)
			serveDoorError(s, gwBase, code, "conversation not found")
			stderr, exit := s.run(t, "conversation", "list", "demo", "--all", "--reason", "review")
			wantInStderr(t, stderr, exit, []string{"refused to list the conversations of other callers", "list on crews/conversations"},
				[]string{"was not found in namespace", "older than"})
		})
	}
}

func TestConversationList_AllRefusalNamesTheMootDoor(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	serveDoorError(s, "moot-door/api/v1/discussions/demo", http.StatusNotFound, "conversation not found")
	stderr, exit := s.run(t, "conversation", "list", "demo", "--all", "--reason", "review")
	wantInStderr(t, stderr, exit, []string{`the Moot door of namespace "team-a" refused to list`}, nil)
}

func TestConversationList_AllWithoutAReasonIsRefusedBeforeAnyCall(t *testing.T) {
	s := newFakeAPIServer(t)
	calls := serveDoorError(s, gwBase, http.StatusOK, "unused")
	for _, reason := range [][]string{nil, {"--reason", "  "}} {
		_, _, err := s.kmoot(t, append([]string{"conversation", "list", "demo", "--all"}, reason...)...)
		if err == nil || !strings.Contains(err.Error(), "--reason") {
			t.Errorf("--all with reason %q: want an error naming --reason, got %v", reason, err)
		}
	}
	if *calls != 0 {
		t.Errorf("the door was called %d time(s) before the reason was checked", *calls)
	}
}

func TestConversationGet_AnotherCallersConversationIsNotAMissingRoute(t *testing.T) {
	s := newFakeAPIServer(t)
	serveDoorError(s, stateBase, http.StatusNotFound, "conversation not found")
	_, _, err := s.kmoot(t, "conversation", "get", "demo", convID)
	text := errorText(err)
	assertContains(t, "not yours", text, "no conversation with that id that you may see")
	if strings.Contains(text, "no state read") || strings.Contains(text, "older than this kmoot") {
		t.Errorf("a conversation that is not the caller's blamed the version:\n%s", text)
	}
}

func TestConversationGet_MissingRouteBlamesTheVersion(t *testing.T) {
	s := newFakeAPIServer(t)
	s.setProxy(stateBase, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	_, _, err := s.kmoot(t, "conversation", "get", "demo", convID)
	assertContains(t, "missing route", errorText(err), "has no state read", "older than this kmoot")
}

func TestConversationGet_MissingRouteNamesTheMootDoor(t *testing.T) {
	s := newFakeAPIServer(t)
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	s.setProxy("moot-door/"+strings.TrimPrefix(stateBase, "demo-discussion/"), func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	_, _, err := s.kmoot(t, "conversation", "get", "demo", convID)
	assertContains(t, "moot door", errorText(err), `the Moot door of namespace "team-a" has no state read`)
}

func TestConversationAsk_DoorRefusalNamesTheMootDoor(t *testing.T) {
	s, _ := gatewayWithHeaders(t)
	s.add("crews", contextNS, "demo", nil)
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	serveDoorError(s, "moot-door/api/v1/discussions/demo", http.StatusForbidden, "no")
	stderr, exit := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, exit, []string{`the Moot door of namespace "team-a" refused your identity`}, nil)
}

func TestConversationList_AllOnAMissingRouteIsNotARefusal(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	s.setProxy(gwBase, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	stderr, exit := s.run(t, "conversation", "list", "demo", "--all", "--reason", "review")
	wantInStderr(t, stderr, exit, []string{`the Moot door of namespace "team-a" was not found`}, []string{"refused to list"})
}
