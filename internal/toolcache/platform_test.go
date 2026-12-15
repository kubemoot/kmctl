package toolcache

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// Platform tests: what differs on Windows and on paths with spaces and drive letters. They run on every OS, so Linux
// catches most of a Windows regression and the hosted Windows job (ci.yaml) catches the rest.

const (
	darwinOS      = "darwin"
	kindExeName   = "kind.exe"
	bareKindName  = "kind-windows-amd64"
	traversalName = "windows-amd64/../../outside.exe"
)

// zipWith is a zip whose members are given as name -> mode (the content is fakeProgram).
func zipWith(t *testing.T, members map[string]fs.FileMode) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, mode := range members {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(fakeProgram))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// windowsCache serves archive as the windows/amd64 helm pin of a cache in dir.
func windowsCache(t *testing.T, dir string, archive []byte) *Cache {
	t.Helper()
	srv := serve(t, archive, new(atomic.Int32))
	src := Source{Version: oldVersion, URL: srv.URL, SHA256: sum(archive), Archive: archiveZip, Member: winMember}
	return &Cache{Dir: dir, Client: srv.Client(), GOOS: goosWindows, GOARCH: archAMD64, allowHTTP: true,
		Table: map[string]map[string]Source{Helm: {winAMD64: src}}}
}

func TestZipMembersThatAreNotTheProgramAreRefused(t *testing.T) {
	cases := map[string]map[string]fs.FileMode{
		"a traversal member with slashes":     {traversalName: 0o644},
		"a traversal member with a backslash": {`..\helm.exe`: 0o644},
		"a drive-letter member":               {`C:\Windows\helm.exe`: 0o644},
		"a member under another directory":    {"other/windows-amd64/helm.exe": 0o644},
	}
	for name, members := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cache := filepath.Join(dir, "cache")
			c := windowsCache(t, cache, zipWith(t, members))
			if _, err := c.Path(context.Background(), Helm); !errors.Is(err, errMissingMember) {
				t.Fatalf("want errMissingMember, got %v", err)
			}
			// Nothing was written outside the cache, and no program inside it.
			for _, outside := range []string{filepath.Join(dir, "outside.exe"), filepath.Join(filepath.Dir(dir), "outside.exe"), filepath.Join(dir, "helm.exe")} {
				if _, err := os.Stat(outside); err == nil {
					t.Errorf("%s was written", outside)
				}
			}
			if _, err := os.Stat(filepath.Join(cache, Helm, oldVersion, helmExe)); err == nil {
				t.Error("a program was placed from an archive that has none")
			}
		})
	}
}

func TestZipMemberThatIsALinkOrADirectoryIsRefused(t *testing.T) {
	for name, mode := range map[string]fs.FileMode{
		"a symlink named like the program":   fs.ModeSymlink | 0o777,
		"a directory named like the program": fs.ModeDir | 0o755,
	} {
		t.Run(name, func(t *testing.T) {
			c := windowsCache(t, t.TempDir(), zipWith(t, map[string]fs.FileMode{winMember + ".exe": mode}))
			p, err := c.Path(context.Background(), Helm)
			if !errors.Is(err, errNotRegular) {
				t.Fatalf("want errNotRegular, got path %q err %v", p, err)
			}
			if _, err := os.Stat(filepath.Join(c.Dir, Helm, oldVersion, helmExe)); err == nil {
				t.Error("a link or directory became the program")
			}
		})
	}
}

func TestZipRegularMemberIsStillExtractedAmongOthers(t *testing.T) {
	archive := zipWith(t, map[string]fs.FileMode{
		winMember + ".exe":                0o755,
		"windows-amd64/LICENSE":           0o644,
		"windows-amd64/README.md":         0o644,
		"windows-amd64/link-to-elsewhere": fs.ModeSymlink | 0o777,
		`windows-amd64\helm.exe`:          0o644,
	})
	c := windowsCache(t, t.TempDir(), archive)
	p, err := c.Path(context.Background(), Helm)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != fakeProgram {
		t.Fatalf("content %q", got)
	}
}

// kind is published as one bare file per platform; on Windows it is saved with the .exe a command needs.
func TestKindOnWindowsIsSavedAsKindExeFromTheBareFile(t *testing.T) {
	body := []byte(fakeProgram)
	srv := serve(t, body, new(atomic.Int32))
	src := Source{Version: oldVersion, URL: srv.URL + "/" + bareKindName, SHA256: sum(body), Archive: archiveNone}
	c := &Cache{Dir: t.TempDir(), Client: srv.Client(), GOOS: goosWindows, GOARCH: archAMD64, allowHTTP: true,
		Table: map[string]map[string]Source{Kind: {winAMD64: src}}}
	p, err := c.Path(context.Background(), Kind)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if filepath.Base(p) != kindExeName || string(got) != fakeProgram {
		t.Fatalf("path %s content %q", p, got)
	}
	again, err := c.Path(context.Background(), Kind)
	if err != nil || again != p {
		t.Fatalf("a second use finds the same file: %q %v", again, err)
	}
}

