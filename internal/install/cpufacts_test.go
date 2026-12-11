package install

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const granitePins = "ollama/ollama:0.40.21@sha256:8079c3b9ed3c128e1eb2f5f59157f5ad895b7050eb8a9fcd4c06f496b282c3fd"

// The CPU model, the image and the sizes come from the installer files of the release.
func TestCPUFactsComeFromTheInstallerFiles(t *testing.T) {
	f := testCPUFacts(t, "testdata/manifests-granite")
	expect(t, f.Model == "granite4.1:3b", "model %q", f.Model)
	expect(t, f.Image == granitePins, "the image keeps its tag and digest: %q", f.Image)
	expect(t, f.imageGB() == 3.47 && f.modelGB("nomic-embed-text") == 0.27, "sizes %v %v", f.imageGB(), f.modelGB("nomic-embed-text"))
	expect(t, f.modelGB("nomic-embed-text:latest") == 0.27, "a tag-less name is :latest")
	old := testCPUFacts(t, "testdata/manifests")
	expect(t, old.Model == "qwen2.5:1.5b" && old.imageGB() == 3.8, "an older release: %q %v", old.Model, old.imageGB())
}

// Files that predate the modelServers entry fall back; a missing or empty download list is "size not known".
func TestCPUFactsWithMissingPieces(t *testing.T) {
	f := loadCPUFacts(map[string]string{"operator-values.yaml": "nats:\n  enabled: true\n", "ollama.yaml": "kind: Deployment\n"}, nil)
	expect(t, f.Model == fallbackCPUModel && f.Endpoint == fallbackCPUEndpoint && f.MemoryMiB == fallbackCPUMemory && f.Image == "" && f.imageGB() == 0 && f.modelGB("x") == 0, "%+v", f)
	garbage := loadCPUFacts(map[string]string{"operator-values.yaml": ":\n- ["}, nil)
	expect(t, garbage.Model == fallbackCPUModel, "%+v", garbage)
	other := loadCPUFacts(map[string]string{"operator-values.yaml": "modelServers:\n- type: vllm\n  models:\n  - model: x\n"}, nil)
	expect(t, other.Model == fallbackCPUModel, "only an Ollama server names the CPU model: %q", other.Model)
	rel := testCPUFacts(t, "testdata/manifests-granite")
	expect(t, rel.Endpoint == "http://ollama.ollama:11434" && rel.MemoryMiB == 7168, "the release's endpoint and memory: %+v", rel)
}

func TestImageRepoDropsTagAndDigest(t *testing.T) {
	for in, want := range map[string]string{
		granitePins:                             "ollama/ollama",
		"ollama/ollama:0.34.4":                  "ollama/ollama",
		"ollama/ollama":                         "ollama/ollama",
		"harbor.test:8080/o/ollama:1@sha256:ab": "harbor.test:8080/o/ollama",
	} {
		expect(t, imageRepo(in) == want, "%s -> %s", in, imageRepo(in))
	}
}

// A malformed downloads list is a model list that is not valid, named as such; a wrong size is refused.
func TestMalformedDownloadsAreRefused(t *testing.T) {
	files := testFiles(t, "testdata/manifests-granite")
	files[modelsFile] = strings.Replace(files[modelsFile], "sizeGB: 3.47", "sizeGB: big", 1)
	_, err := loadKnownModels(files)
	expect(t, err != nil && strings.Contains(err.Error(), "model list"), "err = %v", err)
	for _, bad := range []string{"downloads:\n  - sizeGB: 1\n", "downloads:\n  - image: a\n    model: b\n    sizeGB: 1\n", "downloads:\n  - image: a\n    sizeGB: 0\n"} {
		files[modelsFile] = strings.Split(testFiles(t, "testdata/manifests")[modelsFile], "downloads:")[0] + bad
		_, err = loadKnownModels(files)
		expect(t, err != nil, "an incomplete downloads entry is refused: %q", bad)
	}
}

func granitePlan(t *testing.T) *Installer {
	t.Helper()
	files := testFiles(t, "testdata/manifests-granite")
	in := &Installer{embed: "nomic-embed-text"}
	var downloads []downloadSize
	var err error
	if in.models, downloads, err = loadKnownList(files, nil); err != nil {
		t.Fatal(err)
	}
	in.cpu = loadCPUFacts(files, downloads)
	markCPU(in.models, in.cpu.Model)
	return in
}

