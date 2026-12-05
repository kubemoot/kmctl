package output

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

func TestPrint_JSON(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatJSON, map[string]string{"a": "b"}); err != nil {
		t.Fatalf("Print json: %v", err)
	}
	if !strings.Contains(buf.String(), "\"a\": \"b\"") {
		t.Errorf("json output missing key: %s", buf.String())
	}
}

func TestPrint_YAML(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatYAML, map[string]string{"a": "b"}); err != nil {
		t.Fatalf("Print yaml: %v", err)
	}
	if !strings.Contains(buf.String(), "a: b") {
		t.Errorf("yaml output missing key: %s", buf.String())
	}
}

// sampleObject is a Kubernetes object as kmctl prints it: nested maps, a list,
// a number, a boolean, and strings a YAML parser could misread unquoted.
func sampleObject() map[string]any {
	return map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1",
		"kind":       "Crew",
		"metadata":   map[string]any{"name": "demo", "labels": map[string]any{"kubemoot.ai/crew": "demo"}},
		"spec": map[string]any{
			"description": "A read-only guide\nto its namespace.",
			"enabled":     true,
			"replicas":    int64(2),
			"answer":      "no",
			"version":     "1.10",
			"channels":    []any{"kubernetes", "general"},
		},
	}
}

func TestPrint_KYAML(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatKYAML, sampleObject()); err != nil {
		t.Fatalf("Print kyaml: %v", err)
	}
	got := buf.String()
	if !strings.HasPrefix(got, "---\n") || !strings.HasSuffix(got, "\n") {
		t.Errorf("kyaml opens with the --- header and ends with a newline:\n%s", got)
	}
	for _, want := range []string{`kind: "Crew"`, `answer: "no"`, `version: "1.10"`, "replicas: 2", "enabled: true", `kubemoot.ai/crew: "demo"`} {
		if !strings.Contains(got, want) {
			t.Errorf("kyaml lacks %s:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "{") || !strings.Contains(got, "[") {
		t.Errorf("kyaml writes maps in {} and lists in []:\n%s", got)
	}
}

// KYAML is YAML: the output reads back as the object it was printed from.
func TestPrint_KYAMLReadsBackAsYAML(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatKYAML, sampleObject()); err != nil {
		t.Fatalf("Print kyaml: %v", err)
	}
	got := buf.String()
	var back map[string]any
	if err := yaml.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("kyaml output is not valid YAML: %v\n%s", err, got)
	}
	want := map[string]any{}
	if err := yaml.Unmarshal([]byte(mustYAML(t, sampleObject())), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, want) {
		t.Errorf("kyaml read back as YAML = %v, want %v", back, want)
	}
}

func TestPrint_KYAMLNil(t *testing.T) {
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatKYAML, nil); err != nil {
		t.Fatalf("Print kyaml nil: %v", err)
	}
	if got := buf.String(); got != "---\nnull\n" {
		t.Errorf("kyaml of nil = %q, want a null document", got)
	}
}

// A value JSON cannot encode (a channel) is an error in every format, and nothing
// is written.
func TestPrint_Unmarshalable(t *testing.T) {
	for _, f := range Formats {
		buf := new(bytes.Buffer)
		if err := Print(buf, f, map[string]any{"c": make(chan int)}); err == nil {
			t.Errorf("%s: expected an error for a value JSON cannot encode", f)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: a failed encode writes nothing, got %q", f, buf.String())
		}
	}
}

func mustYAML(t *testing.T, v any) string {
	t.Helper()
	b, err := yaml.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPrint_Unsupported(t *testing.T) {
	buf := new(bytes.Buffer)
	err := Print(buf, Format("xml"), nil)
	if err == nil {
		t.Fatal("expected error for unsupported format, got nil")
	}
	for _, f := range []string{`"xml"`, `"yaml"`, `"json"`, `"kyaml"`} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("error %q must name %s", err, f)
		}
	}
	if buf.Len() != 0 {
		t.Errorf("an unsupported format writes nothing, got %q", buf.String())
	}
}

func TestFormatHelp(t *testing.T) {
	cases := map[string]string{
		"table": "Output format: yaml, json, kyaml, or name (default: table)",
		"":      "Output format: yaml, json, kyaml, or name",
	}
	for fallback, want := range cases {
		if got := FormatHelp(fallback); got != want {
			t.Errorf("FormatHelp(%q) = %q, want %q", fallback, got, want)
		}
	}
}

