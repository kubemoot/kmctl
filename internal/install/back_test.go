package install

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func TestHelpLineOffersBackOnlyAfterTheFirstQuestion(t *testing.T) {
	expect(t, helpLine(false) == "Enter: choose   Ctrl-C: quit", "first: %q", helpLine(false))
	expect(t, helpLine(true) == "Enter: choose   Esc: back   Ctrl-C: quit", "later: %q", helpLine(true))
}

func escKey() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyEscape} }

func newSelect(t *testing.T) *huh.Select[string] {
	t.Helper()
	v := "a"
	s := huh.NewSelect[string]().Options(huh.NewOption("alpha", "a"), huh.NewOption("beta", "b")).Value(&v)
	s.WithKeyMap(huh.NewDefaultKeyMap())
	s.Focus()
	return s
}

func TestBackFilterTurnsEscIntoBack(t *testing.T) {
	s := newSelect(t)
	back := false
	f := backFilter(func() huh.Field { return s }, true, &back)
	expect(t, f(nil, tea.KeyPressMsg{Code: 'x', Text: "x"}) != nil && !back, "another key passes through")
	_, quit := f(nil, escKey()).(tea.QuitMsg)
	expect(t, quit && back, "Esc ends the form with back set")
}

func TestBackFilterOnTheFirstQuestionDoesNothing(t *testing.T) {
	s := newSelect(t)
	back := false
	f := backFilter(func() huh.Field { return s }, false, &back)
	expect(t, f(nil, escKey()) == nil && !back, "Esc is swallowed and goes nowhere")
}

func TestEscClearsAFilterBeforeItGoesBack(t *testing.T) {
	s := newSelect(t)
	back := false
	f := backFilter(func() huh.Field { return s }, true, &back)
	s.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	expect(t, f(nil, escKey()) != nil && !back, "Esc while filtering is the select's: it sets the filter")
	s.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	s.Update(escKey()) // sets the filter
	expect(t, f(nil, escKey()) != nil && !back, "Esc with a filter held is the select's: it clears the filter")
	s.Update(escKey()) // clears it
	_, quit := f(nil, escKey()).(tea.QuitMsg)
	expect(t, quit && back, "the next Esc goes back")
}

// backRig is a plain install of an existing context with a host Ollama; its dry run asks where, the server
// and the model.
func backRig(t *testing.T, stdin string) (*installRig, string, error) {
	t.Helper()
	rig := modelRig(t, &ollamaFake{}, smi5070)
	o := Options{DryRun: true, ModeSet: true, KindName: DefaultKindName, RealCommand: "kubectl kmoot install"}
	err := (&Installer{D: rig.Deps, UI: plainUI(rig.testDeps, stdin), O: o}).Run(t.Context())
	return rig, flatten(rig.out.String()), err
}

func TestPlainBackGoesToThePreviousQuestionWithItsAnswerPreselected(t *testing.T) {
	// where: prod (2); server: b; where again, Enter keeps prod; server 1; model 1
	rig, out, err := backRig(t, "2\nb\n\n1\n1\n")
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, strings.Count(out, "Where should Kubemoot be installed?") == 2, "the where question was asked twice:\n%s", out)
	expectContains(t, out, "Enter a number between 1 and 3 [2]")
	expectContains(t, flatten(out), "Where the existing context prod")
	expect(t, strings.Count(out, "Type b to go back.") >= 2, "the prompt says how to go back")
}

func TestBackToWhereAndChangingTheTargetRunsThePreflightAgain(t *testing.T) {
	ownTools(t)
	rig, out, err := backRig(t, "2\nb\n3\n1\n1\n")
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	ran := strings.Join(rig.runner.ran(), "\n")
	p, s := strings.Index(ran, "--kube-context prod "), strings.LastIndex(ran, "--kube-context staging ")
	expect(t, p >= 0 && s > p, "the checks ran for prod, then again for staging:\n%s", ran)
	expectContains(t, flatten(out), "Where the existing context staging")
}

func TestBackFromTheModelRereadsTheServerAndKeepsItsAnswer(t *testing.T) {
	// where 2; server 1; model b; server (Enter keeps 1); model 1
	rig, out, err := backRig(t, "2\n1\nb\n\n1\n")
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, strings.Count(out, "Which model server should the crew use?") == 2 && strings.Count(out, "Which model should the crew use?") == 2, "server and model asked twice:\n%s", out)
}

func TestPlainBackOnTheFirstQuestionIsNotOffered(t *testing.T) {
	// "b" is not an answer to the first question: it asks again.
	rig, out, err := backRig(t, "b\n2\n1\n1\n")
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	first := out[:strings.Index(out, "Next you choose the model it runs.")]
	expectAbsent(t, first, "Type b to go back.")
	expect(t, strings.Count(out, "Where should Kubemoot be installed?") >= 1, "the first question was asked")
}