// --model with the CPU server picks any CPU-capable entry of the list, the default needs no flag, and anything else
// is refused before a probe with the models that do run.
func TestModelFlagWithTheCPUServer(t *testing.T) {
	in := granitePlan(t)
	pick, err := in.cpuPick()
	expect(t, err == nil && pick.Primary() == "granite4.1:3b" && pick.Known != nil, "default: %v %v", pick, err)
	in.O.Model = "qwen2.5:1.5b"
	pick, err = in.cpuPick()
	expect(t, err == nil && pick.Primary() == "qwen2.5:1.5b", "a listed CPU-capable model: %v %v", pick, err)
	in.O.Model = "granite4.1:3b"
	pick, err = in.cpuPick()
	expect(t, err == nil && pick.Primary() == "granite4.1:3b", "the default by name: %v %v", pick, err)
	in.O.Model = "qwen3:8b" // 5.2 + 1.2 + 0.5 GB fits the 7 GiB this release gives its CPU server
	pick, err = in.cpuPick()
	expect(t, err == nil && pick.Primary() == "qwen3:8b", "a larger listed model that fits the release's memory: %v %v", pick, err)
	for _, name := range []string{"qwen3:32b", "qwen3:14b", "no-such-model:1b"} {
		in.O.Model = name
		_, err = in.cpuPick()
		expect(t, err != nil && strings.Contains(err.Error(), "--model "+name+" is not a model the small model server") && strings.Contains(err.Error(), "granite4.1:3b"), "%s: %v", name, err)
	}
}

// The plan names the model, the image's size and the downloads of the release it reads; a size the files do not give
// is said as not known, never as 0.
func TestPlanDownloadsFollowTheInstallerFiles(t *testing.T) {
	in := granitePlan(t)
	pick, _ := in.cpuPick()
	row := in.downloadsRow(ModelChoice{Pick: pick})
	expectContains(t, row, "about 5.8 GB", "the model server 3.5 GB", "the model 2.1 GB", "embeddings 276 MB")
	in.cpu.Downloads = nil
	row = in.downloadsRow(ModelChoice{Pick: pick})
	expectContains(t, row, "the model server size not known", "the model 2.1 GB", "embeddings size not known")
	expectAbsent(t, row, "0 MB", "about")
	expect(t, in.embeddingSizeNote() == "size not known", "note %q", in.embeddingSizeNote())
	expect(t, (&Installer{}).downloadsRow(ModelChoice{Host: &HostServer{Engine: EngineOllama}}) == "", "nothing downloaded, no row")
}

// A dry run against the release's files names its model, and the image reaches the cluster as the file has it.
func TestDryRunNamesTheModelOfTheReleaseFiles(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	abs := mustAbs(t, "testdata/manifests-granite")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, Manifests: abs, DryRun: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "granite4.1:3b")
	expectAbsent(t, rig.out.String(), "qwen2.5")
}

// The Ollama manifest is applied as the release ships it: tag and digest are never stripped.
func TestTheOllamaImageIsDeployedWithItsDigest(t *testing.T) {
	r := cpuRun(t, nil)
	r.manifests = testFiles(t, "testdata/manifests-granite")
	expect(t, r.startModelServer() == nil, "start")
	<-r.job.done
	applied := false
	for _, c := range *r.in.D.Run.(*fakeRunner).calls {
		if strings.Contains(c.Stdin, granitePins) {
			applied = true
		}
	}
	expect(t, applied, "no kubectl apply carried %s", granitePins)
}

// The image is the ollama container of the Deployment, whatever else the file holds.
func TestOllamaImageIsReadAsYAML(t *testing.T) {
	const pin = "ollama/ollama:0.40.21@sha256:aa"
	for name, file := range map[string]string{
		"init container first": "kind: Deployment\nspec:\n  template:\n    spec:\n      initContainers:\n        - name: init\n          image: busybox:1\n      containers:\n        - name: sidecar\n          image: other:1\n        - name: ollama\n          image: " + pin + "\n",
		"list form":            "kind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n        - image: " + pin + "\n          name: ollama\n",
		"several documents":    "kind: Namespace\nmetadata:\n  name: ollama\n---\nkind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n        - name: ollama\n          image: " + pin + "\n---\nkind: Service\n",
	} {
		expect(t, ollamaImageOf(file) == pin, "%s: %q", name, ollamaImageOf(file))
	}
	for name, file := range map[string]string{
		"only a sidecar":   "kind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n        - name: other\n          image: x:1\n",
		"not a Deployment": "kind: Pod\nspec:\n  containers:\n    - name: ollama\n      image: x:1\n",
		"garbage":          ":\n- [",
		"empty":            "",
	} {
		expect(t, ollamaImageOf(file) == "", "%s: %q", name, ollamaImageOf(file))
	}
}

