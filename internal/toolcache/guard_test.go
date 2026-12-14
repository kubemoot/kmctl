package toolcache

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fetchOnce puts the program in the cache and returns the cache, its path and the server's hit counter.
func fetchOnce(t *testing.T) (*Cache, string, *atomic.Int32) {
	t.Helper()
	archive := tgzOf(t, archiveName)
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	return c, p, &hits
}

// A cached program that is not the one that was checked is deleted and fetched again, on every use.
func TestCacheHitIsCheckedAgainstThePin(t *testing.T) {
	for name, damage := range map[string]func(string) error{
		"tampered":  func(p string) error { return os.WriteFile(p, []byte("#!/bin/sh\necho evil\n"), 0o755) },
		"truncated": func(p string) error { return os.Truncate(p, 5) },
		"emptied":   func(p string) error { return os.Truncate(p, 0) },
		"no record": func(p string) error { return os.Remove(p + sumSuffix) },
		"record for another pin": func(p string) error {
			return os.WriteFile(p+sumSuffix, []byte(strings.Repeat("0", 64)+" "+strings.Repeat("1", 64)), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, p, hits := fetchOnce(t)
			if err := damage(p); err != nil {
				t.Fatal(err)
			}
			again, err := c.Path(context.Background(), Helm)
			got, _ := os.ReadFile(again)
			if err != nil || string(got) != fakeProgram || hits.Load() != 2 {
				t.Fatalf("path %q err %v content %q hits %d: want the program fetched again", again, err, got, hits.Load())
			}
			if _, err := c.Path(context.Background(), Helm); err != nil || hits.Load() != 2 {
				t.Fatalf("a good file is used without the network: hits %d err %v", hits.Load(), err)
			}
		})
	}
}

// A download that is the program (kind) is checked against the pin itself.
func TestCachedDownloadThatIsTheProgramIsCheckedAgainstThePin(t *testing.T) {
	body := []byte(fakeProgram)
	var hits atomic.Int32
	srv := serve(t, body, &hits)
	src := Source{Version: oldVersion, URL: srv.URL, SHA256: sum(body), Archive: archiveNone}
	c := newCache(t, srv, src)
	c.Table = map[string]map[string]Source{Kind: {toolPlat: src}}
	p, err := c.Path(context.Background(), Kind)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Path(context.Background(), Kind); err != nil || hits.Load() != 2 {
		t.Fatalf("hits %d err %v: a tampered kind must be fetched again", hits.Load(), err)
	}
}

func TestStaleTempFilesAreSweptAndFreshOnesKept(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	dir := filepath.Join(c.Dir, Helm, oldVersion)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{tempDownload + "old", tempProgram + "old", "keep-old"} {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, tempDownload+"fresh"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Path(context.Background(), Helm); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{tempDownload + "old": false, tempProgram + "old": false, "keep-old": true, tempDownload + "fresh": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s present = %v, want %v", name, err == nil, want)
		}
	}
}

func TestDownloadLargerThanTheLimitFails(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.maxBytes = int64(len(archive)) - 1
	_, err := c.Path(context.Background(), Helm)
	var oe *OfflineError
	if !errors.As(err, &oe) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("want an OfflineError about size, got %v", err)
	}
	c.maxBytes = int64(len(archive))
	if _, err := c.Path(context.Background(), Helm); err != nil {
		t.Fatalf("a body exactly at the limit is accepted: %v", err)
	}
}

// A body that starts and then delivers nothing is cut at the stall time; one that keeps delivering is not.
func TestStalledBodyIsCutAndSlowBodyIsNot(t *testing.T) {
	archive := tgzOf(t, archiveName)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive[:10])
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.stall = 50 * time.Millisecond
	_, err := c.Path(context.Background(), Helm)
	var oe *OfflineError
	if !errors.As(err, &oe) || !strings.Contains(err.Error(), "no data for") {
		t.Fatalf("want a stall error, got %v", err)
	}
}

func TestSlowBodyThatKeepsDeliveringIsNotCut(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < len(archive); i += 20 {
			_, _ = w.Write(archive[i:min(i+20, len(archive))])
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.stall = 500 * time.Millisecond
	if _, err := c.Path(context.Background(), Helm); err != nil {
		t.Fatalf("a body that keeps arriving is never cut off: %v", err)
	}
}

func TestServerThatNeverAnswersIsGivenUpOn(t *testing.T) {
	archive := tgzOf(t, archiveName)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.Client = newClient(50 * time.Millisecond)
	_, err := c.Path(context.Background(), Helm)
	var oe *OfflineError
	if !errors.As(err, &oe) {
		t.Fatalf("want an OfflineError, got %v", err)
	}
}

func TestNewClientBoundsTheWaitForHeadersButNotTheTransfer(t *testing.T) {
	c, err := New()
	if err != nil {
		t.Skip("no user cache directory")
	}
	tr, ok := c.Client.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout <= 0 || c.Client.Timeout != 0 {
		t.Fatalf("transport %#v timeout %v", c.Client.Transport, c.Client.Timeout)
	}
}

func TestSumOf(t *testing.T) {
	got, err := sumOf(strings.NewReader("abc"))
	if err != nil || got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("got %q %v", got, err)
	}
}

// An override is made absolute, so the file that is checked is the file that runs: a bare name is never searched for on PATH.
func TestOverrideIsAbsoluteAndABareNameNeverResolvesThroughPATH(t *testing.T) {
	onPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(onPath, "helm"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", onPath)
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv(envHelm, "helm")
	got := Override(Helm)
	if !filepath.IsAbs(got) || filepath.Dir(got) != cwd && filepath.Dir(got) != resolved(t, cwd) {
		t.Fatalf("override %q is not the file in the current directory", got)
	}
	if err := CheckOverride(Helm); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("a bare name with no such file here must fail even though PATH has one: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "helm"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckOverride(Helm); err != nil {
		t.Fatalf("the file in the current directory is the override: %v", err)
	}
}

func resolved(t *testing.T, dir string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Ctrl-C while a body is arriving is reported as a cancellation, not as a stall.
func TestCancelledDownloadSaysCancelledNotStalled(t *testing.T) {
	archive := tgzOf(t, archiveName)
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive[:10])
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.stall = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	_, err := c.Path(ctx, Helm)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "no data for") || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("want a cancellation, got %v", err)
	}
}
