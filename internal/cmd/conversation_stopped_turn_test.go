package cmd

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kubemoot/kmoot/internal/conversation"
)

const askedID = "11111111-1111-4111-8111-111111111111"
const askedBase = "demo-discussion/api/v1/discussions/demo"

const stoppedEvents = `data: {"type":"connected"}

data: {"type":"phase","agent":"demo-workloads","status":"gathering"}

data: {"type":"synthesis","content":"Stopped by the person who asked; this is not an answer.","outcome":"stopped"}

data: {"type":"done","outcome":"stopped"}

`

func serveAsk(s *fakeAPIServer, stream string) {
	s.setProxy(askedBase, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"conversationId": askedID})
	})
	s.setProxy(askedBase+"/"+askedID+"/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, stream)
	})
}

func TestConversationAsk_StoppedTurnIsNotAnAnswer(t *testing.T) {
	s := newFakeAPIServer(t)
	serveAsk(s, stoppedEvents)

	out, _, err := s.kmoot(t, "conversation", "ask", "demo", "gpu temperatures?", "-o", "plain")
	if err == nil || !strings.Contains(err.Error(), "stopped before the crew answered") {
		t.Fatalf("a stopped turn is not a success, got %v", err)
	}
	assertContains(t, "plain", out, "] stopped by you", "] done (stopped)", "STOPPED: Stopped by you.")
	if strings.Contains(out, "ANSWER:") || strings.Contains(out, "answer ready") {
		t.Errorf("a stopped turn is shown as an answer:\n%s", out)
	}

	out, _, err = s.kmoot(t, "conversation", "ask", "demo", "again", "-o", "json")
	if err == nil {
		t.Fatal("json: a stopped turn exits non-zero")
	}
	assertContains(t, "json", out, `"type":"result"`, `"answer":""`, `"outcome":"stopped"`, `"message":"Stopped by you.`)

	out, _, err = s.kmoot(t, "conversation", "ask", "demo", "again", "-q")
	if err == nil || out != "" {
		t.Errorf("quiet prints no answer for a stopped turn: %q, %v", out, err)
	}
}

func TestConversationWatch_AStoppedTurnWithoutSynthesis(t *testing.T) {
	s := newFakeAPIServer(t)
	s.setProxy(askedBase+"/"+askedID+"/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"done\",\"outcome\":\"stopped\"}\n\n")
	})
	out, _, err := s.kmoot(t, "conversation", "watch", "demo", askedID, "-o", "plain")
	if err == nil {
		t.Fatal("a stopped turn exits non-zero")
	}
	assertContains(t, "watch", out, "STOPPED:", "done (stopped)")
}

// A question that waits behind others shows its place instead of silence, and the line goes to
// stderr so the answer and the JSON stay clean. The stream is released only when the client polls
// a fourth time: it polls again only after it wrote the line for the position it last read, so the
// answer never lands while a position is still in flight (the finished ask cancels the poll, and a
// position read at that moment is rightly not shown: the crew has started).
func TestConversationAsk_ShowsTheQueuePosition(t *testing.T) {
	defer func(d time.Duration) { queuePollEvery = d }(queuePollEvery)
	queuePollEvery = 5 * time.Millisecond
	s := newFakeAPIServer(t)
	serveAsk(s, "")
	var polls atomic.Int32
	release := make(chan struct{})
	s.setProxy(askedBase+"/"+askedID+"/state", func(w http.ResponseWriter, _ *http.Request) {
		position := 2
		n := polls.Add(1)
		if n > 2 {
			position = 1
		}
		if n > 3 {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"conversationId": askedID, "state": "queued",
			"turns": []map[string]any{{"question": "q", "state": "queued", "queuePosition": position}}})
	})
	s.setProxy(askedBase+"/"+askedID+"/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"connected\"}\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, discussionEvents)
	})
	out, errOut, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "-o", "plain")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "stderr", errOut, conversation.QueueText(2), conversation.QueueText(1))
	if strings.Contains(out, "queued") {
		t.Errorf("the queue line is on stdout:\n%s", out)
	}
	assertContains(t, "stdout", out, "ANSWER:")
}

func TestConversationAsk_NoStateReadIsNoNoise(t *testing.T) {
	s := newFakeAPIServer(t)
	var asked string
	withGateway(s, &asked) // serves no /state: an older gateway
	_, errOut, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "-o", "plain")
	if err != nil || errOut != "" {
		t.Errorf("an older gateway runs as before: %q, %v", errOut, err)
	}
}

const allFailedEvents = `data: {"type":"connected"}

data: {"type":"finding","agent":"demo-workloads","signal":"failure","content":"no model could run"}

data: {"type":"synthesis","content":"I could not answer."}

data: {"type":"done"}

`

const agreedEvents = `data: {"type":"finding","agent":"demo-workloads","signal":"agree","content":"fine"}

data: {"type":"finding","agent":"demo-other","signal":"failure","content":"one failed"}

data: {"type":"synthesis","content":"All is well."}

data: {"type":"done"}

`

// An answer in which every agent failed exits 3 and still prints the answer; a plain answer exits 0,
// even when one agent failed.
func TestConversationAsk_EveryAgentFailedExits3(t *testing.T) {
	s := newFakeAPIServer(t)
	serveAsk(s, allFailedEvents)
	for _, mode := range []string{"plain", "json", "quiet"} {
		stderr, code := s.run(t, "conversation", "ask", "demo", "hi", "-o", mode)
		if code != exitNoAnswer || !strings.Contains(stderr, "every agent failed") {
			t.Errorf("%s: exit %d, stderr %q; want 3 and the reason", mode, code, stderr)
		}
	}
	out, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "-o", "plain")
	if err == nil || !strings.Contains(out, "I could not answer.") {
		t.Errorf("the answer is still printed: %q, %v", out, err)
	}

	serveAsk(s, agreedEvents)
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "-o", "plain"); err != nil {
		t.Errorf("a plain answer exits 0 even when one agent failed: %v", err)
	}
}
