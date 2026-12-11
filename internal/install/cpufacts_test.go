package install

import (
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
	f := loadCPUFacts(map[string]string{"operator-values.yaml": "nats:\n  enabled: true\n", "ollama.yaml": "kind: Deployment\n", modelsFile: "overheadGB: 0.5\n"})
	expect(t, f.Model == fallbackCPUModel && f.Image == "" && f.imageGB() == 0 && f.modelGB("x") == 0, "%+v", f)
	garbage := loadCPUFacts(map[string]string{"operator-values.yaml": ":\n- [", modelsFile: "downloads: nope"})
	expect(t, garbage.Model == fallbackCPUModel && len(garbage.Downloads) == 0, "%+v", garbage)
	other := loadCPUFacts(map[string]string{"operator-values.yaml": "modelServers:\n- type: vllm\n  models:\n  - model: x\n"})
	expect(t, other.Model == fallbackCPUModel, "only an Ollama server names the CPU model: %q", other.Model)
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
}

func granitePlan(t *testing.T) *Installer {
	t.Helper()
	files := testFiles(t, "testdata/manifests-granite")
	in := &Installer{embed: "nomic-embed-text", cpu: loadCPUFacts(files)}
	var err error
	if in.models, err = loadKnownModels(files); err != nil {
		t.Fatal(err)
	}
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
	for _, name := range []string{"qwen3:32b", "qwen3:8b", "no-such-model:1b"} {
		in.O.Model = name
		_, err = in.cpuPick()
		expect(t, err != nil && strings.Contains(err.Error(), "--model "+name+" is not a model the small model server") && strings.Contains(err.Error(), "granite4.1:3b, qwen2.5:1.5b"), "%s: %v", name, err)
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
