// Package install is the logic behind `kmctl install` and `kmctl uninstall`: the questions, the
// memory check, the host model server detection, the install steps and the record of what they
// create. Everything that touches the machine (commands, files, HTTP, the cluster) is behind a
// small interface in Deps, so the decisions are tested once with fakes.
package install

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// Runner runs an external command (kubectl, helm, kind, docker) and returns what it printed.
type Runner interface {
	// Run runs name with args, feeding stdin when it is not empty.
	Run(ctx context.Context, stdin, name string, args ...string) (string, error)
	// WithKubeconfig returns a Runner whose commands use only the kubeconfig at path, so the
	// user's own kubeconfig and current context are never touched.
	WithKubeconfig(path string) Runner
}

// CommandError is a command that failed, with the end of what it said on stderr.
type CommandError struct {
	Command string
	Stderr  string
	Err     error
}

func (e *CommandError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s: %v", e.Command, e.Err)
	}
	return fmt.Sprintf("%s: %v: %s", e.Command, e.Err, e.Stderr)
}

// Unwrap lets errors.Is and errors.As see the exec error.
func (e *CommandError) Unwrap() error { return e.Err }

// ExecRunner runs real commands.
type ExecRunner struct {
	kubeconfig string
	// Log, when set, gets every command that fails, with its whole output.
	Log *CommandLog
}

// Run implements Runner.
func (r *ExecRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = os.Environ()
	if r.kubeconfig != "" {
		cmd.Env = append(cmd.Env, "KUBECONFIG="+r.kubeconfig)
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		command := redactSets(strings.Join(append([]string{name}, args...), " "))
		r.Log.Failed(command, stdout.String(), stderr.String(), err)
		return stdout.String(), &CommandError{Command: command, Stderr: tail(stderr.String(), 600), Err: err}
	}
	return stdout.String(), nil
}

// WithKubeconfig implements Runner.
func (r *ExecRunner) WithKubeconfig(path string) Runner {
	return &ExecRunner{kubeconfig: path, Log: r.Log}
}

// tail is the last max bytes of s, trimmed.
func tail(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) > limit {
		s = "..." + s[len(s)-limit:]
	}
	return s
}

// exists runs a read command and says whether it succeeded: the one existence probe the install and
// the uninstall share.
func exists(ctx context.Context, r Runner, name string, args ...string) bool {
	_, err := r.Run(ctx, "", name, args...)
	return err == nil
}

func namespaceExists(ctx context.Context, r Runner, ns string) bool {
	return exists(ctx, r, toolKubectl, "get", "namespace", ns)
}

func releaseExists(ctx context.Context, r Runner, name, ns string) bool {
	return exists(ctx, r, toolHelm, "status", name, "-n", ns)
}

func crdExists(ctx context.Context, r Runner, name string) bool {
	return exists(ctx, r, toolKubectl, "get", "crd", name)
}

func secretExists(ctx context.Context, r Runner, ns, name string) bool {
	return exists(ctx, r, toolKubectl, "get", "secret", name, "-n", ns)
}

var setRe = regexp.MustCompile(`(--set(?:-string|-file|-json|-literal)?[= ])([^\s=]+)=\S*`)

// redactSets hides the value of every --set pair in a command line a message may show: a value can be a
// password or a token.
func redactSets(line string) string { return setRe.ReplaceAllString(line, "${1}${2}=<redacted>") }
