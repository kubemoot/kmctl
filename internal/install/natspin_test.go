package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pinFile = "apiVersion: v2\nname: pin\nversion: 0.0.0\ndependencies:\n  - name: nats\n    version: 2.15.3\n    repository: https://example.test/\n"

func TestNatsChartPinReadsVersionAndRepository(t *testing.T) {
	got, err := natsChartPin(map[string]string{natsChartFile: pinFile})
	expect(t, err == nil && got.Version == "2.15.3" && got.Repository == "https://example.test/", "got %+v, %v", got, err)
}

func TestNatsChartPinIgnoresOtherDependencies(t *testing.T) {
	text := "dependencies:\n  - name: other\n    version: 9.9.9\n    repository: https://other.test/\n  - name: nats\n    version: 2.15.3\n    repository: https://nats.test/charts/\n"
	got, err := natsChartPin(map[string]string{natsChartFile: text})
	expect(t, err == nil && got.Version == "2.15.3" && got.Repository == "https://nats.test/charts/", "got %+v, %v", got, err)
}

func TestNatsChartPinRefusesAnUnusablePin(t *testing.T) {
	cases := map[string]map[string]string{
		"missing file":     {},
		"no dependency":    {natsChartFile: "name: pin\nversion: 0.0.0\n"},
		"other dependency": {natsChartFile: "dependencies:\n  - name: other\n    version: 1.2.3\n"},
		"a range":          {natsChartFile: "dependencies:\n  - name: nats\n    version: 2.15.x\n    repository: https://example.test/\n"},
		"empty version":    {natsChartFile: "dependencies:\n  - name: nats\n"},
		"no repository":    {natsChartFile: "dependencies:\n  - name: nats\n    version: 2.15.3\n"},
		"plain http":       {natsChartFile: "dependencies:\n  - name: nats\n    version: 2.15.3\n    repository: http://example.test/\n"},
		"not yaml":         {natsChartFile: "dependencies: [unclosed"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := natsChartPin(files)
			expect(t, err != nil && got == (ChartPin{}), "want an error, got %+v, %v", got, err)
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
	expect(t, rig.runner.has("helm", "upgrade --install nats nats", "--repo https://nats-io.github.io/k8s/helm/charts/", "--version 2.15.3"), "NATS must be installed at the pinned version: %v", rig.runner.ran())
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

// The pin is the one source of the repository too: a mirror named there is the one helm is given.
func TestInstallTakesTheNatsRepositoryFromThePin(t *testing.T) {
	dir := t.TempDir()
	copyManifests(t, dir)
	mirror := "apiVersion: v2\nname: pin\nversion: 0.0.0\ndependencies:\n  - name: nats\n    version: 2.15.3\n    repository: https://mirror.test/charts/\n"
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(natsChartFile)), []byte(mirror), 0o600); err != nil {
		t.Fatal(err)
	}
	rig, err := installWith(t, defaultGitHub(t), nil, Options{Manifests: dir})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("helm", "upgrade --install nats nats", "--repo https://mirror.test/charts/"), "helm must use the pinned repository: %v", rig.runner.ran())
	expect(t, !rig.runner.has("helm", "nats-io.github.io"), "no built-in repository may be used: %v", rig.runner.ran())
}
