// Package toolcache fetches the pinned helm and kind release binaries on demand into a kmoot cache, so the person
// does not have to install them. A command that needs neither tool never calls it.
package toolcache

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// Source is one downloadable file: where it is, what it must hash to, and how to get the program out of it.
type Source struct {
	Version string
	URL     string
	SHA256  string
	// Archive is archiveTgz, archiveZip or archiveNone (the download is the program).
	Archive string
	// Member is the program's path inside the archive (without a .exe suffix).
	Member string
}

// Cache fetches and keeps tools. The zero value is not usable; use New.
type Cache struct {
	Dir    string
	Client *http.Client
	GOOS   string
	GOARCH string
	// Table overrides the compiled-in pins (tests).
	Table map[string]map[string]Source
	// Out, when set, gets one line when a download starts.
	Out io.Writer
	// rename moves the finished program into place (os.Rename when nil); a test stands in for a refusal.
	rename func(oldPath, newPath string) error
}

// New is a Cache in os.UserCacheDir()/kubemoot/tools for this machine.
func New() (*Cache, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("no user cache directory for the helm and kind downloads: %w", err)
	}
	client := &http.Client{CheckRedirect: httpsOnly}
	return &Cache{Dir: filepath.Join(base, "kubemoot", "tools"), Client: client,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}, nil
}

// httpsOnly refuses a redirect to anything but HTTPS.
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect to non-HTTPS URL %s", req.URL)
	}
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}

// OfflineError is a download that could not start or finish: it names the URL and how to place the file by hand.
type OfflineError struct {
	Tool, URL, Dest string
	Err             error
}

func (e *OfflineError) Error() string {
	return fmt.Sprintf("cannot download %s from %s: %v. Download it on a machine with access, check it against the SHA-256 in kmoot, and place the program at %s",
		e.Tool, e.URL, e.Err, e.Dest)
}

// Unwrap lets errors.Is see the cause.
func (e *OfflineError) Unwrap() error { return e.Err }

// ChecksumError is a download that did not hash to the compiled-in value. The download is deleted.
type ChecksumError struct {
	Tool, URL, Want, Got string
}

func (e *ChecksumError) Error() string {
	return fmt.Sprintf("%s downloaded from %s does not match the checksum compiled into kmoot (want %s, got %s); the download was deleted",
		e.Tool, e.URL, e.Want, e.Got)
}

// UnsupportedError is a tool the publisher has no build of for this platform.
type UnsupportedError struct {
	Tool, GOOS, GOARCH string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("%s publishes no build for %s/%s, so kmoot has none to fetch. Set %s to a %s program of your own (a path to an executable), or choose an existing cluster with --context",
		e.Tool, e.GOOS, e.GOARCH, EnvName(e.Tool), e.Tool)
}

// Path returns the cached program for tool, downloading it first when it is missing.
func (c *Cache) Path(ctx context.Context, tool string) (string, error) {
	src, ok := c.table()[tool][c.GOOS+"/"+c.GOARCH]
	if !ok {
		return "", &UnsupportedError{Tool: tool, GOOS: c.GOOS, GOARCH: c.GOARCH}
	}
	if !strings.HasPrefix(src.URL, "https://") && !c.insecureOK(src.URL) {
		return "", fmt.Errorf("refusing non-HTTPS URL for %s: %s", tool, src.URL)
	}
	dest := filepath.Join(c.Dir, tool, src.Version, tool+c.exeSuffix())
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		return dest, nil
	}
	if err := c.fetch(ctx, tool, src, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func (c *Cache) table() map[string]map[string]Source {
	if c.Table != nil {
		return c.Table
	}
	return pins
}

// insecureOK is false in production. Tests set Table with http:// httptest URLs and a client that trusts them, so the
// HTTPS-only rule is checked on the compiled-in pins by a test instead.
func (c *Cache) insecureOK(string) bool { return c.Table != nil }

func (c *Cache) exeSuffix() string {
	if c.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// fetch downloads src into a temp file in the cache, checks it, and renames the program into place.
func (c *Cache) fetch(ctx context.Context, tool string, src Source, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dl, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(dl.Name()) }()
	if c.Out != nil {
		_, _ = fmt.Fprintf(c.Out, "Fetching %s %s from %s (once; kmoot keeps it in %s)\n", tool, src.Version, src.URL, c.Dir)
	}
	got, err := c.download(ctx, src.URL, dl)
	_ = dl.Close()
	if err != nil {
		return &OfflineError{Tool: tool, URL: src.URL, Dest: dest, Err: err}
	}
	if got != src.SHA256 {
		return &ChecksumError{Tool: tool, URL: src.URL, Want: src.SHA256, Got: got}
	}
	return c.install(dl.Name(), src, dest, dir)
}

// place moves the finished program to dest. Where the destination is a program in use (Windows refuses to replace a
// running .exe) and it already holds exactly these bytes, that program is the result and the rename is not needed.
func (c *Cache) place(from, dest string) error {
	rename := c.rename
	if rename == nil {
		rename = os.Rename
	}
	err := rename(from, dest)
	if err == nil {
		return nil
	}
	if sameContent(from, dest) {
		return nil
	}
	return err
}

// sameContent says whether both files exist and hold the same bytes.
func sameContent(a, b string) bool {
	sa, errA := fileSum(a)
	sb, errB := fileSum(b)
	return errA == nil && errB == nil && sa == sb
}

func fileSum(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// download streams the body into w and returns its SHA-256. A body shorter than its Content-Length is an error.
func (c *Cache) download(ctx context.Context, url string, w io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// install turns the verified download into the executable at dest, through a temp file and a rename.
func (c *Cache) install(downloaded string, src Source, dest, dir string) error {
	prog, err := os.CreateTemp(dir, ".program-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(prog.Name()) }()
	if err := extract(downloaded, src, c.exeSuffix(), prog); err != nil {
		_ = prog.Close()
		return err
	}
	if err := prog.Close(); err != nil {
		return err
	}
	if err := os.Chmod(prog.Name(), 0o755); err != nil {
		return err
	}
	return c.place(prog.Name(), dest)
}

// extract writes the program inside the downloaded file to w.
func extract(downloaded string, src Source, exe string, w io.Writer) error {
	switch src.Archive {
	case archiveNone:
		f, err := os.Open(downloaded)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(w, f)
		return err
	case archiveTgz:
		return extractTgz(downloaded, src.Member+exe, w)
	case archiveZip:
		return extractZip(downloaded, src.Member+exe, w)
	}
	return fmt.Errorf("unknown archive kind %q", src.Archive)
}

var errMissingMember = errors.New("program not found in the archive")

func extractTgz(file, member string, w io.Writer) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: %s", errMissingMember, member)
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && path.Clean(hdr.Name) == member {
			_, err = io.Copy(w, tr)
			return err
		}
	}
}

func extractZip(file, member string, w io.Writer) error {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	for _, zf := range zr.File {
		if path.Clean(zf.Name) != member {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		_, err = io.Copy(w, rc)
		return err
	}
	return fmt.Errorf("%w: %s", errMissingMember, member)
}

// Pinned reports whether kmoot pins tool for the platform.
func Pinned(tool, goos, goarch string) bool {
	_, ok := pins[tool][goos+"/"+goarch]
	return ok
}
