package client

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func roundTrip(t *testing.T, h http.HandlerFunc) (*http.Response, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := errorBodyText{http.DefaultTransport}.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestErrorBodyText(t *testing.T) {
	cases := map[string]struct {
		handler  http.HandlerFunc
		wantBody string
		wantType string
	}{
		"a JSON error becomes its message as text": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"conversation not found"}`)
			}, "conversation not found", "text/plain; charset=utf-8"},
		"a JSON body without an error stays as it is": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"kind":"Status"}`)
			}, `{"kind":"Status"}`, "application/json"},
		"a text error is not touched": {
			func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, "404 page not found\n", "text/plain; charset=utf-8"},
		"a success is not touched": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"error":"not an error"}`)
			}, `{"error":"not an error"}`, "application/json"},
		"a whitespace message stays as it is": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":"  "}`)
			}, `{"error":"  "}`, "application/json"},
		"a body over the cap is passed on whole": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, strings.Repeat("x", maxErrorBody+10))
			}, strings.Repeat("x", maxErrorBody+10), "application/json"},
		"a JSON body that is not JSON stays as it is": {
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `oops`)
			}, "oops", "application/json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resp, body := roundTrip(t, tc.handler)
			if body != tc.wantBody || !strings.HasPrefix(resp.Header.Get("Content-Type"), tc.wantType) {
				t.Errorf("body %q type %q, want %q type %q", body, resp.Header.Get("Content-Type"), tc.wantBody, tc.wantType)
			}
		})
	}
}
