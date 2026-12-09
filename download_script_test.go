package main

import (
	"os/exec"
	"testing"
)

// CI runs `go test ./...`, so the shell tests of the download script run here with it.
func TestDownloadScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	out, err := exec.Command(sh, "scripts/download-kmctl.test.sh").CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/download-kmctl.test.sh failed: %v\n%s", err, out)
	}
}
