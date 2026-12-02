package client

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"k8s.io/client-go/rest"
)

// maxErrorBody bounds how much of an error reply is read to find the gateway's message.
const maxErrorBody = 64 << 10

// surfaceGatewayErrors makes the gateway's own words reach the error. The gateway answers a
// refusal as JSON, {"error": "<message>"}, and client-go keeps the body of an error reply only
// when it is plain text; kmctl tells a refused conversation from a missing route by what the
// gateway said, so an error reply's message is handed to client-go as plain text.
func surfaceGatewayErrors(cfg *rest.Config) {
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper { return errorBodyText{rt} })
}

type errorBodyText struct{ next http.RoundTripper }

func (e errorBodyText) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := e.next.RoundTrip(r)
	if err != nil || resp.StatusCode < http.StatusBadRequest || !isJSON(resp.Header.Get("Content-Type")) {
		return resp, err
	}
	head, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if readErr != nil {
		_ = resp.Body.Close()
		return nil, readErr
	}
	var reply struct {
		Error string `json:"error"`
	}
	if text := extractError(head, &reply); text != "" {
		_ = resp.Body.Close()
		resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
		resp.Header.Del("Content-Length")
		resp.ContentLength = int64(len(text))
		resp.Body = io.NopCloser(strings.NewReader(text))
		return resp, nil
	}
	// Not a gateway error message: hand the body back as it came, with what was read put back.
	resp.Body = readCloser{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	return resp, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

func extractError(head []byte, reply *struct {
	Error string `json:"error"`
}) string {
	if json.Unmarshal(head, reply) != nil {
		return ""
	}
	return strings.TrimSpace(reply.Error)
}

func isJSON(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && mt == "application/json"
}
