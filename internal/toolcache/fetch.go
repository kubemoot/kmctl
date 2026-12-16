// Package toolcache fetches the pinned helm and kind release binaries on demand into a kmoot cache, so the person
// does not have to install them. A command that needs neither tool never calls it.
package toolcache

import (
	"archive/tar"
	"archive/zip"
	"cmp"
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
	"time"

	"github.com/gofrs/flock"
)

const (
	// maxDownload bounds a download body: the largest pinned file is 21 MB.
	maxDownload = 200 << 20
	// headerTimeout is how long a server may take to start answering; stallTimeout how long a started body may deliver
	// nothing. Both are safety nets for a dead connection: a slow transfer that keeps delivering is never cut off.
	headerTimeout = 30 * time.Second
	stallTimeout  = 60 * time.Second
	// staleTemp is the age at which a leftover temporary file belongs to no running fetch.
	staleTemp = time.Hour
	// settleTimeout bounds the wait of a refused rename; the normal path never reaches it.
	settleTimeout = 2 * time.Second
	tempDownload  = ".download-"
	tempProgram   = ".program-"
	sumSuffix     = ".sha256"
	lockSuffix    = ".lock"
	// lockRetry is how often a waiting fetch asks the lock whether it is free; the wait ends when it is, or when the
	// caller's context ends.
	lockRetry = 20 * time.Millisecond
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
	// Note, when set, gets one line when a download starts.
	Note func(string)
	// allowHTTP lets a test serve the pins over http://; the compiled-in pins are checked to be HTTPS by a test.
	allowHTTP bool
	// maxBytes bounds a download body (maxDownload when 0) and stall is the longest a body may deliver nothing
	// (stallTimeout when 0); tests set small values.
	maxBytes int64
	stall    time.Duration
	// rename moves the finished program into place (os.Rename when nil); a test stands in for a refusal.
	rename func(oldPath, newPath string) error
	// settle is the longest a refused rename waits for the file it was refused for to become the right one (the
	// other process's rename is still in flight); settleTimeout when 0. A safety net: the wait ends when the state does.
	settle time.Duration
	// afterReady runs once the program is verified or placed, before it is returned; a test stands in for another
	// process that removes the pair at that moment.
	afterReady func(dest string)
}

// New is a Cache in os.UserCacheDir()/kubemoot/tools for this machine.
func New() (*Cache, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("no user cache directory for the helm and kind downloads: %w", err)
	}
	return &Cache{Dir: filepath.Join(base, "kubemoot", "tools"), Client: newClient(headerTimeout),
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}, nil
}

// newClient is an HTTP client that refuses redirects to http and gives up on a server that never starts to answer.
// It has no total timeout: how long a download takes depends on the link, and a body that stalls is cut by Cache.
func newClient(header time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = header
	return &http.Client{Transport: transport, CheckRedirect: httpsOnly}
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
	if !strings.HasPrefix(src.URL, "https://") && !c.allowHTTP {
		return "", fmt.Errorf("refusing non-HTTPS URL for %s: %s", tool, src.URL)
	}
	dest := filepath.Join(c.Dir, tool, src.Version, tool+c.exeSuffix())
	if err := c.ready(ctx, tool, src, dest); err != nil {
		return "", err
	}
	if c.programMissing(dest) {
		// Another process may have removed the pair between this one's check and its return: once more, no loop.
		if err := c.ready(ctx, tool, src, dest); err != nil {
			return "", err
		}
	}
	return dest, nil
}

// ready verifies the cached program or fetches it. A program that already is the pinned one is returned without
// touching it (replacing a file another process has open is refused on Windows). Otherwise the fetch runs under a
// file lock on the cache entry, shared by every process, and checks again once it holds the lock: the process that
// held it first has usually left the program in place.
func (c *Cache) ready(ctx context.Context, tool string, src Source, dest string) error {
	if verified(src, dest) {
		return nil
	}
	unlock, err := c.lock(ctx, tool, dest)
	if err != nil {
		return err
	}
	defer unlock()
	if c.cached(src, dest) {
		return nil
	}
	return c.fetch(ctx, tool, src, dest)
}

// lock takes the cross-process lock of the cache entry that holds dest and returns its release. The lock file sits
// beside the entry's directory (it is never deleted: removing a lock file others wait on is itself a race). The wait
// ends when the lock is free or ctx ends.
func (c *Cache) lock(ctx context.Context, tool, dest string) (func(), error) {
	entry := filepath.Dir(dest)
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		return nil, err
	}
	fl := flock.New(entry + lockSuffix)
	ok, err := fl.TryLockContext(ctx, lockRetry)
	if err != nil || !ok {
		_ = fl.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("the wait for another kmoot fetching %s was cancelled: %w", tool, ctx.Err())
		}
		return nil, fmt.Errorf("lock the cache entry for %s: %w", tool, err)
	}
	return func() { _ = fl.Unlock() }, nil
}

// programMissing says whether dest is gone when it is about to be returned.
func (c *Cache) programMissing(dest string) bool {
	if c.afterReady != nil {
		c.afterReady(dest)
	}
	st, err := os.Stat(dest)
	return err != nil || !st.Mode().IsRegular()
}

// cached says whether dest is the program the pin describes, checked on every use: a download that is the program
// (kind) must hash to the pin itself; a program taken out of an archive (helm) must hash to what was recorded when
// the archive matched the pin. A file that fails the check is deleted so the next step fetches it again.
func (c *Cache) cached(src Source, dest string) bool {
	if verified(src, dest) {
		return true
	}
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() {
		_ = os.Remove(dest)
		_ = os.Remove(dest + sumSuffix)
	}
	return false
}

