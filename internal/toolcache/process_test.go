package toolcache

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

const (
	helperEnv     = "KMOOT_TOOLCACHE_HELPER"
	helperURLEnv  = "KMOOT_TOOLCACHE_HELPER_URL"
	helperSumEnv  = "KMOOT_TOOLCACHE_HELPER_SUM"
	helperSyncEnv = "KMOOT_TOOLCACHE_HELPER_SYNC"
	helperIDEnv   = "KMOOT_TOOLCACHE_HELPER_ID"
	// helperSafetyNet bounds a wait for the other process; the waits end on state, this only stops a hang.
	helperSafetyNet = 2 * time.Minute
)

// TestHelperFetchProcess is the second and third process of TestTwoProcessesFetchAtOnce: it runs only when the parent
// sets helperEnv, fetches helm into that cache directory, reads the program back and exits 0 when it is the good one.
func TestHelperFetchProcess(t *testing.T) {
	dir := os.Getenv(helperEnv)
	if dir == "" {
		t.Skip("helper process of TestTwoProcessesFetchAtOnce")
	}
	src := Source{Version: oldVersion, URL: os.Getenv(helperURLEnv), SHA256: os.Getenv(helperSumEnv), Archive: archiveTgz, Member: archiveName}
	c := &Cache{Dir: dir, Client: http.DefaultClient, GOOS: goosLinux, GOARCH: archAMD64, allowHTTP: true,
		Table: map[string]map[string]Source{Helm: {toolPlat: src}}}
	// Tell the parent this process is about to fetch.
	if err := os.WriteFile(filepath.Join(os.Getenv(helperSyncEnv), "ready-"+os.Getenv(helperIDEnv)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperSafetyNet)
	defer cancel()
	p, err := c.Path(ctx, Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != fakeProgram {
		t.Fatalf("program %q read error %v", got, err)
	}
}

// waitFor polls cond until it holds; the deadline only stops a hang.
func waitFor(cond func() bool) bool {
	for deadline := time.Now().Add(helperSafetyNet); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return false
}

func TestTwoProcessesFetchAtOnce(t *testing.T) {
	archive := tgzOf(t, archiveName)
	syncDir := t.TempDir()
	var hits atomic.Int32
	// The download is held until both processes announced themselves, so the two fetches overlap.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		waitFor(func() bool {
			ready, _ := filepath.Glob(filepath.Join(syncDir, "ready-*"))
			return len(ready) == 2
		})
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	cacheDir := t.TempDir()

	var cmds []*exec.Cmd
	var outs []*bytes.Buffer
	for i := range 2 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperFetchProcess$")
		cmd.Env = append(os.Environ(), helperEnv+"="+cacheDir, helperURLEnv+"="+srv.URL, helperSumEnv+"="+sum(archive),
			helperSyncEnv+"="+syncDir, fmt.Sprintf("%s=%d", helperIDEnv, i))
		out := &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// A child still waiting when the test ends (a failed start of the other one) must not block srv.Close.
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		cmds, outs = append(cmds, cmd), append(outs, out)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("process %d: %v\n%s", i, err, outs[i].String())
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("want one download for two processes, got %d", n)
	}
	left, _ := os.ReadDir(filepath.Join(cacheDir, Helm, oldVersion))
	if len(left) != 2 {
		t.Fatalf("want exactly the program and its record, found %v", left)
	}
}
