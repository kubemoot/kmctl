//go:build medium

package toolcache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Medium tier (Staging, the platforms job): the real pinned helm and kind, fetched from their publishers on the host
// platform, checked against the compiled-in checksums, run, cached, damaged and fetched again, and fetched by two
// processes at once. A Renovate version bump without new sums fails here as a ChecksumError. Run it by hand with
//
//	go test -tags medium -run Real ./internal/toolcache/
//
// The timeouts are safety nets (a first run of a fresh .exe can wait on a virus scan); every step ends on its own state.

const (
	// safetyNet bounds one fetch or one run of a fetched program.
	safetyNet = 10 * time.Minute
	// childDirEnv names the cache directory a child process fetches into (see TestMain).
	childDirEnv = "KMOOT_MEDIUM_CACHE_CHILD"
)

// TestMain turns the test binary into the second process of TestRealTwoProcessesFetchAtOnce: when childDirEnv is set it
// fetches the pinned tools into that directory, prints their paths and exits, without running any test.
func TestMain(m *testing.M) {
	if dir := os.Getenv(childDirEnv); dir != "" {
		os.Exit(fetchAll(dir))
	}
	os.Exit(m.Run())
}

func fetchAll(dir string) int {
	c, err := New()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	c.Dir = dir
	ctx, cancel := context.WithTimeout(context.Background(), safetyNet)
	defer cancel()
	for _, tool := range []string{Helm, Kind} {
		p, err := c.Path(ctx, tool)
		var unsupported *UnsupportedError
		if errors.As(err, &unsupported) {
			continue
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(p)
	}
	return 0
}

// countingTransport counts the requests that leave the cache.
type countingTransport struct {
	next http.RoundTripper
	n    *atomic.Int32
}

func (c countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.next.RoundTrip(r)
}

// realCache is a cache of the host platform in a fresh directory, and the counter of its requests.
func realCache(t *testing.T) (*Cache, *atomic.Int32) {
	t.Helper()
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	c.Dir = t.TempDir()
	var n atomic.Int32
	c.Client.Transport = countingTransport{next: c.Client.Transport, n: &n}
	return c, &n
}

// versionOf runs the fetched program's version command and returns what it printed.
func versionOf(t *testing.T, path string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), safetyNet)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s version: %v\n%s", path, err, out.String())
	}
	return out.String()
}

// pinnedHere lists the tools kmoot pins for this platform; for the others it checks the refusal that names the way on.
func pinnedHere(t *testing.T, c *Cache) []string {
	t.Helper()
	var tools []string
	for _, tool := range []string{Helm, Kind} {
		if Pinned(tool, c.GOOS, c.GOARCH) {
			tools = append(tools, tool)
			continue
		}
		_, err := c.Path(context.Background(), tool)
		var unsupported *UnsupportedError
		if !errors.As(err, &unsupported) || !strings.Contains(err.Error(), EnvName(tool)) {
			t.Errorf("%s has no pin for %s/%s: want the refusal that names %s, got %v", tool, c.GOOS, c.GOARCH, EnvName(tool), err)
		}
	}
	if len(tools) == 0 {
		t.Fatalf("nothing is pinned for %s/%s", c.GOOS, c.GOARCH)
	}
	return tools
}

func TestRealPinsFetchRunAndAreCached(t *testing.T) {
	c, requests := realCache(t)
	ctx, cancel := context.WithTimeout(context.Background(), safetyNet)
	defer cancel()
	for _, tool := range pinnedHere(t, c) {
		t.Run(tool, func(t *testing.T) {
			before := requests.Load()
			path, err := c.Path(ctx, tool)
			if err != nil {
				t.Fatalf("the fetch (a ChecksumError here means the pins and the publisher's file differ): %v", err)
			}
			if requests.Load() == before {
				t.Error("the first use fetched nothing")
			}
			if out := versionOf(t, path); !strings.Contains(out, strings.TrimPrefix(Version(tool), "v")) {
				t.Errorf("%s version prints %q, want %s", tool, out, Version(tool))
			}
			before = requests.Load()
			again, err := c.Path(ctx, tool)
			if err != nil || again != path || requests.Load() != before {
				t.Fatalf("a cache hit: path %q err %v, %d new requests", again, err, requests.Load()-before)
			}
		})
	}
}

// refetchAfterDamage damages the cached program of tool and checks the next use fetches it again and it runs.
func refetchAfterDamage(ctx context.Context, t *testing.T, c *Cache, requests *atomic.Int32, tool string) {
	t.Helper()
	path, err := c.Path(ctx, tool)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not the program"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := requests.Load()
	fresh, err := c.Path(ctx, tool)
	if err != nil || fresh != path {
		t.Fatalf("path %q err %v", fresh, err)
	}
	if requests.Load() == before {
		t.Error("a damaged cached program was used without a new fetch")
	}
	if out := versionOf(t, fresh); !strings.Contains(out, strings.TrimPrefix(Version(tool), "v")) {
		t.Errorf("after the refetch %s version prints %q", tool, out)
	}
}

func TestRealCorruptedCacheIsFetchedAgain(t *testing.T) {
	c, requests := realCache(t)
	ctx, cancel := context.WithTimeout(context.Background(), safetyNet)
	defer cancel()
	for _, tool := range pinnedHere(t, c) {
		t.Run(tool, func(t *testing.T) { refetchAfterDamage(ctx, t, c, requests, tool) })
	}
}

// Two processes fetch into one empty cache at the same moment: both succeed and the one program in the cache runs.
func TestRealTwoProcessesFetchAtOnce(t *testing.T) {
	dir := t.TempDir()
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]string, 2)
	failures := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), safetyNet)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), childDirEnv+"="+dir)
			<-start
			out, err := cmd.CombinedOutput()
			results[i], failures[i] = string(out), err
		}()
	}
	close(start)
	wg.Wait()
	for i := range results {
		if failures[i] != nil {
			t.Fatalf("process %d: %v\n%s", i, failures[i], results[i])
		}
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	c.Dir = dir
	for _, tool := range pinnedHere(t, c) {
		path, err := c.Path(context.Background(), tool)
		if err != nil {
			t.Fatalf("%s after the race: %v", tool, err)
		}
		if !strings.Contains(versionOf(t, path), strings.TrimPrefix(Version(tool), "v")) {
			t.Errorf("%s after the race does not run", tool)
		}
	}
}
