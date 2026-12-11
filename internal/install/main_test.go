package install

import (
	"os"
	"testing"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// TestMain pins the name of the commands the install prints, so no test depends on the test binary's path or on whether
// kmctl is on the PATH of the machine that runs it.
func TestMain(m *testing.M) {
	selfcmd.Override = "kmctl"
	os.Exit(m.Run())
}
