package clierr

import (
	"os"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// TestMain fixes the command name the printed commands start with, so no test depends on the PATH.
func TestMain(m *testing.M) {
	selfcmd.Override = "kmctl"
	os.Exit(m.Run())
}

func TestWriteNamesTheRunningBinaryInTheHint(t *testing.T) {
	selfcmd.Override = `/opt/kmctl-125`
	defer func() { selfcmd.Override = "kmctl" }()
	var b strings.Builder
	_ = Write(&b, &Error{Message: "no crew", Hint: "See them with: kmctl crew list -n x"}, Format{})
	if !strings.Contains(b.String(), "Hint: See them with: /opt/kmctl-125 crew list -n x") {
		t.Errorf("hint = %q", b.String())
	}
}
