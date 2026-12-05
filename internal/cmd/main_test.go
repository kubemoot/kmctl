package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the host's kubeconfig out of every test in the package: a test that needs a cluster
// builds its own, and one that does not must pass on a machine with no kubeconfig, as CI is.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "kmctl-cmd-test")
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
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