// verified says whether dest is a regular file that is the program the pin describes (see cached), and changes nothing.
func verified(src Source, dest string) bool {
	st, err := os.Stat(dest)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	want := src.SHA256
	if src.Archive != archiveNone {
		want = recordedSum(dest, src.SHA256)
	}
	got, err := fileSum(dest)
	return want != "" && err == nil && got == want
}

// recordedSum is the program's SHA-256 written next to it when it was taken out of the archive that hashed to pin, or
// "" when there is no record for this pin.
func recordedSum(dest, pin string) string {
	data, err := os.ReadFile(dest + sumSuffix)
	if err != nil {
		return ""
	}
	archive, program, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	if !ok || archive != pin {
		return ""
	}
	return program
}

func (c *Cache) table() map[string]map[string]Source {
	if c.Table != nil {
		return c.Table
	}
	return pins
}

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
	sweepStale(dir, staleTemp)
	dl, err := os.CreateTemp(dir, tempDownload+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(dl.Name()) }()
	if c.Note != nil {
		c.Note(fmt.Sprintf("Fetching %s %s from %s (once; kmoot keeps it in %s)", tool, src.Version, src.URL, c.Dir))
	}
	got, err := c.download(ctx, src.URL, dl)
	_ = dl.Close()
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("the download of %s was cancelled: %w", tool, ctx.Err())
	}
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
func (c *Cache) place(from, dest string) error { return c.move(from, dest) }

// sameContent says whether both files exist and hold the same bytes.
func sameContent(a, b string) bool {
	sa, errA := fileSum(a)
	sb, errB := fileSum(b)
	return errA == nil && errB == nil && sa == sb
}

// sumOf is the hex SHA-256 of everything r delivers.
func sumOf(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSum(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return sumOf(f)
}

// sweepStale deletes the temporary files of a fetch that died: leftovers older than maxAge in dir.
func sweepStale(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, tempDownload) && !strings.HasPrefix(name, tempProgram) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// stallReader cancels the request when the body delivers nothing for the stall time. Every byte that arrives restarts
// the wait, so a slow link that keeps delivering is never cut off.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
	d     time.Duration
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(s.d)
	}
	return n, err
}

// download streams the body into w and returns its SHA-256. A body shorter than its Content-Length, longer than the
// limit or silent for the stall time is an error.
func (c *Cache) download(parent context.Context, url string, w io.Writer) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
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
	stall := cmp.Or(c.stall, stallTimeout)
	timer := time.AfterFunc(stall, cancel)
	defer timer.Stop()
	limit := cmp.Or(c.maxBytes, maxDownload)
	body := &io.LimitedReader{R: &stallReader{r: resp.Body, timer: timer, d: stall}, N: limit + 1}
	got, err := sumOf(io.TeeReader(body, w))
	switch {
	case parent.Err() != nil && err != nil:
		return "", fmt.Errorf("cancelled: %w", parent.Err())
	case ctx.Err() != nil && err != nil:
		return "", fmt.Errorf("no data for %s", stall)
	case err != nil:
		return "", err
	case body.N <= 0:
		return "", fmt.Errorf("the download is larger than %d MB", limit>>20)
	}
	return got, nil
}

// install turns the verified download into the executable at dest, through a temp file and a rename.
func (c *Cache) install(downloaded string, src Source, dest, dir string) error {
	prog, err := os.CreateTemp(dir, tempProgram+"*")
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
	programSum, err := fileSum(prog.Name())
	if err != nil {
		return err
	}
	// The record goes first, so a program that is visible always has its record beside it. Neither is replaced when the
	// other process already put the right one there: replacing a file a reader has open is refused on Windows.
	if src.Archive != archiveNone && recordedSum(dest, src.SHA256) != programSum {
		if err := c.writeRecord(dir, dest, src.SHA256, programSum); err != nil {
			return err
		}
	}
	if verified(src, dest) {
		return nil
	}
	return c.place(prog.Name(), dest)
}

// writeRecord saves the program's checksum next to it, through a temporary file and a rename so a reader never sees half of it.
// Where the record cannot be replaced (Windows refuses a rename onto a file another process holds or has just written)
// and the record there already holds exactly these bytes, the other process won and its record is the result.
func (c *Cache) writeRecord(dir, dest, pin, programSum string) error {
	tmp, err := os.CreateTemp(dir, tempProgram+"*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(pin + " " + programSum + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return c.move(tmp.Name(), dest+sumSuffix)
}

// move renames from onto to. When the rename is refused (Windows refuses to replace a file another process holds
// open, or has just written) the result is the file already at to once it holds exactly these bytes: it waits for that
// state, and returns the refusal when the wait runs out.
func (c *Cache) move(from, to string) error {
	rename := c.rename
	if rename == nil {
		rename = os.Rename
	}
	err := rename(from, to)
	if err == nil || sameContent(from, to) {
		return nil
	}
	limit := c.settle
	if limit == 0 {
		limit = settleTimeout
	}
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
		if sameContent(from, to) {
			return nil
		}
	}
	return err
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

var (
	errMissingMember = errors.New("program not found in the archive")
	// errNotRegular is a member that carries the program's name but is a link or a directory: its content would be a
	// path, not a program.
	errNotRegular = errors.New("the archive member is not a regular file")
)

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
		if !zf.Mode().IsRegular() {
			return fmt.Errorf("%w: %s", errNotRegular, member)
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
