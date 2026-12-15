//go:build !windows

package cmd

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/install"
)

const signalHelperEnv = "KMOOT_SIGNAL_HELPER"

// TestSignalHelper is the child of TestSIGINTStopsAnInstallStepAndExits130: it runs the real Execute wiring (signal
// context, error report, exit code) with a command that holds a long install step.
func TestSignalHelper(t *testing.T) {
	if os.Getenv(signalHelperEnv) == "" {
		t.Skip("child process only")
	}
	f := client.NewFactory()
	root := newRootCommand(f)
	root.SetArgs([]string{"slowstep"})
	root.AddCommand(&cobra.Command{
		Use: "slowstep", Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ui := &install.UI{Plain: true, Out: cmd.OutOrStdout(), Resume: "kubectl kmoot install --context kind-kubemoot --rerun", Remove: "kubectl kmoot uninstall --context kind-kubemoot"}
			return installError(ui.Step(signalContext(cmd), 4, 8, "Installing Kubemoot", func(ctx context.Context) error {
				_, _ = os.Stdout.WriteString("READY\n")
				<-ctx.Done()
				return errors.New("signal: killed")
			}))
		},
	})
	os.Exit(executeWith(root, f))
}

// A real SIGINT during a long step ends it: the trail says who stopped it, what is left and how to go on, and the
// process exits 130.
func TestSIGINTStopsAnInstallStepAndExits130(t *testing.T) {
	c := exec.Command(os.Args[0], "-test.run=^TestSignalHelper$")
	c.Env = append(os.Environ(), signalHelperEnv+"=1")
	stdout, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	seen := waitForReady(t, c, lines)
	_ = c.Process.Signal(syscall.SIGINT)
	for l := range lines {
		seen = append(seen, l)
	}
	err = c.Wait()
	var x *exec.ExitError
	if !errors.As(err, &x) || x.ExitCode() != 130 {
		t.Fatalf("exit = %v, want 130\n%s", err, strings.Join(seen, "\n"))
	}
	out := strings.Join(seen, "\n")
	if strings.Contains(out, "Error:") {
		t.Errorf("an interrupt prints no Error line:\n%s", out)
	}
	for _, want := range []string{"Stopped during Installing Kubemoot (you pressed Ctrl-C)", "kubectl kmoot install --context kind-kubemoot --rerun", "kubectl kmoot uninstall --context kind-kubemoot"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// waitForReady reads the child's lines up to READY and returns them.
func waitForReady(t *testing.T, c *exec.Cmd, lines <-chan string) []string {
	t.Helper()
	var seen []string
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("child ended before the step started:\n%s", strings.Join(seen, "\n"))
			}
			seen = append(seen, l)
			if l == "READY" {
				return seen
			}
		case <-time.After(30 * time.Second):
			_ = c.Process.Kill()
			t.Fatal("the child never reached its step")
		}
	}
}
