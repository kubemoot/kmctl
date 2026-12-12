package install

import (
	"slices"
	"testing"
)

const (
	testModelKind  = "Model"
	testDisabledOn = "disabled"
)

func ollamaChoice(pick ModelPick) ModelChoice {
	return ModelChoice{Host: &HostServer{Engine: EngineOllama, URL: "http://localhost:11434"}, Pick: pick}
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
	cases := map[string]string{"qwen3:8b": "qwen3:8b", "qwen3": "qwen3:latest"}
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
	m := ollamaChoice(ModelPick{Names: []string{"qwen3:8b"}})
	objs := modelsByName(t, m)
	expect(t, len(objs) == 1, "got %d Models", len(objs))
	spec := objs["qwen3:8b"]["spec"].(map[string]any)
	expect(t, spec[testDisabledOn] == nil, "the chosen model is not disabled")
	expect(t, len(modelObjectNames(m)) == 1, "names %v", modelObjectNames(m))
}

func TestModelFileHoldsTheDisabledBase(t *testing.T) {
	m := ollamaChoice(ModelPick{Names: []string{"qwen3:8b" + copySuffix}, Base: "qwen3:8b", Context: 8192})
	text, err := modelFileText(m, "ctx", "/tmp/model.yaml", "http://host:11434", "linux", 0, CPUFacts{})
	expect(t, err == nil, "%v", err)
	expectContains(t, text, "disabled: true", "is disabled on purpose")
}
