package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tarball builds a tar.gz of name/content pairs, in the order given.
func tarball(t testing.TB, typeflag byte, entries ...[2]string) []byte {
	t.Helper()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e[0], Typeflag: typeflag, Mode: 0o600, Size: int64(len(e[1]))}
		if typeflag == tar.TypeSymlink {
			h.Size, h.Linkname = 0, e[1]
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e[1])); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

// FuzzUnpack feeds arbitrary bytes to the manifests archive extractor. Whatever the archive holds,
// nothing is written outside the directory it was given, only regular files are written, and the
// total stays under the limit.
func FuzzUnpack(f *testing.F) {
	f.Add(tarball(f, tar.TypeReg, [2]string{"operator-values.yaml", "a: b\n"}, [2]string{"crew/crew.yaml", "kind: Crew\n"}))
	f.Add(tarball(f, tar.TypeReg, [2]string{"../escape.yaml", "x"}))
	f.Add(tarball(f, tar.TypeReg, [2]string{"a/../../escape.yaml", "x"}))
	f.Add(tarball(f, tar.TypeReg, [2]string{"/etc/passwd", "x"}))
	for _, bad := range []string{"..\\x", "a\\b", "C:x", "C:\\x", "\\\\host\\share\\x", ".", ""} {
		f.Add(tarball(f, tar.TypeReg, [2]string{bad, "x"}))
	}
	f.Add(tarball(f, tar.TypeSymlink, [2]string{"link", "/etc/passwd"}))
	f.Add([]byte("not a gzip file"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		root := t.TempDir()
		dir := filepath.Join(root, "out")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		_ = unpack(data, dir)
		if total := assertContained(t, root, dir); total > maxUnpacked {
			t.Fatalf("unpack wrote %d bytes, over the %d limit", total, maxUnpacked)
		}
	})
}

// assertContained fails when anything under root but outside dir exists, or when dir holds anything
// but directories and regular files. It returns the bytes the files hold.
func assertContained(t *testing.T, root, dir string) int64 {
	t.Helper()
	var total int64
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || p == root || p == dir {
			return err
		}
		if rel, relErr := filepath.Rel(dir, p); relErr != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("unpack wrote %s outside %s", p, dir)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			t.Fatalf("unpack wrote %s, which is not a regular file", p)
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// manifestsName is the archive name the checksum seeds list.
const manifestsName = "manifests.tar.gz"

// FuzzCheckSum feeds arbitrary sha256sum files and names. A match means the file lists the bytes'
// real digest, in any letter case, and a binary-mode marker on the name does not change the answer.
func FuzzCheckSum(f *testing.F) {
	data := []byte("manifests")
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	f.Add([]byte(hexSum+"  "+manifestsName+"\n"), manifestsName, data)
	f.Add([]byte(strings.ToUpper(hexSum)+" *"+manifestsName+"\n"), manifestsName, data)
	f.Add([]byte(strings.Repeat("0", 64)+"  "+manifestsName+"\n"), manifestsName, data)
	f.Add([]byte("garbage line\n\n  \n"), manifestsName, data)
	f.Add([]byte{}, "", []byte{})
	f.Fuzz(func(t *testing.T, sums []byte, name string, payload []byte) {
		if checkSum(sums, name, payload) != nil {
			return
		}
		want := sha256.Sum256(payload)
		if !strings.Contains(strings.ToLower(string(sums)), hex.EncodeToString(want[:])) {
			t.Fatalf("checkSum accepted %q without its digest in the sums file", name)
		}
	})
}

// FuzzParseServerAddress feeds arbitrary typed server addresses. An accepted address is an http or
// https base URL with a host and no trailing slash, and parsing it again changes nothing.
func FuzzParseServerAddress(f *testing.F) {
	for _, s := range []string{
		"gaming-pc", "gaming-pc:11434", "http://gaming-pc:11434", "https://host.example/", "10.0.0.5",
		"[::1]:11434", "http://", "://x", "ftp://host", "  host  ", "", "host:notaport", "http://user@host:1/path?q=1",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, typed string) {
		base, err := ParseServerAddress(typed)
		if err != nil {
			return
		}
		u, perr := url.Parse(base)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			t.Fatalf("ParseServerAddress(%q) = %q, not an http or https base URL with a host", typed, base)
		}
		if strings.HasSuffix(base, "/") {
			t.Fatalf("ParseServerAddress(%q) = %q, which ends in a slash", typed, base)
		}
		if again, err := ParseServerAddress(base); err != nil || again != base {
			t.Fatalf("ParseServerAddress(%q) = %q, but parsing that gives %q, %v", typed, base, again, err)
		}
	})
}