// A registry-qualified image matches its downloads entry by repository.
func TestRegistryQualifiedImagesMatchTheirDownloadsEntry(t *testing.T) {
	for _, image := range []string{"docker.io/ollama/ollama:0.40.21@sha256:aa", "harbor.test:8080/proj/ollama/ollama:1", "ollama/ollama:0.40.21"} {
		f := CPUFacts{Image: image, Downloads: []downloadSize{{Image: "ollama/ollama", SizeGB: 3.47}}}
		expect(t, f.imageGB() == 3.47, "%s", image)
	}
	for _, image := range []string{"ollama/ollama-extra:1", "myollama/ollama:1", ""} {
		f := CPUFacts{Image: image, Downloads: []downloadSize{{Image: "ollama/ollama", SizeGB: 3.47}}}
		expect(t, f.imageGB() == 0, "%s must not match", image)
	}
}

// --model is checked against the release's list before anything is probed.
func TestModelFlagIsRefusedBeforeAnyProbe(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	abs := mustAbs(t, "testdata/manifests-granite")
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Model: "qwen3:32b", Yes: true, Manifests: abs, DryRun: true})
	expect(t, err != nil && strings.Contains(err.Error(), "--model qwen3:32b is not a model the small model server"), "err = %v", err)
	expect(t, len(rig.runner.ran()) == 0, "nothing probed: %v", rig.runner.ran())
}

// A release whose CPU model has no models.yaml entry takes its size from the downloads list and sends no empty entry.
func TestCPUModelWithoutAListEntryUsesTheDownloadsSize(t *testing.T) {
	in := granitePlan(t)
	in.cpu.Model = "newmodel:7b"
	in.cpu.Downloads = append(in.cpu.Downloads, downloadSize{Model: "newmodel:7b", SizeGB: 4.4})
	pick, err := in.cpuPick()
	expect(t, err == nil && pick.Known == nil && pick.Primary() == "newmodel:7b", "pick %+v %v", pick, err)
	expectContains(t, in.downloadsRow(ModelChoice{Pick: pick}), "the model 4.4 GB")
}

// An old layout (modelServers present, no downloads, an image with no digest) falls back and says what it does not know.
func TestOldLayoutManifestsDryRun(t *testing.T) {
	dir := t.TempDir()
	for name, text := range testFiles(t, "testdata/manifests") {
		if name == modelsFile {
			text = strings.Split(text, "# downloads:")[0]
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, Manifests: dir, DryRun: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "qwen2.5:1.5b", "size not known")
	expectAbsent(t, out, "0 MB", "granite")
}

// A field a release adds to models.yaml, at the top or in an entry, never breaks this kmctl; the fields it knows are
// still checked entry by entry.
func TestUnknownModelsYamlFieldsAreIgnored(t *testing.T) {
	files := testFiles(t, "testdata/manifests-granite")
	files[modelsFile] = "futureTopLevel: {a: 1}\n" + strings.Replace(files[modelsFile], "  - ollama: granite4.1:3b\n", "  - ollama: granite4.1:3b\n    futureField: yes\n", 1) +
		"  - image: extra/image\n    sizeGB: 1\n    futureDownloadField: 2\n"
	var said []string
	models, downloads, err := loadKnownList(files, func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
	expect(t, err == nil && len(models) > 0 && len(downloads) == 3, "models %d downloads %d err %v", len(models), len(downloads), err)
	expect(t, len(said) == 1 && strings.Contains(said[0], "unknown field"), "named at debug level: %v", said)
	// a known field that is wrong is still refused
	files[modelsFile] = strings.Replace(files[modelsFile], "sizeGB: 2.1", "sizeGB: heavy", 1)
	_, _, err = loadKnownList(files, nil)
	expect(t, err != nil, "a wrong known field is refused")
	// and an install reads such a file
	dir := t.TempDir()
	for name, text := range testFiles(t, "testdata/manifests-granite") {
		if name == modelsFile {
			text = "futureTopLevel: 1\n" + strings.Replace(text, "  - ollama: granite4.1:3b\n", "  - ollama: granite4.1:3b\n    futureField: 1\n", 1)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rig := newRig(t, "ollama-local", depsOpts{})
	err = rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, Manifests: dir, DryRun: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "granite4.1:3b")
}

// The memory the CPU path needs is the base and what the release declares for its server.
func TestCPUMemoryNeedFollowsTheRelease(t *testing.T) {
	rel := &Installer{cpu: testCPUFacts(t, "testdata/manifests-granite")}
	expect(t, rel.memoryNeedMiB(true) == 3072+7168 && rel.memoryNeedMiB(false) == BaseMemoryMiB, "release: %d", rel.memoryNeedMiB(true))
	old := &Installer{cpu: loadCPUFacts(map[string]string{}, nil)}
	expect(t, old.memoryNeedMiB(true) == MemoryNeedMiB(true), "older files fall back: %d", old.memoryNeedMiB(true))
	expectContains(t, memoryLine(ModelChoice{}, MemoryReading{FreeMiB: 8 * 1024, Source: "linux", HostMiB: 12 * 1024, DockerMiB: 8 * 1024}, rel.cpu.MemoryMiB), "needs 10.0 GiB")
}
