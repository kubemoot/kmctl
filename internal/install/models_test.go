package install

import (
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
	return models
}

func TestKnownModelsAreTheAgreedList(t *testing.T) {
	models := KnownModels()
	if len(models) != 4 {
		t.Fatalf("the list holds %d entries, want exactly the 4 agreed: %+v", len(models), models)
	}
	want := []struct {
		min     int
		tag, hf string
		tested  bool
	}{
		{24, "qwen3:32b", "Qwen/Qwen3-32B-AWQ", true},
		{12, "qwen3:14b", "Qwen/Qwen3-14B-AWQ", true},
		{6, "qwen3:8b", "Qwen/Qwen3-8B-AWQ", false},
		{0, CPUModel, "", false},
	}
	for i, w := range want {
		m := models[i]
		expect(t, m.MinGiB == w.min && m.Ollama == w.tag && m.HuggingFace == w.hf && m.Tested == w.tested, "entry %d: %+v, want %+v", i, m, w)
		expect(t, m.ContextLength > 0 && m.SizeGB > 0, "entry %d lacks a context length or a size: %+v", i, m)
	}
}

func TestParseKnownModelsRefusesBadLists(t *testing.T) {
	for name, text := range map[string]string{
		"no tag":        "models:\n  - minGiB: 6\n    contextLength: 8\n    sizeGB: 1\n",
		"negative min":  "models:\n  - minGiB: -1\n    ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n",
		"no context":    "models:\n  - minGiB: 6\n    ollama: a:1\n    sizeGB: 1\n",
		"unknown field": "models:\n  - minGiB: 6\n    ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    bogus: 1\n",
		"not yaml":      "models: [",
		"bad value":     "models:\n  - minGiB: lots\n    ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n",
		"old key":       "models:\n  - minGiB: 6\n    ollama: a:1\n    contextLength: 8\n    sizeGB: 1\n    measured: true\n",
		"empty":         "models: []\n",
	} {
		if _, err := parseKnownModels([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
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
		{0, CPUModel, 1}, {4, CPUModel, 1}, {5, CPUModel, 1},
		{6, "qwen3:8b", 2}, {11, "qwen3:8b", 2}, {12, "qwen3:14b", 3},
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
	entries := Menu(KnownModels(), 12, []string{"qwen3:8b"})
	var labels []string
	for _, e := range entries {
		labels = append(labels, e.Label(e.Recommended))
	}
	text := strings.Join(labels, "\n")
	expectContains(t, text,
		"qwen3:14b  recommended, about 9.3 GB download, tested with Kubemoot",
		"qwen3:8b  already on your server, not yet tested with Kubemoot",
		"qwen3:32b  needs 24 GB, your accelerator has 12 GB",
		"qwen2.5:1.5b  small, about 1 GB download, not yet tested with Kubemoot")
	expectAbsent(t, text, "runs on the CPU", "(")
	expect(t, strings.Index(text, "qwen3:32b") > strings.Index(text, "qwen2.5:1.5b"), "too-large entries come last:\n%s", text)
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
