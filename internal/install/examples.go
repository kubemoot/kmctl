package install

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"
)

// annotationExampleQuestions is the Crew annotation that lists the questions the crew suggests: a YAML or JSON
// list of strings. The crew says what to ask it; kmctl names no question.
const annotationExampleQuestions = "kubemoot.ai/example-questions"

// placeholderQuestion stands in when the crew suggests none.
const placeholderQuestion = "<your question>"

// parseQuestions reads the annotation: a JSON array of strings, or a YAML literal block with one question per
// line (a "- " before each is allowed). Blank lines and blank questions are dropped; a JSON array that does not
// parse gives none.
func parseQuestions(text string) []string {
	text = strings.TrimSpace(text)
	var list []string
	if strings.HasPrefix(text, "[") {
		if json.Unmarshal([]byte(text), &list) != nil {
			return nil
		}
	} else {
		for _, line := range strings.Split(text, "\n") {
			list = append(list, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")))
		}
	}
	var out []string
	for _, q := range list {
		if q = strings.TrimSpace(q); q != "" {
			out = append(out, q)
		}
	}
	return out
}

// shownQuestions picks the example command's question and up to two others at random, distinct, from the
// crew's list. perm gives a random order of n positions; fewer questions show what there are.
func shownQuestions(all []string, perm func(int) []int) (first string, others []string) {
	if len(all) == 0 {
		return placeholderQuestion, nil
	}
	order := perm(len(all))
	first = all[order[0]]
	for _, i := range order[1:min(len(order), shownOthers+1)] {
		others = append(others, all[i])
	}
	return first, others
}

// shownOthers is how many more questions the screen suggests.
const shownOthers = 2

// exampleQuestions are the questions the installed Crew suggests through its annotation, else the ones the crew
// manifest of this install carries, else none.
func (r *run) exampleQuestions(ctx context.Context) []string {
	if r.cluster != nil {
		if crew, err := r.cluster.Get(ctx, gvrCrew, crewNamespace, crewName); err == nil {
			if q := parseQuestions(crew.GetAnnotations()[annotationExampleQuestions]); len(q) > 0 {
				return q
			}
		}
	}
	var meta struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	if yaml.Unmarshal([]byte(r.manifest("crew/crew.yaml")), &meta) != nil {
		return nil
	}
	return parseQuestions(meta.Metadata.Annotations[annotationExampleQuestions])
}

// askCommand is the conversation ask command for a question, quoted for the shell of this machine.
func (r *run) askCommand(question string) string {
	return fmt.Sprintf("%s --context %s conversation ask %s %s -n %s", r.in.D.Self(), r.target.Context, crewName, quoteQuestion(question, r.in.D.GOOS), crewNamespace)
}

// quoteQuestion wraps a question in single quotes, which neither a POSIX shell nor PowerShell reads into: a
// single quote inside is written '\” for POSIX and ” for PowerShell (Windows).
func quoteQuestion(q, goos string) string {
	inner := "'\\''"
	if goos == "windows" {
		inner = "''"
	}
	return "'" + strings.ReplaceAll(q, "'", inner) + "'"
}
