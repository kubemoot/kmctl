package install

import (
	"math/rand/v2"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
)

const (
	cookieQuestion = "Why does chilling chocolate chip cookie dough overnight make better cookies?"
	shipQuestion   = "If a ship has every plank replaced over time, is it still the same ship?"
)

// crewWithQuestions is the objects of a healthy install whose Crew carries the example-questions annotation.
func crewWithQuestions(annotation string) []runtime.Object {
	return annotateCrew(readyObjects("ollama-local"), annotation)
}

// annotateCrew puts the example-questions annotation on the Crew among the objects.
func annotateCrew(objs []runtime.Object, annotation string) []runtime.Object {
	for _, o := range objs {
		if u, ok := o.(*unstructuredPod); ok && u.GetKind() == "Crew" {
			u.SetAnnotations(map[string]string{annotationExampleQuestions: annotation})
		}
	}
	return objs
}

func TestParseQuestionsReadsJSONAndLiteralBlocksAndRefusesBrokenJSON(t *testing.T) {
	for name, c := range map[string]struct {
		in   string
		want []string
	}{
		"json":        {`["a?", "b?"]`, []string{"a?", "b?"}},
		"block":       {"a?\nb \"quoted\" c?\n\n  d?\n", []string{"a?", `b "quoted" c?`, "d?"}},
		"dashed":      {"- a?\n- b?", []string{"a?", "b?"}},
		"blanks":      {`["a?", "  ", ""]`, []string{"a?"}},
		"empty":       {"", nil},
		"broken json": {`["a?"`, nil},
		"an object":   {`{"a": 1}`, []string{`{"a": 1}`}},
	} {
		if got := parseQuestions(c.in); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestShownQuestionsPickOneAndTwoMoreDistinct(t *testing.T) {
	all := []string{"q0", "q1", "q2", "q3", "q4"}
	reverse := func(n int) []int {
		out := make([]int, n)
		for i := range out {
			out[i] = n - 1 - i
		}
		return out
	}
	first, others := shownQuestions(all, reverse)
	expect(t, first == "q4" && strings.Join(others, ",") == "q3,q2", "first %q others %q", first, others)
	first, others = shownQuestions(all[:2], reverse)
	expect(t, first == "q1" && strings.Join(others, ",") == "q0", "two questions: %q %q", first, others)
	first, others = shownQuestions(all[:1], reverse)
	expect(t, first == "q0" && len(others) == 0, "one question: %q %q", first, others)
	first, others = shownQuestions(nil, reverse)
	expect(t, first == placeholderQuestion && len(others) == 0, "none: %q", first)
	seen := map[string]bool{}
	for range 50 {
		f, o := shownQuestions(all, rand.Perm)
		expect(t, len(o) == 2 && f != o[0] && f != o[1] && o[0] != o[1], "not distinct: %q %q", f, o)
		seen[f] = true
	}
	expect(t, len(seen) > 1, "the first question never varies")
}

func TestFinalScreenReadsTheManifestWhenTheCrewHasNoAnnotation(t *testing.T) {
	r := &run{manifests: map[string]string{"crew/crew.yaml": "kind: Crew\nmetadata:\n  name: hello\n  annotations:\n    kubemoot.ai/example-questions: |\n      - " + cookieQuestion + "\n"}}
	got := r.exampleQuestions(t.Context())
	expect(t, len(got) == 1 && got[0] == cookieQuestion, "manifest questions: %q", got)
}

func TestFinalScreenFallsBackToAPlaceholderAndHardcodesNoQuestion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install failed")
	out := rig.out.String()
	expectContains(t, out, "conversation ask hello '<your question>' -n hello")
	expectAbsent(t, out, "capital of France", "Other questions to try:")
	bad := newTestCluster(t, clusterOpts{objects: crewWithQuestions(`["broken`)})
	r := &run{cluster: bad}
	expect(t, len(r.exampleQuestions(t.Context())) == 0, "a bad annotation gives none")
}

func TestQuestionsAreQuotedForPOSIXAndPowerShell(t *testing.T) {
	q := `Why does English spell "though" and it's $HOME so oddly?`
	expect(t, quoteQuestion(q, "linux") == `'Why does English spell "though" and it'\''s $HOME so oddly?'`, "posix: %s", quoteQuestion(q, "linux"))
	expect(t, quoteQuestion(q, "windows") == `'Why does English spell "though" and it''s $HOME so oddly?'`, "powershell: %s", quoteQuestion(q, "windows"))
	expect(t, quoteQuestion("plain?", "darwin") == "'plain?'", "plain")
}

func TestFinalScreenEndsWithTheNextStepsLink(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true}) == nil, "install failed")
	out := strings.TrimSpace(rig.out.String())
	expect(t, strings.HasSuffix(out, "More: https://kubemoot.org/docs/introduction/next-steps/"), "the last line:\n%s", out)
	expect(t, strings.HasPrefix(ObservabilityDocs, DocsBase) && strings.HasPrefix(NextStepsDocs, DocsBase), "one base address")
}
