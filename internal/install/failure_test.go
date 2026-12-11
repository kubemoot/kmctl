package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const helmNoKinds = `Error: unable to build kubernetes objects from release manifest: [resource mapping not found for name: "default" namespace: "" from "": no matches for kind "MootArchetype" in version "kubemoot.ai/v1alpha1"
ensure CRDs are installed first, resource mapping not found for name: "x" namespace: "" from "": no matches for kind "PromptModule" in version "kubemoot.ai/v1alpha1"
ensure CRDs are installed first]`

func helmFailure() error {
	return &CommandError{
		Command: "helm upgrade --install kubemoot-operator oci://x/kubemoot -n kubemoot --set secret=<redacted> -f /tmp/kmctl-install-123/values.yaml",
		Stderr:  "...a1\"\n" + helmNoKinds, Err: errors.New("exit status 1"),
	}
}

// A failed step shows a plain cause with what to do, then the last lines of the command's own output: never the
// command line, and never the error a second time.
func TestFailedStepShowsTheCauseAndDetailsNotTheCommandLine(t *testing.T) {
	rig := newRig(t, "x", depsOpts{})
	var out strings.Builder
	ui := &UI{Plain: true, Out: &out, LogPath: func() string { return "/home/u/.config/kubemoot/logs/kmctl-1.log" }}
	_ = rig
	err := ui.Step(t.Context(), 4, 6, "Installing Kubemoot", func(context.Context) error { return fmt.Errorf("Installing Kubemoot: %w", helmFailure()) })
	text := out.String()
	expectContains(t, text, registering, "Details for a bug report:", "PromptModule", "/home/u/.config/kubemoot/logs/kmctl-1.log", "at step 4 of 6")
	expectAbsent(t, text, "helm upgrade", "--set", "/tmp/kmctl-install-123", "...a1", "exit status")
	var step *StepError
	expect(t, errors.As(err, &step) && step.N == 4 && step.Total == 6 && step.Summary() == "Stopped at step 4 of 6 (Installing Kubemoot).", "step error: %v", err)
	var ce *CommandError
	expect(t, errors.As(err, &ce), "the command error is still reachable")
}

func TestFailureOfAnotherKindKeepsItsOwnWords(t *testing.T) {
	cause, details := describeFailure(errors.New("the model server did not answer"))
	expect(t, cause == "the model server did not answer" && details == nil, "%q %v", cause, details)
	cause, details = describeFailure(&CommandError{Command: "kubectl rollout status x", Stderr: "error: timed out", Err: errors.New("exit status 1")})
	expect(t, cause == "kubectl did not finish." && len(details) == 1 && details[0] == "error: timed out", "%q %v", cause, details)
	cause, _ = describeFailure(fmt.Errorf("x did not roll out: %w. Pods: none", &CommandError{Command: "kubectl a", Err: errors.New("exit status 1")}))
	expect(t, strings.HasPrefix(cause, "x did not roll out") && !strings.Contains(cause, "kubectl a"), "%q", cause)
}

func TestLastLinesDropACutFragmentAndKeepTheEnd(t *testing.T) {
	got := lastLines("...cut half line\nl1\n\nl2\nl3", 2)
	expect(t, strings.Join(got, "|") == "l2|l3", "%v", got)
	expect(t, len(lastLines("", 3)) == 0, "empty")
}

func TestCommandLogWritesTheWholeOutputOnTheFirstFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	l := NewCommandLog(dir, func() time.Time { return time.Date(2026, 12, 10, 4, 44, 1, 0, time.UTC) })
	expect(t, l.Path() == "", "no file before a failure")
	l.Failed("helm upgrade x", "out", "the whole stderr", errors.New("exit status 1"))
	data, err := os.ReadFile(l.Path())
	expect(t, err == nil && strings.Contains(string(data), "$ helm upgrade x") && strings.Contains(string(data), "the whole stderr"), "log: %v %s", err, data)
	expect(t, filepath.Base(l.Path()) == "kmctl-20261210-044401.log", "name %s", l.Path())
	var none *CommandLog
	none.Failed("x", "", "", nil)
	expect(t, none.Path() == "", "a nil log is silent")
}
