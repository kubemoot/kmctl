package cmd

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// TestMain keeps the host's kubeconfig out of every test in the package: a test that needs a cluster
// builds its own, and one that does not must pass on a machine with no kubeconfig, as CI is.
//
// It also makes a test's injected stdin (SetIn with a reader) stand for a person at a terminal, and
// clears CI, so the tests that feed answers keep working. A test of the no-terminal paths gives the
// command an *os.File that is not a terminal, such as the null device, as a script's stdin is.
func TestMain(m *testing.M) {
	realIsTerminalReader = isTerminalReader
	isTerminalReader = func(r io.Reader) bool { _, isFile := r.(*os.File); return !isFile }
	if err := os.Unsetenv("CI"); err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "kmoot-cmd-test")
	if err != nil {
		panic(err)
	}
	empty := filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		panic(err)
	}
	if err := os.Setenv("KUBECONFIG", empty); err != nil {
		panic(err)
	}
	selfcmd.Override = "kubectl kmoot"
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// realIsTerminalReader is the check the program uses, kept for the tests of it.
var realIsTerminalReader func(io.Reader) bool
