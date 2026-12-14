package conversation

import (
	"os"
	"testing"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// TestMain fixes the command name the printed commands start with, so no test depends on the PATH.
func TestMain(m *testing.M) {
	selfcmd.Override = "kubectl kmoot"
	os.Exit(m.Run())
}

// selfcmdOverride sets the command name to a path and returns the restore.
func selfcmdOverride() func() {
	selfcmd.Override = `C:\My Tools\kmoot.exe`
	return func() { selfcmd.Override = "kubectl kmoot" }
}
