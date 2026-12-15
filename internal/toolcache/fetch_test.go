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
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	fakeProgram = "#!/bin/sh\necho fake\n"
	toolPlat    = "linux/amd64"
	archiveName = "linux-amd64/helm"
	oldVersion  = "v1"
	winAMD64    = "windows/amd64"
	winMember   = "windows-amd64/helm"
	envHelm     = "KUBEMOOT_HELM"
	goosLinux   = "linux"
	archAMD64   = "amd64"
	helmExe     = "helm.exe"
	goosWindows = "windows"
	envKind     = "KUBEMOOT_KIND"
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
	return &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: goosLinux, GOARCH: archAMD64, allowHTTP: true,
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
	return Source{Version: oldVersion, URL: url, SHA256: sum(archive), Archive: archiveTgz, Member: archiveName}
}

func TestGoodDownloadExtractsAndCacheHitSkipsNetwork(t *testing.T) {
	archive := tgzOf(t, archiveName)
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	st, _ := os.Stat(p)
	if string(got) != fakeProgram {
		t.Fatalf("program %q", got)
	}
	// Windows has no executable mode bit.
	if runtime.GOOS != goosWindows && st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("mode %v", st.Mode())
	}
	if _, err := c.Path(context.Background(), Helm); err != nil || hits.Load() != 1 {
		t.Fatalf("cache hit went to the network: hits=%d err=%v", hits.Load(), err)
	}
}

func TestBadChecksumDeletesDownloadAndFails(t *testing.T) {
	archive := tgzOf(t, archiveName)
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
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, oldVersion))
	if len(left) != 0 {
		t.Fatalf("files left after a mismatch: %v", left)
	}
}

func TestInterruptedDownloadFailsAndLeavesNothing(t *testing.T) {
	archive := tgzOf(t, archiveName)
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
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, oldVersion))
	if len(left) != 0 {
		t.Fatalf("files left after an interrupted download: %v", left)
	}
}

func TestNoNetworkNamesURLAndDestination(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := serve(t, archive, new(atomic.Int32))
	url := srv.URL
	srv.Close()
	c := newCache(t, srv, helmSrc(url, archive))
	_, err := c.Path(context.Background(), Helm)
	if err == nil || !strings.Contains(err.Error(), url) || !strings.Contains(err.Error(), filepath.Join(c.Dir, Helm, oldVersion, Helm)) {
		t.Fatalf("message must name the URL and the place to put the file: %v", err)
	}
}

func TestConcurrentFetchLeavesOneGoodProgram(t *testing.T) {
	archive := tgzOf(t, archiveName)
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
	left, _ := os.ReadDir(filepath.Join(c.Dir, Helm, oldVersion))
	if len(left) != 2 {
		t.Fatalf("want exactly the program and its record, found %v", left)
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
	c := &Cache{Dir: t.TempDir(), Client: http.DefaultClient, GOOS: goosWindows, GOARCH: "arm64"}
	_, err := c.Path(context.Background(), Kind)
	var ue *UnsupportedError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), envKind) || !strings.Contains(err.Error(), "windows/arm64") {
		t.Fatalf("kind has no windows/arm64 build and the message must say how to go on: %v", err)
	}
}

func TestCompiledInPinsAreHTTPSAndWellFormed(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	count := 0
	for tool, plats := range pins {
		for plat, s := range plats {
			count++
			if !strings.HasPrefix(s.URL, "https://") || !hex64.MatchString(s.SHA256) || s.Version == "" {
				t.Errorf("%s %s: bad pin %+v", tool, plat, s)
			}
		}
	}
	if count == 0 {
		t.Fatal("no pins to check")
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
	src := Source{Version: oldVersion, URL: srv.URL, SHA256: sum(archive), Archive: archiveZip, Member: winMember}
	c := &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: goosWindows, GOARCH: archAMD64, allowHTTP: true,
		Table: map[string]map[string]Source{Helm: {winAMD64: src}}}
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if filepath.Base(p) != helmExe || string(got) != fakeProgram {
		t.Fatalf("path %s content %q", p, got)
	}
}

func TestZipWithoutTheProgramFails(t *testing.T) {
	archive := zipOf(t, "windows-amd64/readme.txt")
	srv := serve(t, archive, new(atomic.Int32))
	src := Source{Version: oldVersion, URL: srv.URL, SHA256: sum(archive), Archive: archiveZip, Member: winMember}
	c := &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: goosWindows, GOARCH: archAMD64, allowHTTP: true,
		Table: map[string]map[string]Source{Helm: {winAMD64: src}}}
	if _, err := c.Path(context.Background(), Helm); !errors.Is(err, errMissingMember) {
		t.Fatalf("want errMissingMember, got %v", err)
	}
}

var errInUse = errors.New("the process cannot access the file because it is being used by another process")

