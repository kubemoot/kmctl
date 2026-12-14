package toolcache

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	fakeProgram = "#!/bin/sh\necho fake\n"
	toolPlat    = "linux/amd64"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func tgzOf(t *testing.T, member string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: member, Mode: 0o755, Size: int64(len(fakeProgram)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write([]byte(fakeProgram))
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func newCache(t *testing.T, srv *httptest.Server, src Source) *Cache {
	t.Helper()
	return &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: "linux", GOARCH: "amd64",
		Table: map[string]map[string]Source{Helm: {toolPlat: src}}}
}

func serve(t *testing.T, body []byte, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func helmSrc(url string, archive []byte) Source {
	return Source{Version: "v1", URL: url, SHA256: sum(archive), Archive: archiveTgz, Member: "linux-amd64/helm"}
}

func TestGoodDownloadExtractsAndCacheHitSkipsNetwork(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	st, _ := os.Stat(p)
	if string(got) != fakeProgram || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("program %q mode %v", got, st.Mode())
	}
	if _, err := c.Path(context.Background(), Helm); err != nil || hits.Load() != 1 {
		t.Fatalf("cache hit went to the network: hits=%d err=%v", hits.Load(), err)
	}
}

func TestBadChecksumDeletesDownloadAndFails(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	src := helmSrc(srv.URL, archive)
	src.SHA256 = strings.Repeat("0", 64)
	c := newCache(t, srv, src)
	_, err := c.Path(context.Background(), Helm)
	var ce *ChecksumError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("want ChecksumError, got %v", err)
	}
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, "v1"))
	if len(left) != 0 {
		t.Fatalf("files left after a mismatch: %v", left)
	}
}

func TestInterruptedDownloadFailsAndLeavesNothing(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100000")
		_, _ = w.Write(archive[:10])
	}))
	t.Cleanup(srv.Close)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	_, err := c.Path(context.Background(), Helm)
	var oe *OfflineError
	if !errors.As(err, &oe) {
		t.Fatalf("want OfflineError, got %v", err)
	}
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, "v1"))
	if len(left) != 0 {
		t.Fatalf("files left after an interrupted download: %v", left)
	}
}

func TestNoNetworkNamesURLAndDestination(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	srv := serve(t, archive, new(atomic.Int32))
	url := srv.URL
	srv.Close()
	c := newCache(t, srv, helmSrc(url, archive))
	_, err := c.Path(context.Background(), Helm)
	if err == nil || !strings.Contains(err.Error(), url) || !strings.Contains(err.Error(), filepath.Join(c.Dir, Helm, "v1", Helm)) {
		t.Fatalf("message must name the URL and the place to put the file: %v", err)
	}
}

func TestConcurrentFetchLeavesOneGoodProgram(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := c.Path(context.Background(), Helm)
			if got, rerr := os.ReadFile(p); err != nil || rerr != nil || string(got) != fakeProgram {
				t.Errorf("path %q err %v read %v", p, err, rerr)
			}
		}()
	}
	wg.Wait()
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, "v1"))
	if len(left) != 1 {
		t.Fatalf("want exactly the program, found %v", left)
	}
}

func TestMemberMissingFromArchiveFails(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/other")
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	if _, err := c.Path(context.Background(), Helm); !errors.Is(err, errMissingMember) {
		t.Fatalf("want errMissingMember, got %v", err)
	}
}

func TestUnpinnedPlatformAndNonHTTPS(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Client: http.DefaultClient, GOOS: "windows", GOARCH: "arm64"}
	_, err := c.Path(context.Background(), Kind)
	var ue *UnsupportedError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "KUBEMOOT_KIND") || !strings.Contains(err.Error(), "windows/arm64") {
		t.Fatalf("kind has no windows/arm64 build and the message must say how to go on: %v", err)
	}
}

func TestCompiledInPinsAreHTTPSAndWellFormed(t *testing.T) {
	for tool, plats := range pins {
		for plat, s := range plats {
			if !strings.HasPrefix(s.URL, "https://") || len(s.SHA256) != 64 || s.Version == "" {
				t.Errorf("%s %s: bad pin %+v", tool, plat, s)
			}
		}
	}
}

func TestRedirectToHTTPRefused(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.invalid/x", nil)
	if err := httpsOnly(req, nil); err == nil {
		t.Fatal("a redirect to http must be refused")
	}
}

