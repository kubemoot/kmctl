package install

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// KnownModels is the list in the test manifests, the way the install reads it from a release.
func KnownModels() []KnownModel {
	data, err := os.ReadFile("testdata/manifests/models.yaml")
	if err != nil {
		panic(err)
	}
	models, err := parseKnownModels(data)
	if err != nil {
		panic(err)
	}
	markCPU(models, cpuTestModel)
	return models
}

// cpuTestModel is the CPU chat model of the test manifests (operator-values.yaml).
const cpuTestModel = "qwen2.5:1.5b"

func TestKnownModelsAreTheAgreedList(t *testing.T) {
	models := KnownModels()
	if len(models) != 4 {
		t.Fatalf("the list holds %d entries, want exactly the 4 agreed: %+v", len(models), models)
	}
	want := []struct {
		tag, hf string
		tested  bool
	}{
		{"qwen3:32b", "Qwen/Qwen3-32B-AWQ", true},
		{"qwen3:14b", "Qwen/Qwen3-14B-AWQ", true},
		{"qwen3:8b", "Qwen/Qwen3-8B-AWQ", false},
		{cpuTestModel, "", false},
	}
	for i, w := range want {
		m := models[i]
		expect(t, m.Ollama == w.tag && m.HuggingFace == w.hf && m.Tested == w.tested, "entry %d: %+v, want %+v", i, m, w)
		expect(t, m.ContextLength > 0 && m.SizeGB > 0 && m.ContextGBPer16k > 0 && m.OverheadGB == 0.5, "entry %d lacks a context length or a size: %+v", i, m)
	}
}

// entryText is one model entry with the fields the list requires, plus extra lines.
func entryText(extra string) string {
	return "overheadGB: 0.5\nmodels:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: 1\n" + extra
}

func TestParseKnownModelsRefusesBadLists(t *testing.T) {
	for name, text := range map[string]string{
		"no tag":            "overheadGB: 0.5\nmodels:\n  - contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: 1\n",
		"no context":        "overheadGB: 0.5\nmodels:\n  - ollama: a:1\n    sizeGB: 1\n    contextGBPer16k: 1\n",
		"no kv size":        "overheadGB: 0.5\nmodels:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n",
		"zero kv size":      entryText("    contextGBPer16k: 0\n"),
		"no overhead":       "models:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: 1\n",
		"negative overhead": "overheadGB: -1\nmodels:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: 1\n",
		"not yaml":          "models: [",
		"bad value":         entryText("    tested: maybe\n"),
		"bad kv value":      "overheadGB: 0.5\nmodels:\n  - ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    contextGBPer16k: lots\n",
		"empty":             "overheadGB: 0.5\nmodels: []\n",
	} {
		_, err := parseKnownModels([]byte(text))
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "models.yaml") {
			t.Errorf("%s: the error does not name the file: %v", name, err)
		}
	}
	if _, err := parseKnownModels([]byte(entryText("    tested: true\n"))); err != nil {
		t.Errorf("a good list refused: %v", err)
	}
	// a field a release adds, at the top or in an entry, is ignored: installer files gaining fields never break a kmctl
	for name, text := range map[string]string{"unknown field": entryText("    bogus: 1\n"), "unknown top key": "bogus: 1\n" + entryText(""), "old key": entryText("    measured: true\n")} {
		if _, err := parseKnownModels([]byte(text)); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
}

func TestEstimateAddsWeightsContextAndOverhead(t *testing.T) {
	m, _ := findKnown(KnownModels(), "qwen3:8b")
	near := func(got, want float64) bool { return got > want-0.001 && got < want+0.001 }
	expect(t, near(m.Estimate(16384), 8.1), "16k: %v", m.Estimate(16384))
	expect(t, near(m.Estimate(32768), 10.5), "32k: %v", m.Estimate(32768))
	expect(t, near(m.Estimate(8192), 6.9), "8k: %v", m.Estimate(8192))
	expect(t, m.FitNote(7) == "needs about 8.1 GB at a 16k context, your accelerator has 7 GB", "note: %q", m.FitNote(7))
	expect(t, m.FitNote(0) == "needs about 8.1 GB at a 16k context, you have no accelerator", "no accelerator: %q", m.FitNote(0))
	expect(t, !m.Fits(7) && m.Fits(8) && !m.Fits(0), "fits at 7, 8, 0")
	cpu, _ := findKnown(KnownModels(), cpuTestModel)
	expect(t, cpu.CPUOnly() && cpu.Fits(0) && cpu.Fits(80) && !m.CPUOnly(), "the CPU model fits any machine")
}

func recommendedTag(entries []MenuEntry) string {
	for _, e := range entries {
		if e.Recommended {
			return e.Model.Ollama
		}
	}
	return ""
}

