package resource

import (
	"fmt"
	"io"

	"github.com/kubemoot/kmctl/internal/output"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	headerContext = "CONTEXT"
	noContext     = "-"
)

// ContextPaths are the Crew status fields the context figures read; the Tier 2
// contract test checks each one against the CRD schema.
var ContextPaths = []string{
	"status.context.promptChars",
	"status.context.toolChars",
	"status.context.reportingAgents",
	"status.agentCount",
	"status.agents.name",
	"status.agents.context.promptChars",
	"status.agents.context.toolChars",
	"status.agents.context.tools",
	"status.agents.context.models.name",
	"status.agents.context.models.lastPromptTokens",
	"status.agents.context.models.avgPromptTokens",
	"status.agents.context.models.samples",
}

// ShortChars writes a character count in a short form: 840 chars, 12.4k chars, 1.2M chars.
func ShortChars(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM chars", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk chars", float64(n)/1000)
	}
	return fmt.Sprintf("%d chars", n)
}

// contextCell is the crew's prompt plus tool characters as the Crew reports them in
// status.context, or - when no agent reported.
func contextCell(obj map[string]any) string {
	ctx, found, _ := unstructured.NestedMap(obj, "status", "context")
	if !found {
		return noContext
	}
	prompt, okP := int64Field(ctx, "promptChars")
	tools, okT := int64Field(ctx, "toolChars")
	if !okP && !okT {
		return noContext
	}
	return ShortChars(prompt + tools)
}

// RenderContext writes what each agent's context costs, as the Crew status reports it:
// prompt and tool characters, the tool count, and per model the prompt tokens the model
// server counted. An agent that never reported shows "no report". Nothing is written
// when the status lists no agents.
func RenderContext(w io.Writer, obj map[string]any) error {
	out := output.NewWriter(w)
	agents, _, _ := unstructured.NestedSlice(obj, "status", "agents")
	if len(agents) == 0 {
		return out.Err()
	}
	if total := contextCell(obj); total == noContext {
		out.Printf("\nContext:   no agent has reported\n")
	} else {
		out.Printf("\nContext:   %s in total%s\n", total, reportingNote(obj, len(agents)))
	}
	for _, a := range agents {
		m, _ := a.(map[string]any)
		renderAgentContext(out, m)
	}
	return out.Err()
}

func renderAgentContext(out *output.Writer, agent map[string]any) {
	name := orNone(stringField(agent, "name"))
	ctx, _ := agent["context"].(map[string]any)
	if ctx == nil {
		out.Printf("  %s: no report\n", name)
		return
	}
	out.Printf("  %s: prompt %s, tools %s (%s tools)\n", name,
		ShortChars(intOr0(ctx, "promptChars")), ShortChars(intOr0(ctx, "toolChars")), count(ctx, "tools"))
	models, _ := ctx["models"].([]any)
	for _, mo := range models {
		m, _ := mo.(map[string]any)
		out.Printf("    model %s: last %s tokens, average %s tokens, %s samples\n",
			orNone(stringField(m, "name")), count(m, "lastPromptTokens"), count(m, "avgPromptTokens"), count(m, "samples"))
	}
}

func intOr0(m map[string]any, key string) int64 {
	n, _ := int64Field(m, key)
	return n
}

// reportingNote is " (N of M agents reported)" from status.context.reportingAgents and
// the crew's agent count, or nothing when the Crew does not state how many reported.
func reportingNote(obj map[string]any, listed int) string {
	ctx, _, _ := unstructured.NestedMap(obj, "status", "context")
	n, ok := int64Field(ctx, "reportingAgents")
	if !ok {
		return ""
	}
	total, _, _ := unstructured.NestedFieldNoCopy(obj, "status", "agentCount")
	m := int64(listed)
	if tm := map[string]any{"v": total}; total != nil {
		if v, ok := int64Field(tm, "v"); ok {
			m = v
		}
	}
	return fmt.Sprintf(" (%d of %d agents reported)", n, m)
}