func zipOf(t *testing.T, member string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(member)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(fakeProgram))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWindowsZipExtractsHelmExe(t *testing.T) {
	archive := zipOf(t, "windows-amd64/helm.exe")
	srv := serve(t, archive, new(atomic.Int32))
	src := Source{Version: "v1", URL: srv.URL, SHA256: sum(archive), Archive: archiveZip, Member: "windows-amd64/helm"}
	c := &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: "windows", GOARCH: "amd64",
		Table: map[string]map[string]Source{Helm: {"windows/amd64": src}}}
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if filepath.Base(p) != "helm.exe" || string(got) != fakeProgram {
		t.Fatalf("path %s content %q", p, got)
	}
}

func TestZipWithoutTheProgramFails(t *testing.T) {
	archive := zipOf(t, "windows-amd64/readme.txt")
	srv := serve(t, archive, new(atomic.Int32))
	src := Source{Version: "v1", URL: srv.URL, SHA256: sum(archive), Archive: archiveZip, Member: "windows-amd64/helm"}
	c := &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: "windows", GOARCH: "amd64",
		Table: map[string]map[string]Source{Helm: {"windows/amd64": src}}}
	if _, err := c.Path(context.Background(), Helm); !errors.Is(err, errMissingMember) {
		t.Fatalf("want errMissingMember, got %v", err)
	}
}

var errInUse = errors.New("the process cannot access the file because it is being used by another process")

func TestPlaceKeepsAProgramInUseThatHoldsTheSameBytes(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "helm.exe")
	from := filepath.Join(dir, ".program-1")
	for _, f := range []string{dest, from} {
		if err := os.WriteFile(f, []byte(fakeProgram), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Cache{rename: func(string, string) error { return errInUse }}
	if err := c.place(from, dest); err != nil {
		t.Fatalf("an identical program in use is the result: %v", err)
	}
}

func TestPlaceFailsWhenTheProgramInUseDiffersOrIsMissing(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "helm.exe")
	from := filepath.Join(dir, ".program-1")
	if err := os.WriteFile(from, []byte(fakeProgram), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Cache{rename: func(string, string) error { return errInUse }}
	if err := c.place(from, dest); !errors.Is(err, errInUse) {
		t.Fatalf("no destination: want the rename error, got %v", err)
	}
	if err := os.WriteFile(dest, []byte("something else"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.place(from, dest); !errors.Is(err, errInUse) {
		t.Fatalf("a different program in use: want the rename error, got %v", err)
	}
}

func TestFetchSaysWhatItDownloads(t *testing.T) {
	archive := tgzOf(t, "linux-amd64/helm")
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	var out bytes.Buffer
	c.Out = &out
	if _, err := c.Path(context.Background(), Helm); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), srv.URL) || !strings.Contains(out.String(), "helm v1") {
		t.Fatalf("progress line: %q", out.String())
	}
	out.Reset()
	if _, err := c.Path(context.Background(), Helm); err != nil || out.Len() != 0 {
		t.Fatalf("a cache hit says nothing: %q %v", out.String(), err)
	}
}

func TestVersionAndOverride(t *testing.T) {
	if Version(Helm) != helmVersion || Version(Kind) != kindVersion || Version("docker") != "" {
		t.Fatal("Version must name the pinned releases and nothing else")
	}
	t.Setenv("KUBEMOOT_HELM", "")
	if Override(Helm) != "" {
		t.Fatal("no override set")
	}
	t.Setenv("KUBEMOOT_HELM", "/x/helm")
	if Override(Helm) != "/x/helm" || EnvName(Kind) != "KUBEMOOT_KIND" {
		t.Fatal("override read from the environment")
	}
}

func overrideMatches(err error, want string) bool {
	if want == "" {
		return err == nil
	}
	return err != nil && strings.Contains(err.Error(), want)
}

func TestCheckOverride(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "prog")
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(good, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		path    string
		wantErr string
	}{
		"unset":       {"", ""},
		"executable":  {good, ""},
		"missing":     {filepath.Join(dir, "none"), "cannot be read"},
		"a directory": {dir, "not a program file"},
	}
	if runtime.GOOS != "windows" {
		cases["not executable"] = struct {
			path    string
			wantErr string
		}{plain, "not executable"}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("KUBEMOOT_KIND", tc.path)
			if err := CheckOverride(Kind); !overrideMatches(err, tc.wantErr) {
				t.Fatalf("want %q, got %v", tc.wantErr, err)
			}
		})
	}
}
