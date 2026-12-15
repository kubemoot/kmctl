package krewtmpl

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTag   = "v1.2.3"
	testSum   = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	archiveTA = "kubectl-kmoot_v1.2.3_linux_amd64.tar.gz"
	urlPrefix = "https://example.test/download/"
	oneEntry  = `uri: {{addURIAndSha "` + urlPrefix + `{{ .TagName }}/kubectl-kmoot_{{ .TagName }}_linux_amd64.tar.gz" .TagName }}`
)

func TestRenderPutsTheTagInTheAddressAndTheSumBelowIt(t *testing.T) {
	out, err := Render(oneEntry, testTag, FixedSHA(testSum))
	if err != nil {
		t.Fatal(err)
	}
	want := "uri: uri: " + urlPrefix + testTag + "/" + archiveTA + "\n    sha256: " + testSum
	if string(out) != want {
		t.Errorf("rendered %q, want %q", out, want)
	}
}

func TestRenderRefusesWhatTheBotWouldRefuse(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		sha  SHAFunc
		want string
	}{
		"a template that does not parse": {"{{ .TagName", FixedSHA(testSum), "parse the template"},
		"a function the bot lacks":       {"{{ nosuchfunc }}", FixedSHA(testSum), "parse the template"},
		"a value the bot does not set":   {"{{ .Version }}", FixedSHA(testSum), "render the template"},
		"an address that does not parse": {`{{addURIAndSha "{{ .TagName" .TagName }}`, FixedSHA(testSum), "render the template"},
		"a checksum that cannot be had":  {oneEntry, func(string) (string, error) { return "", errors.New("no such archive") }, "the checksum of " + urlPrefix},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Render(c.text, testTag, c.sha); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error holding %q, got %v", c.want, err)
			}
		})
	}
}

func TestRenderWithEmptyTextIsEmpty(t *testing.T) {
	out, err := Render("", testTag, FixedSHA(testSum))
	if err != nil || len(out) != 0 {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDistSHAHashesTheArchiveOfTheSameName(t *testing.T) {
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, archiveTA), []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	want, err := FileSHA256(filepath.Join(dist, archiveTA))
	if err != nil || len(want) != 64 {
		t.Fatalf("%q %v", want, err)
	}
	got, err := DistSHA(dist, false)(urlPrefix + testTag + "/" + archiveTA)
	if err != nil || got != want {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}

func TestDistSHAMissingArchive(t *testing.T) {
	uri := urlPrefix + testTag + "/" + archiveTA
	if _, err := DistSHA(t.TempDir(), false)(uri); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing archive is an error: %v", err)
	}
	got, err := DistSHA(t.TempDir(), true)(uri)
	if err != nil || got != ZeroSHA || len(ZeroSHA) != 64 {
		t.Fatalf("missing-ok gives the zero sum: %q %v", got, err)
	}
}

func TestDistSHAReadsNothingOutsideDist(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The address's last element is the file name; a path in front of it never leaves dist.
	if _, err := DistSHA(t.TempDir(), false)("https://example.test/../../" + filepath.ToSlash(outside) + "/evil"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("only dist is read: %v", err)
	}
}

func TestReadMetadata(t *testing.T) {
	for name, c := range map[string]struct {
		body    string
		want    Metadata
		wantErr string
	}{
		"a snapshot":     {`{"project_name":"kmctl","tag":"v0.98.0-rc.5","version":"0.98.1-SNAPSHOT-abc"}`, Metadata{"v0.98.0-rc.5", "0.98.1-SNAPSHOT-abc"}, ""},
		"no tag":         {`{"version":"1.0.0"}`, Metadata{}, "no tag or no version"},
		"no version":     {`{"tag":"v1.0.0"}`, Metadata{}, "no tag or no version"},
		"not json":       {`tag: v1`, Metadata{}, "metadata.json"},
		"an empty file":  {``, Metadata{}, "metadata.json"},
		"another shape":  {`[]`, Metadata{}, "metadata.json"},
		"extra fields":   {`{"tag":"v1.0.0","version":"1.0.0","commit":"x"}`, Metadata{"v1.0.0", "1.0.0"}, ""},
		"numbers as tag": {`{"tag":1,"version":"1"}`, Metadata{}, "metadata.json"},
	} {
		t.Run(name, func(t *testing.T) {
			dist := t.TempDir()
			if err := os.WriteFile(filepath.Join(dist, "metadata.json"), []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := ReadMetadata(dist)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("want %q, got %v", c.wantErr, err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	if _, err := ReadMetadata(t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no metadata.json: %v", err)
	}
}
