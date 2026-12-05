package discussion

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestAsk_Outcomes(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"ok":           {200, `{"conversationId":"c1"}`, ""},
		"gateway fail": {500, `boom`, "start discussion"},
		"not json":     {200, `<html>`, "parse gateway response"},
		"no id":        {200, `{}`, "no conversationId"},
	} {
		rc := listClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		id, err := Ask(ctx, rc, "demo", "hi", "")
		switch {
		case tc.want == "" && (err != nil || id != "c1"):
			t.Errorf("%s: %q, %v", name, id, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: want %q, got %v", name, tc.want, err)
		}
	}
}

func TestStreamFetchReceiptAndResuming(t *testing.T) {
	ctx := context.Background()
	sse := "id: 1\ndata: {\"type\":\"thread_found\",\"threadId\":\"t1\"}\n\nid: 2\ndata: {\"type\":\"done\",\"receipt\":{\"a\":1}}\n\n"
	rc := listClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, sse) })
	c, err := FetchReceipt(ctx, rc, "demo", "c1", nil)
	if err != nil || !c.Done || c.ThreadID != "t1" {
		t.Fatalf("FetchReceipt = %+v, %v", c, err)
	}
	r, err := StreamResuming(ctx, rc, "demo", "c1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil || !strings.Contains(string(b), "done") {
		t.Errorf("resuming read = %q, %v", b, err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}

	gone := listClient(t, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	if _, err := FetchReceipt(ctx, gone, "demo", "c1", nil); err == nil {
		t.Error("a missing stream is an error")
	}
	if _, err := StreamResuming(ctx, gone, "demo", "c1"); err == nil {
		t.Error("a missing stream cannot be resumed")
	}
}

func TestResumeBoundsRestore(t *testing.T) {
	restore := SetResumeBounds(1, time.Millisecond)
	if resumeAttempts != 1 || resumePause != time.Millisecond {
		t.Error("bounds not set")
	}
	restore()
	if resumeAttempts == 1 {
		t.Error("bounds not restored")
	}
}

func TestFetchWorkspaceAndIDs(t *testing.T) {
	ctx := context.Background()
	rc := listClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/workspace") && r.URL.Query().Get("key") == "new":
			_, _ = io.WriteString(w, "new body")
		case strings.HasSuffix(r.URL.Path, "/artifact") && r.URL.Query().Get("key") == "old":
			_, _ = io.WriteString(w, "old body")
		case r.URL.Query().Get("key") == "bad":
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	})
	for key, want := range map[string]string{"new": "new body", "old": "old body"} {
		body, err := FetchWorkspace(ctx, rc, "demo", key)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(body)
		_ = body.Close()
		if string(b) != want {
			t.Errorf("%s = %q", key, b)
		}
	}
	workspaceFailures(t, rc)
}

func workspaceFailures(t *testing.T, rc rest.Interface) {
	t.Helper()
	ctx := context.Background()
	if _, err := FetchWorkspace(ctx, rc, "demo", "none"); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("missing object: %v", err)
	}
	if _, err := FetchWorkspace(ctx, rc, "demo", "bad"); err == nil || errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("a failing gateway: %v", err)
	}
	if !IsFullID("123e4567-e89b-12d3-a456-426614174000") || IsFullID("123e") {
		t.Error("IsFullID")
	}
}

func TestStateReadsAndRejects(t *testing.T) {
	ctx := context.Background()
	ok := listClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"conversationId":"c1"}`) })
	if st, err := State(ctx, ok, "demo", "c1"); err != nil || st.ConversationID != "c1" {
		t.Errorf("State = %+v, %v", st, err)
	}
	old := listClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	if _, err := State(ctx, old, "demo", "c1"); err == nil {
		t.Error("an answer with no conversation is an error")
	}
	bad := listClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	if _, err := State(ctx, bad, "demo", "c1"); err == nil {
		t.Error("a failing gateway is an error")
	}
}

func TestCurrentRequesterHasALocalTime(t *testing.T) {
	if CurrentRequester(time.Now()).LocalDateTime == "" {
		t.Error("no local date and time")
	}
	t.Setenv("TZ", "Local")
	_ = LocalZoneName()
}