func TestKindOnWindowsArm64NamesTheWayOn(t *testing.T) {
	c := &Cache{Dir: t.TempDir(), Client: http.DefaultClient, GOOS: goosWindows, GOARCH: "arm64"}
	_, err := c.Path(context.Background(), Kind)
	var ue *UnsupportedError
	if !errors.As(err, &ue) {
		t.Fatalf("want UnsupportedError, got %v", err)
	}
	if !strings.Contains(err.Error(), envKind) || !strings.Contains(err.Error(), "--context") {
		t.Errorf("the message must name %s and an existing cluster: %v", envKind, err)
	}
	if Pinned(Kind, goosWindows, "arm64") || !Pinned(Helm, goosWindows, "arm64") {
		t.Error("windows/arm64 has helm pinned and kind unpinned")
	}
}

// Every pinned download of a tool must be a file kmoot can name on that platform: a zip for helm on Windows, a bare
// file for kind, and the program name carries .exe only on Windows.
func TestPinnedWindowsSourcesAreZipsAndBareFiles(t *testing.T) {
	for _, arch := range []string{archAMD64, "arm64"} {
		h := pins[Helm][goosWindows+"/"+arch]
		if h.Archive != archiveZip || !strings.HasSuffix(h.URL, ".zip") || h.Member != "windows-"+arch+"/helm" {
			t.Errorf("helm windows/%s: %+v", arch, h)
		}
	}
	k := pins[Kind][winAMD64]
	if k.Archive != archiveNone || !strings.HasSuffix(k.URL, "/kind-windows-amd64") {
		t.Errorf("kind windows/amd64: %+v", k)
	}
}

// The cache is under the user's cache directory, whatever the platform calls it, also when that path holds spaces.
func TestCacheDirIsUnderTheUserCacheDirWithSpaces(t *testing.T) {
	var base string
	switch runtime.GOOS {
	case goosWindows:
		// %LocalAppData% as Windows writes it: a drive letter, a user name with a space, backslashes.
		base = `C:\Users\Test User\AppData\Local`
		t.Setenv("LocalAppData", base)
	case darwinOS:
		home := filepath.Join(t.TempDir(), "Test User")
		t.Setenv("HOME", home)
		base = filepath.Join(home, "Library", "Caches")
	default:
		base = filepath.Join(t.TempDir(), "Test User", ".cache")
		t.Setenv("XDG_CACHE_HOME", base)
	}
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(base, "kubemoot", "tools"); c.Dir != want {
		t.Fatalf("cache dir %q, want %q", c.Dir, want)
	}
	if c.GOOS != runtime.GOOS || c.GOARCH != runtime.GOARCH {
		t.Errorf("the cache is for %s/%s, want %s/%s", c.GOOS, c.GOARCH, runtime.GOOS, runtime.GOARCH)
	}
}

func TestNewFailsWithoutAUserCacheDirectory(t *testing.T) {
	switch runtime.GOOS {
	case goosWindows:
		t.Setenv("LocalAppData", "")
	case darwinOS:
		t.Setenv("HOME", "")
	default:
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", "")
	}
	if _, err := New(); err == nil || !strings.Contains(err.Error(), "no user cache directory") {
		t.Fatalf("want the missing cache directory named, got %v", err)
	}
}

// KUBEMOOT_HELM and KUBEMOOT_KIND hold a path with spaces (and a drive letter on Windows): the program that is checked
// is the program that runs, absolute, with the spaces intact.
func TestOverrideWithSpacesAndADriveLetter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Tools", "kind and helm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{Helm, Kind} {
		name := tool
		if runtime.GOOS == goosWindows {
			name += ".exe"
		}
		prog := filepath.Join(dir, name)
		if err := os.WriteFile(prog, []byte(fakeProgram), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(EnvName(tool), prog)
		if got := Override(tool); got != prog {
			t.Errorf("%s: override %q, want %q", tool, got, prog)
		}
		if err := CheckOverride(tool); err != nil {
			t.Errorf("%s: %v", tool, err)
		}
		if runtime.GOOS == goosWindows && filepath.VolumeName(Override(tool)) == "" {
			t.Errorf("%s: no drive letter in %q", tool, Override(tool))
		}
	}
}

func TestOverrideNamingAFileWithSpacesThatIsMissingSaysSo(t *testing.T) {
	t.Setenv(envHelm, filepath.Join(t.TempDir(), "No Such Dir", "helm"))
	if err := CheckOverride(Helm); err == nil || !strings.Contains(err.Error(), "No Such Dir") || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("want the path and the reason, got %v", err)
	}
}

// A destination that exists and is in use is the result only when it holds the pinned bytes; a Windows rename over a
// running program must not turn a different program into a success.
func TestPlaceOverAnExistingProgramThatHashesToThePinIsSuccess(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, helmExe)
	from := filepath.Join(dir, ".program-2")
	for _, f := range []string{dest, from} {
		if err := os.WriteFile(f, []byte(fakeProgram), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var attempts atomic.Int32
	c := &Cache{rename: func(string, string) error { attempts.Add(1); return errInUse }}
	if err := c.place(from, dest); err != nil || attempts.Load() != 1 {
		t.Fatalf("attempts %d err %v", attempts.Load(), err)
	}
}
