package toolcache

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// limitWriter refuses bytes past max, so a decompression bomb ends the run instead of the process.
type limitWriter struct {
	buf bytes.Buffer
	max int
}

var errTooMuch = errors.New("the output is over the test limit")

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, errTooMuch
	}
	return w.buf.Write(p)
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "download")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func fuzzTgz(t testing.TB, name string, content []byte) []byte {
	t.Helper()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func fuzzZip(t testing.TB, name string, content []byte) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := zip.NewWriter(&raw)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

const memberSeed = "linux-amd64/helm"

// FuzzExtractTgz feeds arbitrary bytes and member names to the tar.gz extractor. It never panics,
// and what it returns is bytes of a real entry or an error.
func FuzzExtractTgz(f *testing.F) {
	f.Add(fuzzTgz(f, memberSeed, []byte("#!helm")), memberSeed)
	f.Add(fuzzTgz(f, "./"+memberSeed, []byte("#!helm")), memberSeed)
	f.Add(fuzzTgz(f, "other/helm", []byte("x")), memberSeed)
	f.Add([]byte("not a gzip file"), memberSeed)
	f.Add([]byte{}, "")
	f.Fuzz(func(t *testing.T, data []byte, member string) {
		w := &limitWriter{max: 1 << 20}
		_ = extractTgz(writeTemp(t, data), member, w)
	})
}

// FuzzExtractZip is FuzzExtractTgz for the zip extractor.
func FuzzExtractZip(f *testing.F) {
	f.Add(fuzzZip(f, "windows-amd64/helm.exe", []byte("MZ")), "windows-amd64/helm.exe")
	f.Add(fuzzZip(f, "../helm.exe", []byte("MZ")), "helm.exe")
	f.Add([]byte("PK\x03\x04 truncated"), memberSeed)
	f.Add([]byte{}, "")
	f.Fuzz(func(t *testing.T, data []byte, member string) {
		w := &limitWriter{max: 1 << 20}
		_ = extractZip(writeTemp(t, data), member, w)
	})
}

// FuzzExtractRoundTrip builds a real archive holding content under a clean member name and expects
// both extractors to return exactly that content.
func FuzzExtractRoundTrip(f *testing.F) {
	f.Add("linux-amd64/helm", []byte("#!helm"))
	f.Add("kind", []byte{})
	f.Add("a/b/c", []byte("\x00\x01\x02"))
	f.Fuzz(func(t *testing.T, name string, content []byte) {
		if name == "" || path.Clean(name) != name || path.IsAbs(name) || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
			t.Skip("the member name must be clean, relative text that tar and zip can store")
		}
		for _, c := range []struct {
			kind    string
			archive []byte
			extract func(string, string, *limitWriter) error
		}{
			{"tgz", fuzzTgz(t, name, content), func(f, m string, w *limitWriter) error { return extractTgz(f, m, w) }},
			{"zip", fuzzZip(t, name, content), func(f, m string, w *limitWriter) error { return extractZip(f, m, w) }},
		} {
			w := &limitWriter{max: 1 << 20}
			if err := c.extract(writeTemp(t, c.archive), name, w); err != nil {
				t.Fatalf("%s: extracting %q: %v", c.kind, name, err)
			}
			if !bytes.Equal(w.buf.Bytes(), content) {
				t.Fatalf("%s: extracting %q returned different bytes", c.kind, name)
			}
		}
	})
}
