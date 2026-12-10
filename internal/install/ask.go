package install

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The first question the installed crew is asked, and how long the install waits for the answer. The
// timeout is a safety net: the stream ends on the crew's synthesis, not on the clock.
const (
	firstQuestion = "What is the capital of France? Answer in one sentence."
)

// ask puts one question to the installed crew through the namespace's door (the API server's service
// proxy, so the only credential is the kubeconfig in use), waits for the discussion to reach its
// synthesis, and keeps the answer for the summary.
func (r *run) ask(ctx context.Context) error {
	proxy := fmt.Sprintf("/api/v1/namespaces/%s/services/moot-door:80/proxy/api/v1/discussions/%s", crewNamespace, crewName)
	body, err := json.Marshal(map[string]string{"message": firstQuestion})
	if err != nil {
		return err
	}
	var started string
	err = r.retry(func() error {
		var e error
		started, e = r.kubectl.Run(ctx, string(body), toolKubectl, "create", "--raw", proxy, "-f", "-")
		return e
	})
	if err != nil {
		return fmt.Errorf("could not start the discussion (the crew's door did not answer): %w", err)
	}
	var conversation struct {
		ID string `json:"conversationId"`
	}
	if err := json.Unmarshal([]byte(started), &conversation); err != nil || conversation.ID == "" {
		return fmt.Errorf("the door's answer has no conversation id: %q", strings.TrimSpace(started))
	}
	streamCtx, cancel := context.WithTimeout(ctx, r.in.O.askTimeout())
	defer cancel()
	stream, err := r.kubectl.Run(streamCtx, "", toolKubectl, "get", "--raw", proxy+"/"+conversation.ID+"/stream")
	if err != nil {
		return fmt.Errorf("could not read the crew's answer (the gateway was unreachable, or it took longer than %s; raise --ask-timeout): %w", r.in.O.askTimeout(), err)
	}
	r.answer, err = synthesis(stream)
	return err
}

// synthesis reads the server-sent events of a discussion: one JSON object per "data:" line, the event
// kind in its "type" field. It returns the synthesis, or says why there is none.
func synthesis(stream string) (string, error) {
	var answer string
	sc := bufio.NewScanner(strings.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type    string `json:"type"`
			Content string `json:"content"`
			Error   string `json:"error"`
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			continue
		}
		switch event.Type {
		case "synthesis":
			answer = event.Content
		case "error":
			return "", fmt.Errorf("discussion error: %s", event.Error)
		}
	}
	switch {
	case answer == "":
		return "", errors.New("no synthesis received: the crew did not answer")
	case strings.HasPrefix(answer, "The discussion could not be started"):
		return "", errors.New("the gateway could not start the discussion")
	}
	return answer, nil
}
