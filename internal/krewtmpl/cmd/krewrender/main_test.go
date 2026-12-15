package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	metaFile  = "metadata.json"
	metaBody  = `{"tag":"v9.8.7","version":"9.8.8-SNAPSHOT-abc1234"}`
	tmplFile  = "template.yaml"
	tmplBody  = `uri: {{addURIAndSha "https://example.test/{{ .TagName }}/a_{{ .TagName }}.zip" .TagName }}`
	archive   = "a_v9.8.7.zip"
	flagDistS = "-dist"
)

// build is a dist directory with the metadata and, when withArchive, the one archive the template names.
func build(t *testing.T, withArchive bool) (dist, template string) {
	t.Helper()
	dist = t.TempDir()
	write(t, filepath.Join(dist, metaFile), metaBody)
	if withArchive {
		write(t, filepath.Join(dist, archive), "zip bytes")
	}
	template = filepath.Join(t.TempDir(), tmplFile)
	write(t, template, tmplBody)
	return dist, template
}

func write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRenderUsesTheTagOfTheBuildAndTheRealSum(t *testing.T) {
	dist, template := build(t, true)
	var out bytes.Buffer
	if err := run([]string{"render", "-template", template, flagDistS, dist}, &out); err != nil {
		t.Fatal(err)
	}
	// sha256 of "zip bytes"
	if got := out.String(); !strings.HasPrefix(got, "uri: uri: https://example.test/v9.8.7/"+archive+"\n    sha256: ") || strings.Contains(got, strings.Repeat("0", 64)) {
		t.Errorf("rendered %q", got)
	}
}

func TestRenderWritesTheFileAndHonoursTagAndMissingOK(t *testing.T) {
	dist, template := build(t, false)
	out := filepath.Join(t.TempDir(), "kmoot.yaml")
	if err := run([]string{"render", "-template", template, flagDistS, dist, "-out", out}, new(bytes.Buffer)); err == nil {
		t.Fatal("a missing archive must fail without -missing-ok")
	}
	args := []string{"render", "-template", template, flagDistS, dist, "-out", out, "-missing-ok", "-tag", "v1.0.0"}
	if err := run(args, new(bytes.Buffer)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	if !strings.Contains(string(data), "https://example.test/v1.0.0/a_v1.0.0.zip") || !strings.Contains(string(data), strings.Repeat("0", 64)) {
		t.Errorf("manifest %q", data)
	}
}

func TestMetadataPrintsTheTagAndTheVersion(t *testing.T) {
	dist, _ := build(t, false)
	for field, want := range map[string]string{"tag": "v9.8.7", "version": "9.8.8-SNAPSHOT-abc1234"} {
		var out bytes.Buffer
		if err := run([]string{"metadata", flagDistS, dist, field}, &out); err != nil || out.String() != want+"\n" {
			t.Errorf("%s: %q %v", field, out.String(), err)
		}
	}
}

func TestBadUsageIsRefused(t *testing.T) {
	dist, template := build(t, true)
	for name, args := range map[string][]string{
		"no command":          {},
		"an unknown command":  {"publish"},
		"an unknown field":    {"metadata", flagDistS, dist, "date"},
		"no field":            {"metadata", flagDistS, dist},
		"two fields":          {"metadata", flagDistS, dist, "tag", "version"},
		"no metadata":         {"metadata", flagDistS, t.TempDir(), "tag"},
		"a missing template":  {"render", "-template", template + ".none", flagDistS, dist},
		"an unknown flag":     {"render", "-nosuchflag"},
		"no metadata to read": {"render", "-template", template, flagDistS, t.TempDir()},
	} {
		if err := run(args, new(bytes.Buffer)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
