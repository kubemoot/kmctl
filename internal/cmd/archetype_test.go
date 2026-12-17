package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

const testOperatorNS = "kubemoot"

func archetypeObj(kind, name, ns string, spec map[string]any) *unstructured.Unstructured {
	meta := map[string]any{"name": name}
	if ns != "" {
		meta["namespace"] = ns
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiGroup + "/" + apiVersion, "kind": kind, "metadata": meta, "spec": spec,
	}}
}

func fileObj(name, layer, archetype, role, file string) *unstructured.Unstructured {
	labels := map[string]any{labelLayer: layer, labelArchetype: archetype}
	if role != "" {
		labels[labelRole] = role
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiGroup + "/" + apiVersion, "kind": "PromptModule",
		"metadata": map[string]any{"name": name, "namespace": testOperatorNS, "labels": labels},
		"spec":     map[string]any{"file": file},
	}}
}

func archetypeClient(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	kinds := map[schema.GroupVersionResource]string{}
	for _, k := range archetypeKinds {
		kinds[schema.GroupVersionResource{Group: apiGroup, Version: apiVersion, Resource: k.resource}] = k.kind + "List"
	}
	kinds[schema.GroupVersionResource{Group: apiGroup, Version: apiVersion, Resource: resourcePromptModules}] = "PromptModuleList"
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), kinds, objs...)
}

func seededArchetypes() *dynamicfake.FakeDynamicClient {
	return archetypeClient(
		archetypeObj(kindMootArchetype, "commons", "", map[string]any{"description": "crews ask each other"}),
		archetypeObj(kindCrewArchetype, "panel", "", map[string]any{
			"description": "a panel decides",
			"roles":       []any{map[string]any{"name": "coordinator"}, map[string]any{"name": "analyst"}},
			"signals":     []any{map[string]any{"name": "CONSENT"}},
		}),
		fileObj("m1", layerMootArchetype, "commons", "", "asking-a-crew.md"),
		fileObj("c1", layerCrewArchetype, "panel", "", "participation.md"),
		fileObj("c2", layerCrewArchetype, "panel", "coordinator", "decision.md"),
		fileObj("x1", layerCrewArchetype, "other", "", "ignored.md"),
	)
}

func TestListArchetypes_BothKindsWithFilesPerArchetype(t *testing.T) {
	rows, err := listArchetypes(context.Background(), seededArchetypes(), testOperatorNS)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	crew, moot := rows[0], rows[1]
	if crew.Kind != kindCrewArchetype || crew.Name != "panel" || moot.Kind != kindMootArchetype || moot.Name != "commons" {
		t.Fatalf("unexpected rows or order: %+v", rows)
	}
	for name, c := range map[string][2]string{
		"crew files": {strings.Join(crew.Files, ","), "coordinator/decision.md,participation.md"},
		"roles":      {strings.Join(crew.Roles, ","), "coordinator,analyst"},
		"signals":    {strings.Join(crew.Signals, ","), "CONSENT"},
		"moot files": {strings.Join(moot.Files, ","), "asking-a-crew.md"},
	} {
		if c[0] != c[1] {
			t.Errorf("%s = %q, want %q", name, c[0], c[1])
		}
	}
}

func TestListArchetypes_NoneInstalled(t *testing.T) {
	rows, err := listArchetypes(context.Background(), archetypeClient(), testOperatorNS)
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows = %v, err = %v; want none", rows, err)
	}
}

func TestListArchetypes_FilesOfAnotherNamespaceAreNotCounted(t *testing.T) {
	rows, err := listArchetypes(context.Background(), seededArchetypes(), "elsewhere")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if len(r.Files) != 0 {
			t.Errorf("%s lists files from another namespace: %v", r.Name, r.Files)
		}
	}
}

func TestWriteArchetypes_TableAndDashes(t *testing.T) {
	rows, _ := listArchetypes(context.Background(), seededArchetypes(), testOperatorNS)
	rows = append(rows, archetypeRow{Name: "bare", Kind: kindCrewArchetype})
	var buf bytes.Buffer
	if err := writeArchetypes(&buf, rows); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"NAME", "KIND", "ROLES", "SIGNALS", "FILES", "DESCRIPTION", "panel", "coordinator,analyst", "coordinator/decision.md,participation.md", "commons"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "bare") || !strings.Contains(out, archetypeCellNone) {
		t.Errorf("an archetype with nothing declared reads %q:\n%s", archetypeCellNone, out)
	}
}

func TestNamesOf_AcceptsObjectsAndStrings(t *testing.T) {
	obj := archetypeObj(kindCrewArchetype, "x", "", map[string]any{
		"roles": []any{map[string]any{"name": "a"}, "b", map[string]any{"name": ""}},
	})
	if got := strings.Join(namesOf(obj, "roles"), ","); got != "a,b" {
		t.Errorf("names = %q", got)
	}
	if got := namesOf(obj, "signals"); len(got) != 0 {
		t.Errorf("a missing field gives no names: %v", got)
	}
}

func TestArchetypeCommand_IsWired(t *testing.T) {
	root := NewRootCommand()
	cmd, _, err := root.Find([]string{cmdArchetype, cmdList})
	if err != nil || cmd.Name() != cmdList {
		t.Fatalf("archetype list not found: %v", err)
	}
}

func TestPromptShowHelpNamesTheArchetypeLayers(t *testing.T) {
	cmd := newPromptShowCommand(nil)
	for _, layer := range []string{layerMootArchetype, layerCrewArchetype} {
		if !strings.Contains(cmd.Long, layer) {
			t.Errorf("prompt show help does not name layer %q", layer)
		}
	}
}

func TestPromptShowLayers_PrintsTheArchetypeLayers(t *testing.T) {
	data := map[string]string{
		"system.txt":       "words",
		"participation.md": "p",
		"asking-a-crew.md": "a",
		"decision.md":      "d",
		"layers.json": `{"participation.md":{"layer":"crew-archetype","module":"panel-participation","use":"turn"},` +
			`"decision.md":{"layer":"crew-archetype","module":"panel-decision","use":"turn","role":"coordinator"},` +
			`"asking-a-crew.md":{"layer":"moot-archetype","module":"commons-asking-a-crew","use":"turn"}}`,
	}
	var buf bytes.Buffer
	if err := renderPrompt(data, promptShowOptions{layers: true}, &buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"crew-archetype", "moot-archetype", "panel-participation", "ROLE"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("--layers lacks %q:\n%s", want, buf.String())
		}
	}
	assertLayerRole(t, buf.String(), "decision.md", "coordinator")
	assertLayerRole(t, buf.String(), "participation.md", "-")
	var marked bytes.Buffer
	if err := renderPrompt(data, promptShowOptions{}, &marked); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(marked.String(), "[crew-archetype (coordinator): panel-decision]") {
		t.Errorf("the marker of a role file names its role:\n%s", marked.String())
	}
}

// assertLayerRole checks the ROLE cell of a file's row in the --layers table.
func assertLayerRole(t *testing.T, table, file, want string) {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		if f := strings.Fields(line); len(f) >= 5 && f[0] == file {
			if f[3] != want {
				t.Errorf("%s row = %v, want the role %q", file, f, want)
			}
			return
		}
	}
	t.Errorf("no row for %s in:\n%s", file, table)
}