func TestMenuOrdersByFitAndRecommendsTheLargest(t *testing.T) {
	cases := []struct {
		gib  int
		rec  string
		fits int
	}{
		{0, cpuTestModel, 1}, {4, cpuTestModel, 1}, {7, cpuTestModel, 1},
		{8, "qwen3:8b", 2}, {11, "qwen3:8b", 2}, {12, "qwen3:14b", 3}, {15, "qwen3:14b", 3},
		{23, "qwen3:14b", 3}, {24, "qwen3:32b", 4}, {80, "qwen3:32b", 4},
	}
	for _, c := range cases {
		entries := Menu(KnownModels(), c.gib, nil)
		if got := recommendedTag(entries); got != c.rec {
			t.Errorf("%d GiB: recommended %q, want %q", c.gib, got, c.rec)
		}
		fit := 0
		for i, e := range entries {
			if e.Fits {
				fit++
				expect(t, i < c.fits, "%d GiB: a model that fits comes after one that does not", c.gib)
			}
		}
		expect(t, fit == c.fits, "%d GiB: %d fit, want %d", c.gib, fit, c.fits)
		expect(t, entries[0].Recommended, "%d GiB: the recommended entry comes first", c.gib)
	}
}

func TestMenuLabels(t *testing.T) {
	entries := Menu(KnownModels(), 16, []string{"qwen3:8b"})
	var labels []string
	for _, e := range entries {
		labels = append(labels, e.Label(e.Recommended))
	}
	text := strings.Join(labels, "\n")
	expectContains(t, text,
		"qwen3:14b  recommended, uses about 15.2 GB with a 32k context, about 9.3 GB download, tested with Kubemoot",
		"qwen3:8b  uses about 10.5 GB with a 32k context, already on your server, not yet tested with Kubemoot",
		"qwen3:32b  needs about 24.8 GB at a 16k context",
		"qwen2.5:1.5b  small, uses about 2.4 GB with a 32k context, about 1 GB download, not yet tested with Kubemoot")
	expectAbsent(t, text, "runs on the CPU", "(")
	expect(t, strings.Index(text, "qwen3:32b") > strings.Index(text, "qwen2.5:1.5b"), "too-large entries come last:\n%s", text)
}

// The sizes are decimal GB and the accelerator's memory is binary, so 8 GiB (8.59 GB) holds 8.1 GB.
// A model whose estimate fits the total but not what is free now says so; one that fits both does not.
func TestMenuNotesMemoryThatIsNotFreeNow(t *testing.T) {
	label := func(b Budget, tag string) string {
		for _, e := range MenuFor(KnownModels(), b, nil) {
			if e.Model.Ollama == tag {
				return e.Label(e.Recommended)
			}
		}
		return ""
	}
	const note = "more than is free now"
	// 12 GiB total, 5.0 free: qwen3:8b uses 10.5 GB at 32k, so it fits the total only
	expectContains(t, label(Budget{TotalGiB: 12, FreeGiB: 5}, "qwen3:8b"), "uses about 10.5 GB with a 32k context", note)
	expectAbsent(t, label(Budget{TotalGiB: 12, FreeGiB: 11.5}, "qwen3:8b"), "more than is free")
	expectAbsent(t, label(Budget{TotalGiB: 12}, "qwen3:8b"), "more than is free")
	// the recommendation follows the total, not what is free
	got := recommendedTag(MenuFor(KnownModels(), Budget{TotalGiB: 16, FreeGiB: 2}, nil))
	expect(t, got == "qwen3:14b", "recommended %q", got)
	// a model too large for the total says needs, never "free"
	expectAbsent(t, label(Budget{TotalGiB: 8, FreeGiB: 5}, "qwen3:14b"), "free now")
	// the CPU model never carries the GPU note
	expectAbsent(t, label(Budget{TotalGiB: 12, FreeGiB: 1}, cpuTestModel), "free now")
	// with no accelerator only the CPU model fits, at an 8k context
	expectContains(t, label(Budget{}, cpuTestModel), "uses about 1.7 GB with a 8k context")
	expectContains(t, label(Budget{}, "qwen3:8b"), "needs about 8.1 GB at a 16k context")
}

func TestOllamaTagsCompareLikeOllama(t *testing.T) {
	expect(t, hasTag([]string{"qwen3:8b", "llama3"}, "qwen3:8b"), "exact tag")
	expect(t, hasTag([]string{"llama3:latest"}, "llama3"), "a bare name is :latest")
	expect(t, hasTag([]string{"llama3"}, "llama3:latest"), ":latest is a bare name")
	expect(t, !hasTag([]string{"qwen3:14b"}, "qwen3:8b"), "another tag")
	expect(t, !hasTag(nil, "qwen3:8b"), "no tags")
}

