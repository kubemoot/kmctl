package install

import (
	"context"
	"errors"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmctl/internal/clierr"
)

// flow is what the questions have decided so far, and which of them showed a menu.
type flow struct {
	res     Resolved
	target  Target
	cluster Cluster
	reading MemoryReading
	model   ModelChoice
	asked   []bool // per step: it showed a question the last time it ran
	dryRun  bool   // the plan was printed and the install is over
}

// A step asks one question (with the detection that follows it) and records its answer in the flow.
type step func(*Installer, context.Context, *flow) error

// steps run in order. A step that returns ErrBack sends the flow to the nearest earlier step that asked, which asks
// again with its last answer preselected and runs again whatever detection follows it.
var steps = []step{(*Installer).stepWhere, (*Installer).stepServer, (*Installer).stepModel, (*Installer).stepProceed}

// runFlow runs the steps, going back on request. Esc on the first question that was asked does nothing: no menu
// before it is allowed to go back.
func (in *Installer) runFlow(ctx context.Context, f *flow) error {
	f.asked = make([]bool, len(steps))
	defer func() { in.UI.AllowBack = false }()
	in.UI.heading(choicesTitle)
	for i := 0; i < len(steps); {
		in.UI.AllowBack = f.askedBefore(i) >= 0
		before := in.UI.asks
		err := steps[i](in, ctx, f)
		f.asked[i] = in.UI.asks > before
		if err == nil {
			in.answerRow(i, f)
		}
		switch {
		case errors.Is(err, ErrBack):
			i = max(f.askedBefore(i), 0)
		case err != nil:
			// the plan will not be shown: the notes and warnings gathered so far are said now, as a section
			if rows := in.UI.noticeRows(); len(rows) > 0 {
				in.UI.Section("Notes", rows...)
			}
			return err
		default:
			i++
		}
	}
	return nil
}

// askedBefore is the nearest step before i that showed a question, or -1.
func (f *flow) askedBefore(i int) int {
	for j := i - 1; j >= 0; j-- {
		if f.asked[j] {
			return j
		}
	}
	return -1
}

func (in *Installer) stepWhere(ctx context.Context, f *flow) error {
	t, err := in.chooseTarget(ctx)
	if err != nil {
		return err
	}
	// The tools of the path just chosen replace those of an earlier choice: going back from a new kind cluster to an
	// existing context drops docker and kind.
	if err := in.needTools(t.New); err != nil {
		return err
	}
	cluster, reading, err := in.check(ctx, t)
	if err != nil {
		return err
	}
	f.target, f.cluster, f.reading = t, cluster, reading
	in.archWarn = in.archWarning(ctx, t, cluster)
	return nil
}

func (in *Installer) stepServer(ctx context.Context, f *flow) error {
	model, err := in.chooseModelServer(ctx, in.checked.hosts, f.reading)
	f.model = model
	return err
}

func (in *Installer) stepModel(ctx context.Context, f *flow) error {
	pick, err := in.chooseModelName(ctx, f.model, in.acc)
	f.model.Pick = pick
	return err
}

// stepProceed is the plan and, for a real install, the last question.
func (in *Installer) stepProceed(ctx context.Context, f *flow) error {
	route, err := in.hostRoute(ctx, f.target, f.cluster, f.model)
	if err != nil {
		return err
	}
	in.summarize(ctx, f.target, f.model, f.res, f.reading, f.cluster)
	if err := in.certainFailure(ctx, f.target, f.cluster); err != nil {
		return in.stopAtPlan(err)
	}
	if in.O.DryRun {
		in.dryRun(f.target, f.model, route)
		f.dryRun = true
		return nil
	}
	return in.confirm(f.target, f.model)
}

// stopAtPlan ends the flow at a plan that cannot succeed. With --yes or --dry-run (nobody to ask) it is the refusal itself;
// otherwise it says so and offers only going back to choose again, or quitting.
func (in *Installer) stopAtPlan(refusal error) error {
	if in.O.Yes || in.O.DryRun || !in.UI.AllowBack {
		return refusal // nobody to ask, or no earlier question to go back to: the flags chose this
	}
	ce, _ := clierr.As(refusal)
	pick := answerMenu
	q := Question{
		ID: "plan-refused", Hint: "--new-kind", Note: ce.Message + " " + ce.Hint,
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title("This install cannot succeed as planned.").Description(ce.Message+" "+ce.Hint).Options(
				huh.NewOption("Go back and choose again", answerMenu),
				huh.NewOption("Quit (nothing was changed)", answerQuit),
			).Value(&pick)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return err
	}
	if pick == answerMenu {
		return ErrBack
	}
	return refusal
}

// answerQuit is the answer that ends the install at a plan that cannot succeed.
const answerQuit = "quit"
