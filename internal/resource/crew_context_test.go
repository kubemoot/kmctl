package resource

import (
	"bytes"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestShortChars(t *testing.T) {
	cases := map[int64]string{0: "0 chars", 840: "840 chars", 999: "999 chars", 1000: "1.0k chars",
		12400: "12.4k chars", 999_999: "1000.0k chars", 1_200_000: "1.2M chars"}
	for n, want := range cases {
		if got := ShortChars(n); got != want {
			t.Errorf("ShortChars(%d) = %q, want %q", n, got, want)
		}
	}
}

func agentCtx(name string, prompt, tools, n int64) map[string]any {
	return map[string]any{"name": name, "context": map[string]any{
		"promptChars": prompt, "toolChars": tools, "tools": n,
		"models": []any{map[string]any{"name": "qwen", "lastPromptTokens": int64(3100), "avgPromptTokens": int64(2950), "samples": int64(12)}},
	}}
}

func contextCrews() []map[string]any {
	return []map[string]any{
		{"agents": []any{agentCtx("coordinator", 4000, 8400, 14), agentCtx("worker", 2000, 0, 0)},
			"agentCount": int64(3), "context": map[string]any{"promptChars": int64(6000), "toolChars": int64(8400), "reportingAgents": int64(2)}},
		{"agents": []any{agentCtx("coordinator", 900, 100, 2), map[string]any{"name": "worker"}},
			"context": map[string]any{"promptChars": int64(900), "toolChars": int64(100), "reportingAgents": int64(1)}},
		{"agents": []any{map[string]any{"name": "coordinator"}}},
		{},
	}
}

// CONTEXT shows the summed prompt and tool characters, or <none> when no agent reported.
func TestCrewTableContext(t *testing.T) {
	want := []string{"14.4k chars", "1.0k chars", noContext, noContext}
	for i, status := range contextCrews() {
		if got := Cell(crewWith("c", status).Object, Column{headerContext, "status.context"}); got != want[i] {
			t.Errorf("case %d: CONTEXT = %q, want %q", i, got, want[i])
		}
	}
	var buf bytes.Buffer
	k := Crew
	k.Columns = []Column{{"NAME", fieldMetadataName}, {headerContext, "status.context"}}
	var items []unstructured.Unstructured
	for i, status := range contextCrews() {
		items = append(items, crewWith("crew-"+string(rune('a'+i)), status))
	}
	if err := RenderTable(&buf, k, items, false); err != nil {
		t.Fatal(err)
	}
	assertGolden(t, "crew-context-table.golden", buf.Bytes())
}

func TestCrewContextDetails(t *testing.T) {
	for i, status := range contextCrews() {
		var buf bytes.Buffer
		if err := RenderCrewDetails(&buf, crewWith("c", status).Object); err != nil {
			t.Fatal(err)
		}
		assertGolden(t, "crew-context-details-"+string(rune('a'+i))+".golden", buf.Bytes())
	}
}
