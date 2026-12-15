package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/toolcache"
)

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// helmArchive is a tgz holding the program at linux-amd64/helm.
func helmArchive(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "linux-amd64/helm", Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// rig serves a helm archive and a kind binary over TLS and returns a cache pinned to them.
func rig(t *testing.T, kindSum string) (*toolcache.Cache, *httptest.Server) {
	t.Helper()
	helm := helmArchive(t, "helm program")
	kind := []byte("kind program")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/helm.tgz":
			_, _ = w.Write(helm)
		case "/kind":
			_, _ = w.Write(kind)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	if kindSum == "" {
		kindSum = sum(kind)
	}
	cache := &toolcache.Cache{
		Dir: t.TempDir(), Client: srv.Client(), GOOS: "linux", GOARCH: "amd64",
		Table: map[string]map[string]toolcache.Source{
			toolcache.Helm: {"linux/amd64": {Version: "v1", URL: srv.URL + "/helm.tgz", SHA256: sum(helm), Archive: "tgz", Member: "linux-amd64/helm"}},
			toolcache.Kind: {"linux/amd64": {Version: "v1", URL: srv.URL + "/kind", SHA256: kindSum}},
		},
	}
	return cache, srv
}

func TestLinkFetchesAndLinksBothTools(t *testing.T) {
	cache, _ := rig(t, "")
	dir := filepath.Join(t.TempDir(), "bin")
	if err := link(t.Context(), cache, dir); err != nil {
		t.Fatalf("link: %v", err)
	}
	for tool, want := range map[string]string{"helm": "helm program", "kind": "kind program"} {
		got, err := os.ReadFile(filepath.Join(dir, tool))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", tool, got, err)
		}
	}
	// A second run replaces the links and fetches nothing new.
	if err := link(t.Context(), cache, dir); err != nil {
		t.Fatalf("second link: %v", err)
	}
}

func TestLinkRefusesADownloadThatDoesNotMatchItsPin(t *testing.T) {
	cache, _ := rig(t, strings.Repeat("0", 64))
	dir := t.TempDir()
	err := link(t.Context(), cache, dir)
	var bad *toolcache.ChecksumError
	if !errors.As(err, &bad) {
		t.Fatalf("want a checksum error, got %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(dir, "kind")); statErr == nil {
		t.Error("a refused download was linked")
	}
}

func TestLinkReportsAnUnreachableServer(t *testing.T) {
	cache, srv := rig(t, "")
	srv.Close()
	err := link(t.Context(), cache, t.TempDir())
	var off *toolcache.OfflineError
	if !errors.As(err, &off) {
		t.Fatalf("want an offline error, got %v", err)
	}
}

func TestLinkRefusesAMachineWithNoPin(t *testing.T) {
	cache, _ := rig(t, "")
	cache.GOARCH = "s390x"
	var unsupported *toolcache.UnsupportedError
	if err := link(t.Context(), cache, t.TempDir()); !errors.As(err, &unsupported) {
		t.Fatalf("want an unsupported error, got %v", err)
	}
}

func TestRunExitCodes(t *testing.T) {
	cache, _ := rig(t, "")
	mk := func() (*toolcache.Cache, error) { return cache, nil }
	var out bytes.Buffer
	if code := run(t.Context(), nil, mk, &out); code != 64 || !strings.Contains(out.String(), "usage") {
		t.Errorf("no argument: %d %q", code, out.String())
	}
	if code := run(t.Context(), []string{t.TempDir()}, mk, &out); code != 0 {
		t.Errorf("a good run: %d %q", code, out.String())
	}
	out.Reset()
	if code := run(t.Context(), []string{t.TempDir()}, func() (*toolcache.Cache, error) { return nil, errors.New("no cache dir") }, &out); code != 1 || !strings.Contains(out.String(), "no cache dir") {
		t.Errorf("no cache: %d %q", code, out.String())
	}
}
