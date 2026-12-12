package install

import (
	"slices"
	"strings"
	"testing"
)

const (
	testModelKind  = "Model"
	testDisabledOn = "disabled"
	qwen8b         = "qwen3:8b"
	localOllama    = "http://localhost:11434"
)

func ollamaChoice(pick ModelPick) ModelChoice {
	return ModelChoice{Host: &HostServer{Engine: EngineOllama, URL: localOllama}, Pick: pick}
}

// modelsByName indexes the Model objects of a choice by spec.model.
func modelsByName(t *testing.T, m ModelChoice) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, o := range modelObjects(m) {
		expect(t, o[fieldKind] == testModelKind, "kind %v", o[fieldKind])
		spec := o["spec"].(map[string]any)
		out[spec[fieldModel].(string)] = o
	}
	return out
}

func TestContextCopyAddsADisabledBaseModel(t *testing.T) {
	cases := map[string]string{qwen8b: qwen8b, "qwen3": "qwen3:latest", "host:5000/lib/m": "host:5000/lib/m:latest"}
	for base, reported := range cases {
		m := ollamaChoice(ModelPick{Names: []string{base + copySuffix}, Base: base, Context: 8192})
		objs := modelsByName(t, m)
		expect(t, len(objs) == 2, "want the copy and the base, got %d", len(objs))
		copySpec := objs[base+copySuffix]["spec"].(map[string]any)
		expect(t, copySpec[testDisabledOn] == nil && copySpec["contextLength"] == 8192, "copy spec %v", copySpec)
		baseObj := objs[reported]
		expect(t, baseObj != nil, "no Model for the base %s", reported)
		spec := baseObj["spec"].(map[string]any)
		expect(t, spec[testDisabledOn] == true && spec["serverRef"] == serverOllamaHost, "base spec %v", spec)
		names := modelObjectNames(m)
		expect(t, slices.Contains(names, modelObjectName(serverOllamaHost, reported)), "uninstall must delete the base Model: %v", names)
	}
}

func TestNoCopyMeansNoBaseModel(t *testing.T) {
	m := ollamaChoice(ModelPick{Names: []string{qwen8b}})
	objs := modelsByName(t, m)
	expect(t, len(objs) == 1, "got %d Models", len(objs))
	spec := objs[qwen8b]["spec"].(map[string]any)
	expect(t, spec[testDisabledOn] == nil, "the chosen model is not disabled")
	expect(t, len(modelObjectNames(m)) == 1, "names %v", modelObjectNames(m))
}

func TestModelFileHoldsTheDisabledBase(t *testing.T) {
	m := ollamaChoice(ModelPick{Names: []string{qwen8b + copySuffix}, Base: qwen8b, Context: 8192})
	text, err := modelFileText(m, "ctx", "/tmp/model.yaml", "http://host:11434", "linux", 0, CPUFacts{})
	expect(t, err == nil, "%v", err)
	expectContains(t, text, "disabled: true", "is disabled on purpose")
}

func TestWithTagKeepsARegistryPortOutOfTheTag(t *testing.T) {
	cases := map[string]string{
		"m": "m:latest", "m:1": "m:1", "lib/m": "lib/m:latest", "lib/m:2": "lib/m:2",
		"host:5000/lib/m": "host:5000/lib/m:latest", "host:5000/lib/m:3": "host:5000/lib/m:3",
	}
	for in, want := range cases {
		expect(t, withTag(in) == want, "withTag(%q) = %q, want %q", in, withTag(in), want)
	}
}

// A base whose name is as long as the copy's must not get the copy's object name: the disabled base would disable
// the crew's own model.
func TestLongBaseAndCopyGetDistinctObjectNames(t *testing.T) {
	for _, n := range []int{40, 50, 54, 55, 60, 80} {
		base := "registry.example.org/team/" + strings.Repeat("m", n)
		a, b := modelObjectName(serverOllamaHost, withTag(base)), modelObjectName(serverOllamaHost, base+copySuffix)
		expect(t, a != b, "base and copy share the name %q (n=%d)", a, n)
		expect(t, len(a) <= maxObjectName && len(b) <= maxObjectName, "too long: %q %q", a, b)
		expect(t, a == modelObjectName(serverOllamaHost, withTag(base)), "the name is not stable")
		expect(t, !strings.HasSuffix(a, "-") && !strings.HasSuffix(b, "-"), "ends in a dash: %q %q", a, b)
	}
	m := ollamaChoice(ModelPick{Names: []string{strings.Repeat("m", 70) + copySuffix}, Base: strings.Repeat("m", 70), Context: 8192})
	names := modelObjectNames(m)
	expect(t, len(names) == 2 && names[0] != names[1], "names %v", names)
}
