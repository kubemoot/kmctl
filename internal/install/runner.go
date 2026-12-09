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
		return stdout.String(), &CommandError{
			Command: strings.Join(append([]string{name}, args...), " "),
			Stderr:  tail(stderr.String(), 600),
			Err:     err,
		}
	}
	return stdout.String(), nil
}

// WithKubeconfig implements Runner.
func (r *ExecRunner) WithKubeconfig(path string) Runner { return &ExecRunner{kubeconfig: path} }

// tail is the last max bytes of s, trimmed.
func tail(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) > limit {
		s = "..." + s[len(s)-limit:]
	}
	return s
}
