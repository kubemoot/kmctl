package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// StepError is the failure of a numbered step, which the trail has already shown in full: the command line prints
// it as one short line, not a second time.
type StepError struct {
	N, Total int
	Label    string
	Err      error
}

// Error is the underlying error's text, so code that reads the failure sees what went wrong.
func (e *StepError) Error() string { return e.Err.Error() }

// Unwrap lets errors.Is and errors.As see the underlying error.
func (e *StepError) Unwrap() error { return e.Err }

// Summary is the one line the command prints after the trail.
func (e *StepError) Summary() string {
	return fmt.Sprintf("Stopped at step %d of %d (%s).", e.N, e.Total, e.Label)
}

// detailLines is how many of a failed command's last lines go under "Details for a bug report".
const detailLines = 5

// registering is the cause of the CRD race: Kubernetes had not yet served the kinds helm's templates use.
const registering = "Kubernetes had not finished registering Kubemoot's resource types. Run the install again."

var punctuation = regexp.MustCompile(`\s*:\s*\.`)

// describeFailure splits a failure into the plain cause with what to do, and the last meaningful lines of the
// failed command's own output. Neither holds the command line: that goes to the log.
func describeFailure(err error) (cause string, details []string) {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return strings.TrimSpace(err.Error()), nil
	}
	details = lastLines(ce.Stderr, detailLines)
	if friendly := friendlyCause(ce.Stderr); friendly != "" {
		return friendly, details
	}
	rest := strings.Replace(err.Error(), ce.Error(), "", 1)
	rest = strings.Trim(punctuation.ReplaceAllString(rest, "."), " :")
	if rest == "" {
		tool, _, _ := strings.Cut(ce.Command, " ")
		rest = tool + " did not finish."
	}
	return rest, details
}

// friendlyCause says in plain words what a known failure of a command means; "" for any other.
func friendlyCause(stderr string) string {
	s := strings.ToLower(stderr)
	if strings.Contains(s, "no matches for kind") || strings.Contains(s, "ensure crds are installed first") {
		return registering
	}
	return ""
}

// lastLines are the last n non-empty lines of text, without a first line cut off by the tail of the output.
func lastLines(text string, n int) []string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "...") {
		if _, rest, ok := strings.Cut(text, "\n"); ok {
			text = rest
		} else {
			text = strings.TrimPrefix(text, "...")
		}
	}
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// failureText is what the trail prints under a failed step: the cause with what to do, the details for a bug report,
// and where the full command and output were written.
func (u *UI) failureText(err error) string {
	return u.failureWords(err, "")
}

// failureWords is failureText for the step with this label (the words of a stop by a signal name it).
func (u *UI) failureWords(err error, label string) string {
	cause, details := describeFailure(err)
	if errors.Is(err, ErrStopped) {
		cause, details = "Stopped during "+label+" (you pressed Ctrl-C)", nil
	}
	text := cause
	if len(details) > 0 {
		text += "\n\nDetails for a bug report:"
		for _, l := range details {
			text += "\n  " + l
		}
	}
	if u.Resume != "" {
		text += "\n\nThe cluster is left in place. To go on: " + u.Resume + ". Images already downloaded stay on the cluster and are not fetched again."
		if u.Remove != "" {
			text += " To remove what the install made: " + u.Remove + "."
		}
	}
	if u.LogPath != nil {
		if path := u.LogPath(); path != "" {
			text += "\n\nThe full command and its output: " + path
		}
	}
	return text
}

// CommandLog records the commands that failed, with their whole output, in a file made when the first one fails.
type CommandLog struct {
	dir  string
	now  func() time.Time
	mu   sync.Mutex
	path string
}

// NewCommandLog logs under dir (created when needed).
func NewCommandLog(dir string, now func() time.Time) *CommandLog {
	return &CommandLog{dir: dir, now: now}
}

// Path is the log file, "" until something was written.
func (l *CommandLog) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

// Failed appends a failed command and its output.
func (l *CommandLog) Failed(command, stdout, stderr string, err error) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path == "" {
		if os.MkdirAll(l.dir, 0o700) != nil {
			return
		}
		l.path = filepath.Join(l.dir, "kmctl-"+l.now().Format("20060102-150405")+".log")
	}
	f, openErr := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if openErr != nil {
		return
	}
	defer func() { _ = f.Close() }()
	out := "(not logged: it can hold secrets)"
	if !readsSecrets(command) {
		out = redact(strings.TrimSpace(stdout))
	}
	_, _ = fmt.Fprintf(f, "%s\n$ %s\n%s\n--- stdout\n%s\n--- stderr\n%s\n\n", l.now().Format(time.RFC3339), redact(command), redact(err.Error()), out, redact(strings.TrimSpace(stderr)))
}