func TestFindKnownByTagOrRepository(t *testing.T) {
	m, ok := findKnown(KnownModels(), "Qwen/Qwen3-14B-AWQ")
	expect(t, ok && m.Ollama == "qwen3:14b", "by repository: %+v", m)
	_, ok = findKnown(KnownModels(), "qwen3:99b")
	expect(t, !ok, "an unknown name")
	_, ok = findKnown(KnownModels(), "")
	expect(t, !ok, "an empty name must not match the CPU entry's empty repository")
}

func TestModelObjectNamesFollowTheChart(t *testing.T) {
	expect(t, modelObjectName("ollama-host", "qwen3:14b") == "ollama-host-qwen3-14b", "%s", modelObjectName("ollama-host", "qwen3:14b"))
	expect(t, modelObjectName("vllm-host", "Qwen/Qwen2.5-7B-Instruct") == "vllm-host-qwen-qwen2-5-7b-instruct", "%s", modelObjectName("vllm-host", "Qwen/Qwen2.5-7B-Instruct"))
	long := modelObjectName("ollama-host", strings.Repeat("a", 100))
	expect(t, len(long) <= 63 && objectRe.MatchString(long), "long name %q", long)
	expect(t, objectRe.MatchString(modelObjectName("vllm-host", "x/-")), "a trailing dash is trimmed: %q", modelObjectName("vllm-host", "x/-"))
}

// The context is chosen per model: 32k when its estimate fits, else 16k, else it does not fit; 8k with no accelerator.
func TestContextIsChosenPerModel(t *testing.T) {
	for _, c := range []struct {
		gib     int
		rec     string
		context int
	}{
		{8, "qwen3:8b", 16384}, {12, "qwen3:14b", 16384}, {16, "qwen3:14b", 32768},
		{24, "qwen3:32b", 16384}, {32, "qwen3:32b", 32768},
	} {
		entries := Menu(KnownModels(), c.gib, nil)
		expect(t, recommendedTag(entries) == c.rec, "%d GiB: recommended %q, want %s", c.gib, recommendedTag(entries), c.rec)
		e := entries[0]
		expect(t, e.Model.ContextFor(c.gib) == c.context, "%d GiB: %s at %d, want %d", c.gib, e.Model.Ollama, e.Model.ContextFor(c.gib), c.context)
		expectContains(t, e.Label(true), fmt.Sprintf("with a %dk context", c.context/1024))
	}
	for gib, want := range map[int]int{0: 8192, 1: 8192, 4: 32768, 80: 32768} {
		cpu, _ := findKnown(KnownModels(), cpuTestModel)
		expect(t, cpu.ContextFor(gib) == want, "CPU model at %d GiB: %d, want %d", gib, cpu.ContextFor(gib), want)
	}
	big, _ := findKnown(KnownModels(), "qwen3:32b")
	expect(t, big.ContextFor(0) == 0 && big.ContextFor(8) == 0 && big.ContextFor(23) == 0 && big.ContextFor(24) == 16384, "32b contexts")
	e := Menu(KnownModels(), 12, nil)[0]
	expectContains(t, e.Label(true), "qwen3:14b  recommended, uses about 12.5 GB with a 16k context")
}

// A model never gets a window above its own contextLength, and a typed name and a listed one share the rule.
func TestContextIsCappedAtTheModelsContextLength(t *testing.T) {
	m := KnownModel{Ollama: "small:1b", SizeGB: 1, ContextGBPer16k: 0.1, OverheadGB: 0.5, ContextLength: 16384}
	expect(t, m.ContextFor(32) == 16384, "a 16k model on 32 GiB: %d", m.ContextFor(32))
	m.ContextLength = 8192
	expect(t, m.ContextFor(32) == 8192 && m.capWindow(contextHalf) == 8192, "an 8k model: %d", m.ContextFor(32))
	m.ContextLength = 32768
	expect(t, m.ContextFor(32) == 32768 && m.ContextFor(0) == 0, "a 32k model: %d", m.ContextFor(32))
	cpu := KnownModel{Ollama: cpuTestModel, CPU: true, SizeGB: 1, ContextGBPer16k: 0.5, OverheadGB: 0.5, ContextLength: 4096}
	expect(t, cpu.ContextFor(0) == 4096, "the CPU model with no accelerator is capped too: %d", cpu.ContextFor(0))
	// the typed-name tier and the listed rule go through one helper and the same constants
	for gib, want := range map[int]int{0: contextNoAccelerator, 1: contextHalf, 11: contextHalf, 12: contextFull, 80: contextFull} {
		expect(t, contextForMemory(gib) == want, "typed name at %d GiB: %d, want %d", gib, contextForMemory(gib), want)
	}
	big := KnownModel{Ollama: "x:1b", SizeGB: 5, ContextGBPer16k: 2, OverheadGB: 0, ContextLength: 65536}
	expect(t, big.ContextFor(9) == contextFull && big.ContextFor(7) == contextHalf && big.ContextFor(5) == 0, "listed windows: %d %d %d", big.ContextFor(9), big.ContextFor(7), big.ContextFor(5))
}
