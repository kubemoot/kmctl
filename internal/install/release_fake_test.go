package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGitHub serves the Kubemoot releases the way GitHub does, from memory.
type fakeGitHub struct {
	versions []string // finals that carry the installer manifests
	noAsset  []string // finals published before the manifests were
	tamper   bool     // the tarball does not match checksums.txt
	noBundle bool     // the release has no signature file
	offline  bool
	// candidates are published prereleases on their rc tags with the manifests; drafts are unpublished ones.
	candidates, drafts []string
	downloads          []string // the URLs fetched
	t                  *testing.T
}

func defaultGitHub(t *testing.T) *fakeGitHub {
	return &fakeGitHub{versions: []string{"0.98.0", "0.99.0", "0.97.1"}, noAsset: []string{"0.96.0"}, t: t}
}

func (g *fakeGitHub) client() *http.Client {
	return &http.Client{Transport: roundTrip(g.serve)}
}

func (g *fakeGitHub) serve(r *http.Request) (*http.Response, error) {
	if g.offline {
		return nil, errors.New("dial tcp: no such host")
	}
	if strings.HasSuffix(r.URL.Path, "/releases") {
		return respond(200, g.list()), nil
	}
	g.downloads = append(g.downloads, r.URL.Path)
	name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch name {
	case manifestsAsset:
		tarball := manifestsTarball(g.t)
		if g.tamper {
			tarball = append(tarball, 0)
		}
		return respond(200, string(tarball)), nil
	case checksumsAsset:
		return respond(200, fmt.Sprintf("%s  %s\n", digest(manifestsTarball(g.t)), manifestsAsset)), nil
	case bundleAsset:
		return respond(200, "{}"), nil
	}
	return respond(404, "not found"), nil
}

func (g *fakeGitHub) list() string {
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	type rel struct {
		Tag        string  `json:"tag_name"`
		Draft      bool    `json:"draft"`
		Prerelease bool    `json:"prerelease"`
		Assets     []asset `json:"assets"`
	}
	var out []rel
	for _, v := range g.versions {
		a := []asset{{manifestsAsset, "https://dl.test/" + releaseTagPref + v + "/" + manifestsAsset}, {checksumsAsset, "https://dl.test/" + releaseTagPref + v + "/" + checksumsAsset}}
		if !g.noBundle {
			a = append(a, asset{bundleAsset, "https://dl.test/" + releaseTagPref + v + "/" + bundleAsset})
		}
		out = append(out, rel{Tag: releaseTagPref + v, Assets: a})
	}
	for i, v := range append(append([]string{}, g.candidates...), g.drafts...) {
		a := []asset{{manifestsAsset, "https://dl.test/" + releaseTagPref + v + "/" + manifestsAsset}, {checksumsAsset, "https://dl.test/" + releaseTagPref + v + "/" + checksumsAsset}, {bundleAsset, "https://dl.test/" + releaseTagPref + v + "/" + bundleAsset}}
		out = append(out, rel{Tag: releaseTagPref + v, Prerelease: true, Draft: i >= len(g.candidates), Assets: a})
	}
	for _, v := range g.noAsset {
		out = append(out, rel{Tag: releaseTagPref + v, Assets: []asset{{"kubemoot_" + v + ".intoto.jsonl", "https://dl.test/x"}}})
	}
	out = append(out, rel{Tag: releaseTagPref + "1.0.0-rc.1", Prerelease: true}, rel{Tag: "vllm-chart-v0.3.0"})
	data, _ := json.Marshal(out)
	return string(data)
}

func respond(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// manifestsTarball packs testdata/manifests the way the release does.
func manifestsTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range installerFiles {
		data, err := os.ReadFile(filepath.Join("testdata", "manifests", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: f, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(data)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

// fakeVerifier stands in for the Sigstore verification, which has its own tests.
type fakeVerifier struct {
	err    error
	called int
}

func (f *fakeVerifier) Verify(_, _ []byte) error { f.called++; return f.err }

type tarEntry struct {
	name, body, link string
}

// tarOf builds a tar.gz; an entry with a link is a symlink.
func tarOf(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link != "" {
			h = &tar.Header{Name: e.name, Linkname: e.link, Typeflag: tar.TypeSymlink}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(e.body))
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}
