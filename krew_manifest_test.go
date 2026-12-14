package main

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"text/template"

	"sigs.k8s.io/yaml"
)

// .krew.yaml is the template the krew-release-bot renders at each release. These tests render
// it the way the bot does (its addURIAndSha function, the tag as the only value) and check the
// result against .goreleaser.yaml, so a platform, an archive name or the binary name cannot
// drift between the two.

const (
	krewTemplate  = ".krew.yaml"
	krewTestTag   = "v1.2.3"
	krewBinary    = "kubectl-kmoot"
	krewLicense   = "LICENSE"
	windowsOS     = "windows"
	krewFakeSHA   = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	releaseURLFmt = "https://github.com/kubemoot/kmctl/releases/download/%s/%s"
)

type krewFile struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type krewPlatform struct {
	Selector struct {
		MatchLabels map[string]string `json:"matchLabels"`
	} `json:"selector"`
	URI    string     `json:"uri"`
	SHA256 string     `json:"sha256"`
	Files  []krewFile `json:"files"`
	Bin    string     `json:"bin"`
}

type krewPlugin struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Version          string         `json:"version"`
		Homepage         string         `json:"homepage"`
		ShortDescription string         `json:"shortDescription"`
		Description      string         `json:"description"`
		Platforms        []krewPlatform `json:"platforms"`
	} `json:"spec"`
}

type goreleaserArchives struct {
	Builds []struct {
		Binary string   `json:"binary"`
		Goos   []string `json:"goos"`
		Goarch []string `json:"goarch"`
	} `json:"builds"`
	Archives []struct {
		NameTemplate    string   `json:"name_template"`
		Formats         []string `json:"formats"`
		Files           []string `json:"files"`
		FormatOverrides []struct {
			Goos    string   `json:"goos"`
			Formats []string `json:"formats"`
		} `json:"format_overrides"`
	} `json:"archives"`
}