func TestPrinters_CoverEveryFormat(t *testing.T) {
	if len(printers) != len(Formats) {
		t.Fatalf("%d printers for %d formats", len(printers), len(Formats))
	}
	for _, f := range Formats {
		if printers[f] == nil {
			t.Errorf("format %q has no printer", f)
		}
	}
}

func TestWriter_CapturesFirstError(t *testing.T) {
	// A failing writer makes the first Printf set err; later calls are no-ops.
	fw := failWriter{}
	w := NewWriter(fw)
	w.Printf("one")
	w.Printf("two")
	if w.Err() == nil {
		t.Fatal("expected Writer to capture the write error")
	}
}

func TestWriter_OK(t *testing.T) {
	buf := new(bytes.Buffer)
	w := NewWriter(buf)
	w.Printf("hello %s\n", "world")
	if w.Err() != nil {
		t.Fatalf("unexpected error: %v", w.Err())
	}
	if buf.String() != "hello world\n" {
		t.Errorf("got %q", buf.String())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errBoom }

var errBoom = &boomError{}

type boomError struct{}

func (*boomError) Error() string { return "boom" }

func TestValidate(t *testing.T) {
	for _, f := range Formats {
		if err := Validate(f); err != nil {
			t.Errorf("%s is supported, got %v", f, err)
		}
	}
	for _, f := range []Format{"", "table", "YAML"} {
		err := Validate(f)
		want := `unsupported output format "` + string(f) + `" (want one of "yaml", "json", "kyaml", "name")`
		if err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %s", f, err, want)
		}
	}
}

func crewWithManagedFields() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": "Crew",
		"metadata": map[string]any{"name": "demo", "managedFields": []any{map[string]any{"manager": "kmctl"}}},
	}}
}

func TestPrint_StripsManagedFieldsButNotTheCallersObject(t *testing.T) {
	obj := crewWithManagedFields()
	list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*crewWithManagedFields()}}
	for name, v := range map[string]any{"object": obj, "list": list, "slice": list.Items} {
		for _, f := range []Format{FormatYAML, FormatJSON, FormatKYAML} {
			buf := new(bytes.Buffer)
			if err := Print(buf, f, v); err != nil {
				t.Fatalf("%s %s: %v", name, f, err)
			}
			if strings.Contains(buf.String(), "managedFields") || strings.Contains(buf.String(), "manager") {
				t.Errorf("%s %s keeps managedFields:\n%s", name, f, buf)
			}
			if !strings.Contains(buf.String(), "demo") {
				t.Errorf("%s %s lost the object:\n%s", name, f, buf)
			}
		}
	}
	if _, found, _ := unstructured.NestedSlice(obj.Object, "metadata", "managedFields"); !found {
		t.Error("printing changed the caller's object")
	}
	if got := StripManagedFields("a string"); got != "a string" {
		t.Errorf("a value that is not an object is returned as is, got %v", got)
	}
}

func TestPrint_NameIsOnePerLine(t *testing.T) {
	list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*crewWithManagedFields(), *crewWithManagedFields()}}
	buf := new(bytes.Buffer)
	if err := Print(buf, FormatName, list); err != nil {
		t.Fatal(err)
	}
	if want := "crew.kubemoot.ai/demo\ncrew.kubemoot.ai/demo\n"; buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
	buf.Reset()
	if err := Print(buf, FormatName, crewWithManagedFields()); err != nil || buf.String() != "crew.kubemoot.ai/demo\n" {
		t.Errorf("one object: %q, %v", buf.String(), err)
	}
	if err := Print(buf, FormatName, map[string]string{"a": "b"}); err == nil {
		t.Error("a result with no names cannot be printed with -o name")
	}
	buf.Reset()
	if err := PrintNames(buf, []string{"a", "b"}); err != nil || buf.String() != "a\nb\n" {
		t.Errorf("PrintNames: %q, %v", buf.String(), err)
	}
}

func TestValidateData_RefusesName(t *testing.T) {
	for _, f := range []Format{FormatYAML, FormatJSON, FormatKYAML} {
		if err := ValidateData(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	for _, f := range []Format{FormatName, "table", "wide", ""} {
		if err := ValidateData(f); err == nil {
			t.Errorf("%q must not be a data format", f)
		}
	}
	if h := DataFormatHelp("x"); strings.Contains(h, "name") || !strings.Contains(h, "kyaml") {
		t.Errorf("data help: %q", h)
	}
	if h := FormatHelp(""); !strings.Contains(h, "name") {
		t.Errorf("help: %q", h)
	}
}
