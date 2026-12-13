package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pinFile = "apiVersion: v2\nname: pin\nversion: 0.0.0\ndependencies:\n  - name: nats\n    version: 2.15.3\n    repository: https://example.test/\n"

func TestNatsChartVersionReadsThePin(t *testing.T) {
	got, err := natsChartVersion(map[string]string{natsChartFile: pinFile})
	expect(t, err == nil && got == "2.15.3", "got %q, %v", got, err)
}

func TestNatsChartVersionIgnoresOtherDependencies(t *testing.T) {
	text := "dependencies:\n  - name: other\n    version: 9.9.9\n  - name: nats\n    version: 2.15.3\n"
	got, err := natsChartVersion(map[string]string{natsChartFile: text})
	expect(t, err == nil && got == "2.15.3", "got %q, %v", got, err)
}

func TestNatsChartVersionRefusesAnUnusablePin(t *testing.T) {
	cases := map[string]map[string]string{
		"missing file":     {},
		"no dependency":    {natsChartFile: "name: pin\nversion: 0.0.0\n"},
		"other dependency": {natsChartFile: "dependencies:\n  - name: other\n    version: 1.2.3\n"},
		"a range":          {natsChartFile: "dependencies:\n  - name: nats\n    version: 2.15.x\n"},
		"empty version":    {natsChartFile: "dependencies:\n  - name: nats\n"},
		"not yaml":         {natsChartFile: "dependencies: [unclosed"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := natsChartVersion(files)
			expect(t, err == nil == false && got == "", "want an error, got %q, %v", got, err)
			if err != nil {
				expect(t, strings.Contains(err.Error(), "The NATS chart is not pinned") && strings.Contains(err.Error(), "Nothing was changed"), "unclear error: %v", err)
			}
		})
	}
}

// The install deploys exactly the chart the installer files pin, not the newest one.
func TestInstallDeploysThePinnedNatsChart(t *testing.T) {
	abs, _ := filepath.Abs("testdata/manifests")
	rig, err := installWith(t, defaultGitHub(t), nil, Options{Manifests: abs})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("helm", "upgrade --install nats nats", "--version 2.15.3"), "NATS must be installed at the pinned version: %v", rig.runner.ran())
}

// A manifests directory without the pin is refused before anything changes.
func TestInstallRefusesManifestsWithoutTheNatsPin(t *testing.T) {
	dir := t.TempDir()
	copyManifests(t, dir, natsChartFile)
	rig, err := installWith(t, defaultGitHub(t), nil, Options{Manifests: dir})
	expectContains(t, message(err), natsChartFile)
	expect(t, !rig.runner.has("helm", "upgrade --install nats"), "nothing may be installed: %v", rig.runner.ran())
}

// A manifests directory whose pin names no usable version stops the install with the pin's own message.
func TestInstallRefusesAnUnusableNatsPin(t *testing.T) {
	dir := t.TempDir()
	copyManifests(t, dir)
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(natsChartFile)), []byte("name: pin\nversion: 0.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rig, err := installWith(t, defaultGitHub(t), nil, Options{Manifests: dir})
	expectContains(t, message(err), "The NATS chart is not pinned", "Nothing was changed")
	expect(t, !rig.runner.has("helm", "upgrade --install nats"), "nothing may be installed: %v", rig.runner.ran())
}