// renderKrewTemplate renders the template as the bot does: addURIAndSha renders the address
// with the tag and adds the uri and a sha256 (a fixed one here, nothing is downloaded).
func renderKrewTemplate(t *testing.T, text, tag string) []byte {
	t.Helper()
	funcs := template.FuncMap{"addURIAndSha": func(url, tagName string) (string, error) {
		var buf bytes.Buffer
		inner, err := template.New("url").Parse(url)
		if err != nil {
			return "", err
		}
		if err := inner.Execute(&buf, struct{ TagName string }{tagName}); err != nil {
			return "", err
		}
		return fmt.Sprintf("uri: %s\n    sha256: %s", buf.String(), krewFakeSHA), nil
	}}
	tmpl, err := template.New(krewTemplate).Funcs(funcs).Parse(text)
	if err != nil {
		t.Fatalf("parse %s: %v", krewTemplate, err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, struct{ TagName string }{tag}); err != nil {
		t.Fatalf("render %s: %v", krewTemplate, err)
	}
	return out.Bytes()
}

func renderedPlugin(t *testing.T) krewPlugin {
	t.Helper()
	text, err := os.ReadFile(krewTemplate)
	if err != nil {
		t.Fatalf("read %s: %v", krewTemplate, err)
	}
	var plugin krewPlugin
	if err := yaml.Unmarshal(renderKrewTemplate(t, string(text), krewTestTag), &plugin); err != nil {
		t.Fatalf("the rendered manifest is not a krew plugin: %v", err)
	}
	return plugin
}

func platformKey(goos, goarch string) string { return goos + "/" + goarch }

// platformDiff names what each side lists that the other lacks, sorted; "" when they agree.
func platformDiff(want, got map[string]bool) string {
	var diffs []string
	for k := range want {
		if !got[k] {
			diffs = append(diffs, "missing "+k)
		}
	}
	for k := range got {
		if !want[k] {
			diffs = append(diffs, "unexpected "+k)
		}
	}
	sort.Strings(diffs)
	return strings.Join(diffs, ", ")
}

func goreleaserConfigForKrew(t *testing.T) goreleaserArchives {
	t.Helper()
	var cfg goreleaserArchives
	loadYAML(t, ".goreleaser.yaml", &cfg)
	if len(cfg.Builds) != 1 || len(cfg.Archives) != 1 {
		t.Fatalf("want one build and one archive in .goreleaser.yaml, got %d and %d", len(cfg.Builds), len(cfg.Archives))
	}
	return cfg
}

// archiveName is the file name goreleaser gives the archive of one platform.
func archiveName(cfg goreleaserArchives, tag, goos, goarch string) string {
	a := cfg.Archives[0]
	name := strings.NewReplacer("{{ .Tag }}", tag, "{{ .Os }}", goos, "{{ .Arch }}", goarch).Replace(strings.TrimSpace(a.NameTemplate))
	format := a.Formats[0]
	for _, o := range a.FormatOverrides {
		if o.Goos == goos {
			format = o.Formats[0]
		}
	}
	return name + "." + format
}

func TestKrewManifest_IsAKmootPlugin(t *testing.T) {
	plugin := renderedPlugin(t)
	if plugin.APIVersion != "krew.googlecontainertools.github.com/v1alpha2" || plugin.Kind != "Plugin" {
		t.Errorf("apiVersion %q kind %q", plugin.APIVersion, plugin.Kind)
	}
	if plugin.Metadata.Name != "kmoot" {
		t.Errorf("plugin name = %q, want kmoot", plugin.Metadata.Name)
	}
	if plugin.Spec.Version != krewTestTag {
		t.Errorf("version = %q, want the tag %q", plugin.Spec.Version, krewTestTag)
	}
	if plugin.Spec.Homepage != "https://kubemoot.org" {
		t.Errorf("homepage = %q", plugin.Spec.Homepage)
	}
	if !strings.Contains(plugin.Spec.ShortDescription, "Kubemoot") {
		t.Errorf("shortDescription %q does not name Kubemoot", plugin.Spec.ShortDescription)
	}
	if plugin.Spec.Description == "" {
		t.Error("description is empty")
	}
}

func TestKrewManifest_ListsEveryPlatformGoreleaserBuilds(t *testing.T) {
	cfg := goreleaserConfigForKrew(t)
	want := map[string]bool{}
	for _, goos := range cfg.Builds[0].Goos {
		for _, arch := range cfg.Builds[0].Goarch {
			want[platformKey(goos, arch)] = true
		}
	}
	got := map[string]bool{}
	for _, p := range renderedPlugin(t).Spec.Platforms {
		got[platformKey(p.Selector.MatchLabels["os"], p.Selector.MatchLabels["arch"])] = true
	}
	if d := platformDiff(want, got); d != "" {
		t.Errorf("krew platforms differ from the goreleaser builds: %s", d)
	}
	if len(got) != 6 {
		t.Errorf("want linux, darwin and windows on amd64 and arm64 (6 platforms), got %d", len(got))
	}
}

func TestKrewManifest_PointsAtTheArchivesGoreleaserWrites(t *testing.T) {
	cfg := goreleaserConfigForKrew(t)
	for _, p := range renderedPlugin(t).Spec.Platforms {
		goos, goarch := p.Selector.MatchLabels["os"], p.Selector.MatchLabels["arch"]
		wantURI := fmt.Sprintf(releaseURLFmt, krewTestTag, archiveName(cfg, krewTestTag, goos, goarch))
		if p.URI != wantURI {
			t.Errorf("%s/%s: uri = %q, want %q", goos, goarch, p.URI, wantURI)
		}
		if len(p.SHA256) != 64 {
			t.Errorf("%s/%s: sha256 = %q", goos, goarch, p.SHA256)
		}
	}
}

func TestKrewManifest_ExtractsTheBinaryAndTheLicense(t *testing.T) {
	cfg := goreleaserConfigForKrew(t)
	if cfg.Builds[0].Binary != krewBinary {
		t.Fatalf("goreleaser binary = %q, want %q", cfg.Builds[0].Binary, krewBinary)
	}
	if !slices.Contains(cfg.Archives[0].Files, krewLicense) {
		t.Errorf("the archive files %v do not hold %s, which krew extracts", cfg.Archives[0].Files, krewLicense)
	}
	for _, p := range renderedPlugin(t).Spec.Platforms {
		goos := p.Selector.MatchLabels["os"]
		binary := krewBinary
		if goos == windowsOS {
			binary += ".exe"
		}
		if p.Bin != binary {
			t.Errorf("%s: bin = %q, want %q", goos, p.Bin, binary)
		}
		want := []krewFile{{From: binary, To: "."}, {From: krewLicense, To: "."}}
		if fmt.Sprint(p.Files) != fmt.Sprint(want) {
			t.Errorf("%s: files = %v, want %v", goos, p.Files, want)
		}
	}
}

func TestPlatformDiff(t *testing.T) {
	a := map[string]bool{"linux/amd64": true, "darwin/arm64": true}
	for name, c := range map[string]struct {
		want, got map[string]bool
		diff      string
	}{
		"equal":      {a, map[string]bool{"darwin/arm64": true, "linux/amd64": true}, ""},
		"missing":    {a, map[string]bool{"linux/amd64": true}, "missing darwin/arm64"},
		"unexpected": {a, map[string]bool{"darwin/arm64": true, "linux/amd64": true, "windows/arm64": true}, "unexpected windows/arm64"},
		"both":       {a, map[string]bool{"linux/amd64": true, "windows/arm64": true}, "missing darwin/arm64, unexpected windows/arm64"},
		"empty":      {nil, nil, ""},
	} {
		if got := platformDiff(c.want, c.got); got != c.diff {
			t.Errorf("%s: %q, want %q", name, got, c.diff)
		}
	}
}

func TestRenderKrewTemplate_CarriesTheTagIntoTheAddress(t *testing.T) {
	out := string(renderKrewTemplate(t, `uri: {{addURIAndSha "https://x/{{ .TagName }}/a_{{ .TagName }}.zip" .TagName }}`, "v9.9.9"))
	if !strings.Contains(out, "uri: https://x/v9.9.9/a_v9.9.9.zip\n    sha256: ") {
		t.Errorf("rendered %q", out)
	}
}