func TestPlaceKeepsAProgramInUseThatHoldsTheSameBytes(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, helmExe)
	from := filepath.Join(dir, ".program-1")
	for _, f := range []string{dest, from} {
		if err := os.WriteFile(f, []byte(fakeProgram), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Cache{settle: time.Millisecond, rename: func(string, string) error { return errInUse }}
	if err := c.place(from, dest); err != nil {
		t.Fatalf("an identical program in use is the result: %v", err)
	}
}

func TestPlaceFailsWhenTheProgramInUseDiffersOrIsMissing(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, helmExe)
	from := filepath.Join(dir, ".program-1")
	if err := os.WriteFile(from, []byte(fakeProgram), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Cache{settle: time.Millisecond, rename: func(string, string) error { return errInUse }}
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

func TestWriteRecordKeepsAnIdenticalRecordWhenTheRenameIsRefused(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, helmExe)
	c := &Cache{settle: time.Millisecond, rename: func(string, string) error { return errInUse }}
	pin, programSum := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := os.WriteFile(dest+sumSuffix, []byte(pin+" "+programSum+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.writeRecord(dir, dest, pin, programSum); err != nil {
		t.Fatalf("the other process wrote this record: %v", err)
	}
	if got := recordedSum(dest, pin); got != programSum {
		t.Fatalf("record %q", got)
	}
}

func TestWriteRecordFailsWhenTheRenameIsRefusedAndTheRecordDiffersOrIsMissing(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, helmExe)
	c := &Cache{settle: time.Millisecond, rename: func(string, string) error { return errInUse }}
	pin, programSum := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if err := c.writeRecord(dir, dest, pin, programSum); !errors.Is(err, errInUse) {
		t.Fatalf("no record there: want the rename error, got %v", err)
	}
	if err := os.WriteFile(dest+sumSuffix, []byte(pin+" "+strings.Repeat("c", 64)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.writeRecord(dir, dest, pin, programSum); !errors.Is(err, errInUse) {
		t.Fatalf("another program's record: want the rename error, got %v", err)
	}
}

func TestInstallDoesNotReplaceAProgramThatAlreadyVerifies(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := serve(t, archive, new(atomic.Int32))
	src := helmSrc(srv.URL, archive)
	c := newCache(t, srv, src)
	dest, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	downloaded := filepath.Join(t.TempDir(), "archive.tgz")
	if err := os.WriteFile(downloaded, archive, 0o644); err != nil {
		t.Fatal(err)
	}
	var renames atomic.Int32
	c.rename = func(string, string) error { renames.Add(1); return errInUse }
	if err := c.install(downloaded, src, dest, filepath.Dir(dest)); err != nil || renames.Load() != 0 {
		t.Fatalf("the other process's program is the result, nothing is replaced: renames %d err %v", renames.Load(), err)
	}
}

func TestMoveWaitsForTheFileItWasRefusedForToBecomeTheRightOne(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	if err := os.WriteFile(from, []byte(fakeProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &Cache{settle: 5 * time.Second, rename: func(string, string) error { return errInUse }}
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = os.WriteFile(to, []byte(fakeProgram), 0o644)
	}()
	if err := c.move(from, to); err != nil {
		t.Fatalf("the other process finished its rename: %v", err)
	}
}

func TestFetchSaysWhatItDownloads(t *testing.T) {
	archive := tgzOf(t, archiveName)
	srv := serve(t, archive, new(atomic.Int32))
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	var out bytes.Buffer
	c.Note = func(line string) { out.WriteString(line + "\n") }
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
	t.Setenv(envHelm, "")
	if Override(Helm) != "" {
		t.Fatal("no override set")
	}
	t.Setenv(envHelm, "/x/helm")
	want, _ := filepath.Abs("/x/helm") // an absolute path names a drive on Windows
	if Override(Helm) != want || EnvName(Kind) != envKind {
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
	if runtime.GOOS != goosWindows {
		cases["not executable"] = struct {
			path    string
			wantErr string
		}{plain, "not executable"}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(envKind, tc.path)
			if err := CheckOverride(Kind); !overrideMatches(err, tc.wantErr) {
				t.Fatalf("want %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// Another process can remove the pair this one just placed or verified: the program is fetched once more, and only once.
func TestProgramRemovedByAnotherProcessIsFetchedOnceMore(t *testing.T) {
	archive := tgzOf(t, archiveName)
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	calls := 0
	c.afterReady = func(dest string) {
		calls++
		if calls == 1 {
			_ = os.Remove(dest)
			_ = os.Remove(dest + sumSuffix)
		}
	}
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != fakeProgram || hits.Load() != 2 {
		t.Fatalf("program %q after %d downloads", got, hits.Load())
	}
}

// A removal that keeps happening is not chased: the retry is one, and the program is then reported as it is.
func TestProgramRemovedEveryTimeRetriesOnlyOnce(t *testing.T) {
	archive := tgzOf(t, archiveName)
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	c := newCache(t, srv, helmSrc(srv.URL, archive))
	c.afterReady = func(dest string) {
		_ = os.Remove(dest)
		_ = os.Remove(dest + sumSuffix)
	}
	_, _ = c.Path(context.Background(), Helm)
	if hits.Load() != 2 {
		t.Fatalf("want exactly one retry, got %d downloads", hits.Load())
	}
}
