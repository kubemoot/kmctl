package client

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"k8s.io/client-go/rest"
)

// warningWriter renders the Warning headers an API server sends as "warning: ..." lines, once
// each, instead of the raw klog line client-go's default handler writes.
type warningWriter struct {
	mu   sync.Mutex
	out  io.Writer
	seen map[string]bool
}

// NewWarningHandler returns a rest.WarningHandler that writes each distinct warning to out as
// "warning: <text>".
func NewWarningHandler(out io.Writer) rest.WarningHandler {
	return &warningWriter{out: out, seen: map[string]bool{}}
}

// HandleWarningHeader implements rest.WarningHandler. Only a 299 warning is a message for the person.
func (w *warningWriter) HandleWarningHeader(code int, _ string, text string) {
	text = strings.TrimSpace(text)
	if code != 299 || text == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen[text] {
		return
	}
	w.seen[text] = true
	_, _ = fmt.Fprintf(w.out, "warning: %s\n", text)
}
