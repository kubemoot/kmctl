package resource

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestKind_GVR(t *testing.T) {
	gvr := Crew.GVR()
	if gvr.Group != "kubemoot.ai" || gvr.Version != "v1alpha1" || gvr.Resource != "crews" {
		t.Errorf("Crew GVR = %v, want kubemoot.ai/v1alpha1/crews", gvr)
	}
	if Agent.GVR().Resource != "agents" {
		t.Errorf("Agent GVR resource = %q, want agents", Agent.GVR().Resource)
	}
	wantResource := map[*Kind]string{
		&PromptModule:     "promptmodules",
		&ModelServer:      "modelservers",
		&Model:            "models",
		&CrewFitnessSuite: "crewfitnesssuites",
		&CrewFitness:      "crewfitnesses",
	}
	for k, want := range wantResource {
		if got := k.GVR().Resource; got != want {
			t.Errorf("%s GVR resource = %q, want %q", k.Singular, got, want)
		}
	}
}

func TestCell(t *testing.T) {
	obj := map[string]any{
		"metadata": map[string]any{"name": "homelab"},
		"spec":     map[string]any{"type": "specialist"},
		"status": map[string]any{
			"ready":      true,
			"agentCount": int64(3),
		},
	}
	cases := []struct {
		col  Column
		want string
	}{
		{Column{"NAME", "metadata.name"}, "homelab"},
		{Column{"TYPE", "spec.type"}, "specialist"},
		{Column{"READY", "status.ready"}, "true"},
		{Column{"AGENTS", "status.agentCount"}, "3"},
		{Column{"PHASE", "status.phase"}, none},
		{Column{"MISSING", "status.deep.missing"}, none},
	}
	for _, tc := range cases {
		if got := Cell(obj, tc.col); got != tc.want {
			t.Errorf("Cell(%s) = %q, want %q", tc.col.Path, got, tc.want)
		}
	}
}

// The AGE column shows how long ago a timestamp was; a value that is not an
// RFC 3339 timestamp shows as <none>, and a non-string value as itself.
func TestCell_Age(t *testing.T) {
	age := Column{"AGE", "metadata.creationTimestamp"}
	cases := map[string]struct {
		ts   any
		want string
	}{
		"two hours ago":   {time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339), "120m"},
		"three days ago":  {time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339), "3d"},
		"not a timestamp": {"yesterday", none},
		"not a string":    {int64(5), "5"},
	}
	for name, c := range cases {
		obj := map[string]any{"metadata": map[string]any{"creationTimestamp": c.ts}}
		if got := Cell(obj, age); got != c.want {
			t.Errorf("%s: Cell(AGE) = %q, want %q", name, got, c.want)
		}
	}
}

func TestRenderTable(t *testing.T) {
	items := []unstructured.Unstructured{
		{Object: map[string]any{
			"metadata": map[string]any{"name": "homelab"},
			"status":   map[string]any{"ready": true, "phase": "Running", "agentCount": int64(2)},
		}},
	}
	buf := new(bytes.Buffer)
	if err := RenderTable(buf, Crew, items, false); err != nil {
		t.Fatalf("RenderTable: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"NAME", "READY", "PHASE", "AGENTS", "homelab", "Running", "true"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q\n%s", want, out)
		}
	}
}

func TestRenderTable_AllNamespaces(t *testing.T) {
	items := []unstructured.Unstructured{
		{Object: map[string]any{
			"metadata": map[string]any{"name": "a", "namespace": "team-x"},
		}},
	}
	buf := new(bytes.Buffer)
	if err := RenderTable(buf, Agent, items, true); err != nil {
		t.Fatalf("RenderTable: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "NAMESPACE") || !strings.Contains(out, "team-x") {
		t.Errorf("expected NAMESPACE column with value, got:\n%s", out)
	}
}

func mootWith(name, namespace string) unstructured.Unstructured {
	status := map[string]any{}
	if namespace != "" {
		status["namespace"] = namespace
	}
	return unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": name}, "status": status}}
}

// A crew's Moot is the Moot whose status.namespace is the crew's namespace, shown by the Moot's own
// name; a namespace no Moot owns, and a Moot with no namespace yet, are <none>.
func TestMootsByNamespaceAndTheMootCell(t *testing.T) {
	mootOf := MootsByNamespace([]unstructured.Unstructured{mootWith("pilot", "moot-pilot"), mootWith("fresh", ""), mootWith("crew-demo", "crew-demo")})
	if len(mootOf) != 2 || mootOf["moot-pilot"] != "pilot" || mootOf["crew-demo"] != "crew-demo" {
		t.Fatalf("by namespace: %v", mootOf)
	}
	col := Column{headerMoot, fieldStatusConditions}
	crew := func(ns string) map[string]any {
		return map[string]any{"metadata": map[string]any{"name": "guide", "namespace": ns}}
	}
	for ns, want := range map[string]string{"moot-pilot": "pilot", "other": "<none>", "": "<none>"} {
		if got := cellIn(crew(ns), col, mootOf); got != want {
			t.Errorf("namespace %q: MOOT = %q, want %q", ns, got, want)
		}
	}
	if got := cellIn(crew("moot-pilot"), col, nil); got != "<none>" {
		t.Errorf("Moots unknown: MOOT = %q, want <none>", got)
	}
}

func TestKindShowsMoot(t *testing.T) {
	if !Crew.ShowsMoot() || Agent.ShowsMoot() || Moot.ShowsMoot() {
		t.Error("only the Crew table has a MOOT column")
	}
}

func TestRenderTableWith_FillsTheMootColumn(t *testing.T) {
	crew := unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "guide", "namespace": "moot-pilot"}}}
	buf := new(bytes.Buffer)
	if err := RenderTableWith(buf, Crew, []unstructured.Unstructured{crew}, false, true, map[string]string{"moot-pilot": "pilot"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "pilot") || !strings.Contains(buf.String(), "CAPACITY-REASON") {
		t.Errorf("wide table with the Moot:\n%s", buf)
	}
}

// The Moot table: its own name, the namespace it owns, and whether it is Ready (the Ready condition).
func TestMootTable(t *testing.T) {
	ready := mootWith("pilot", "pilot")
	ready.Object["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "Ready", "status": "True"}}
	buf := new(bytes.Buffer)
	if err := RenderTable(buf, Moot, []unstructured.Unstructured{ready, mootWith("fresh", "")}, false); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"NAMESPACE", "READY", "pilot", "True", "fresh", "<none>"} {
		if !strings.Contains(out, want) {
			t.Errorf("Moot table lacks %q:\n%s", want, out)
		}
	}
}
