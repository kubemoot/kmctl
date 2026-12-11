package install

import (
	"context"
	"fmt"
	"strings"
)

// dashboardURL is where the dashboard answers once its port is forwarded.
const dashboardURL = "http://localhost:8080"

// stepBody is where the sentence of a numbered step starts, and the other questions line up under it.
const stepBody = 5

// summary is the last screen: a title line with the version, context and total time, the rows of what was
// made, then the numbered next steps, each a sentence and its command, and a link.
func (r *run) summary(ctx context.Context) {
	u := r.in.UI
	if r.answer != "" {
		u.Section("The crew answered", Row{"Question", r.in.O.Ask}, Row{"Answer", r.answer})
	}
	ctxName := r.target.Context
	u.heading(fmt.Sprintf("%s is installed (%s, %s)", r.kubemootName(), ctxName, clock(r.in.D.Now().Sub(r.started))))
	u.rows([]Row{{"Context", ctxName + " (your current context is unchanged)"}, {"Models", r.modelsText()}, {"Record", r.rec.Path}})
	u.heading("Next steps")
	r.askStep(ctx)
	r.nextStep(2, "Watch the crew discuss it in the dashboard ("+dashboardURL+").",
		fmt.Sprintf("kubectl --context %s port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80", ctxName))
	r.nextStep(3, "Change the model or add a model server: edit "+r.in.D.ModelFilePath()+", then apply it.",
		fmt.Sprintf("kubectl --context %s apply -f %s", ctxName, r.in.D.ModelFilePath()))
	r.nextStep(4, "Remove it. The model file and Ollama's models stay.", fmt.Sprintf("%s uninstall --context %s", r.in.D.Self(), ctxName))
	_, _ = fmt.Fprintf(u.Out, "\nMore: %s\n", NextStepsDocs)
}

// kubemootName is "Kubemoot 0.99.0", or "Kubemoot" when the version is not known.
func (r *run) kubemootName() string {
	if r.version == "" {
		return productName
	}
	return productName + " " + r.version
}

// step prints the sentence of a numbered step, its continuation lines under the words.
func (r *run) step(text string) {
	r.in.UI.printWrapped("  ", strings.Repeat(" ", stepBody), text)
}

// nextStep prints a numbered sentence and its command, indented under it.
func (r *run) nextStep(n int, sentence, command string) {
	r.step(fmt.Sprintf("%d. %s", n, sentence))
	r.in.UI.PrintCommandAt(stepIndent, command)
}

// askStep is the first next step: an example question from the crew as a command, and two more to try.
func (r *run) askStep(ctx context.Context) {
	first, others := shownQuestions(r.exampleQuestions(ctx), r.in.D.perm())
	r.step("1. Ask the crew a question. The first answer loads the model and can take a minute or two; later answers are faster.")
	r.in.UI.PrintCommandAt(stepIndent, r.askCommand(first))
	if len(others) == 0 {
		return
	}
	r.in.UI.Text(stepBody, "Other questions to try:")
	for _, q := range others {
		r.in.UI.Text(stepIndent, q)
	}
}
