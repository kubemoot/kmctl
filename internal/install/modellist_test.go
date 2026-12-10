package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/accel"
)

func TestOllamaVersionIsNamed(t *testing.T) {
	ctx := context.Background()
	find := func(routes map[string]string) HostServer {
		t.Helper()
		got := newTestDeps(t, depsOpts{http: hostRoutes(routes)}).DetectHostServers(ctx, "")
		if len(got) != 1 {
			t.Fatalf("found %+v", got)
		}
		return got[0]
	}
	h := find(map[string]string{"/api/tags": ollamaTags, "/api/version": `{"version":"0.9.1"}`})
	expect(t, h.Version == "0.9.1" && h.Name() == "Ollama 0.9.1", "version: %+v", h)
	expect(t, h.Where() == "Ollama 0.9.1 on this machine (http://localhost:11434)", "where: %q", h.Where())
	expect(t, strings.HasPrefix(h.Describe(), "Ollama 0.9.1 at http://localhost:11434 with "), "describe: %q", h.Describe())
	expect(t, serverLine(ModelChoice{Host: &h}) == h.Where(), "the decision line differs")
	opts := modelOptions([]HostServer{h}, true)
	expect(t, opts[0].Key == "Ollama 0.9.1 on this machine (http://localhost:11434)", "menu label %q", opts[0].Key)
	rc := find(map[string]string{"/api/tags": ollamaTags, "/api/version": `{"version":"0.12.0-rc1"}`})
	expect(t, rc.Version == "0.12.0-rc1", "rc: %+v", rc)
	// no version, an unreadable one and a malformed one leave the text as it was
	for name, body := range map[string]string{"absent": "", "not json": "<html>", "empty": `{"version":""}`,
		"no key": `{"v":"1"}`, "wrong type": `{"version":7}`, "not a version": `{"version":"x y\nz"}`, "too long": `{"version":"1.` + strings.Repeat("0", 60) + `"}`} {
		routes := map[string]string{"/api/tags": ollamaTags}
		if body != "" {
			routes["/api/version"] = body
		}
		h := find(routes)
		expect(t, h.Version == "" && h.Name() == "Ollama" && h.Where() == "Ollama on this machine (http://localhost:11434)", "%s: %+v", name, h)
	}
	expect(t, HostServer{Label: "vLLM"}.Name() == "vLLM", "other engines have no version")
}

func writeModels(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "models.yaml"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestModelListComesFromTheManifests(t *testing.T) {
	dir := t.TempDir()
	copyManifests(t, dir)
	writeModels(t, dir, "overheadGB: 0.5\nmodels:\n  - ollama: qwen2.5:1.5b\n    contextLength: 4096\n    sizeGB: 7\n    contextGBPer16k: 0.5\n    tested: true\n")
	rig, err := installWith(t, nil, nil, Options{Manifests: dir, DryRun: true})
	expect(t, err == nil, "install: %v", err)
	expectContains(t, rig.out.String(), "qwen2.5:1.5b")
	in := &Installer{models: mustLoad(t, dir)}
	entries, _ := in.menu(&HostServer{}, accel.Result{})
	expect(t, len(entries) == 1 && entries[0].Model.SizeGB == 7 && entries[0].Model.Tested, "menu from the manifests list: %+v", entries)
	files := map[string]string{"models.yaml": "overheadGB: 0.5\nmodels:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: 1\n    tested: true\n"}
	got, err := loadKnownModels(files)
	expect(t, err == nil && len(got) == 1 && got[0].Tested, "got %+v, %v", got, err)
}

func TestModelListMissingOrBadRefuses(t *testing.T) {
	dir := t.TempDir()
	copyManifests(t, dir, "models.yaml")
	rig, err := installWith(t, nil, nil, Options{Manifests: dir})
	expectContains(t, message(err), "lacks models.yaml")
	expect(t, !rig.runner.has("helm upgrade"), "went on without the list")
	for name, text := range map[string]string{
		"malformed":   "models: [",
		"unknown key": entryText("    measured: true\n"),
		"bad value":   entryText("    tested: maybe\n"),
		"empty":       "",
	} {
		d := t.TempDir()
		copyManifests(t, d)
		writeModels(t, d, text)
		rig, err := installWith(t, nil, nil, Options{Manifests: d})
		expectContains(t, message(err), "The model list in the Kubemoot manifests is not valid", "models.yaml", "Nothing was changed")
		expect(t, err != nil && !rig.runner.has("helm upgrade"), "%s: went on", name)
	}
}

func mustLoad(t *testing.T, dir string) []KnownModel {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "models.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	models, err := loadKnownModels(map[string]string{"models.yaml": string(data)})
	if err != nil {
		t.Fatal(err)
	}
	return models
}

func TestFinalInstructionsPointToOllamaPsOnlyForAHostOllama(t *testing.T) {
	o := &ollamaFake{}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", hostYes) == nil, "install failed\n%s", rig.out)
	expectContains(t, rig.out.String(), "`ollama ps` shows whether the model runs fully on the GPU", "100% GPU", "partly on the CPU (slower)")
	cpu := newRig(t, "ollama-local", depsOpts{})
	expect(t, cpu.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, NoAsk: true}) == nil, "cpu install failed")
	expectAbsent(t, cpu.out.String(), "ollama ps")
	expect(t, !strings.Contains(rig.out.String(), "ollama run"), "the model was warmed")
}

func TestAcceleratorLineNamesFreeMemoryInTheInstall(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, "NVIDIA GeForce RTX 5070 Laptop GPU, 8151, 7578\n")
	expect(t, rig.install("", hostYes) == nil, "install failed")
	expectContains(t, rig.out.String(), "Found an NVIDIA GeForce RTX 5070 Laptop GPU with 8 GB (7.4 GB free).")
}
