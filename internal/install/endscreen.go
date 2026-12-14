package install

import (
	"context"
	"fmt"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// dashboardURL is where the dashboard answers once its port is forwarded.
const dashboardURL = "http://localhost:8080/dashboard"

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
	u.heading(fmt.Sprintf("%s is installed (%s)", r.kubemootName(), ctxName))
	u.rows([]Row{{"Context", ctxName + " (your current context is unchanged)"}, {"Models", r.modelsText()}, {"Record", r.rec.Path}})
	u.heading("Next steps")
	r.askStep(ctx)
	r.nextStep(2, "Watch the crew discuss it in the dashboard ("+dashboardURL+").",
		fmt.Sprintf("kubectl --context %s port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80", selfcmd.Arg(ctxName, r.in.D.GOOS)))
	r.nextStep(3, "Change the model or add a model server: edit "+r.in.D.ModelFilePath()+", then apply it.",
		fmt.Sprintf("kubectl --context %s apply -f %s", selfcmd.Arg(ctxName, r.in.D.GOOS), selfcmd.Arg(r.in.D.ModelFilePath(), r.in.D.GOOS)))
	r.nextStep(4, "Remove it. The model file stays.", fmt.Sprintf("%s uninstall --context %s", r.in.D.Self(), selfcmd.Arg(ctxName, r.in.D.GOOS)))
	u.blank()
	u.Text(sectionIndent, "More: "+NextStepsDocs)
}

// kubemootName is "Kubemoot 0.99.0", or "Kubemoot" when the version is not known.
func (r *run) kubemootName() string {
	if r.version == "" {
		return productName
	}
	return productName + " " + r.version
}

// step prints the sentence of a numbered step, its continuation lines under the words.
func (r *run) step(text string) { r.in.UI.StepText(text) }

// nextStep prints a numbered sentence and its command, indented under it.
func (r *run) nextStep(n int, sentence, command string) {
	r.in.UI.NextStep(n, sentence, command)
}

// askStep is the first next step: an example question from the crew as a command, and two more to try.
func (r *run) askStep(ctx context.Context) {
	first, others := shownQuestions(r.exampleQuestions(ctx), r.in.D.perm())
	r.step("1. Ask the crew a question. The first answer loads the model, so allow a minute or two.")
	r.in.UI.PrintCommandAt(stepIndent, r.askCommand(first))
	if r.mode == ModeProduction {
		r.in.UI.Text(stepBody, productionAskNote)
	}
	if len(others) == 0 {
		return
	}
	r.in.UI.Text(stepBody, "Other questions to try:")
	for _, q := range others {
		r.in.UI.Text(stepIndent, q)
	}
}
