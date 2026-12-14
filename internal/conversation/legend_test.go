package conversation

import (
	"strings"
	"testing"
)

func trackerWith(signals ...string) *Tracker {
	t := &Tracker{}
	for i, s := range signals {
		t.agents = append(t.agents, &Agent{Name: "a" + string(rune('0'+i)), Signal: s, Step: s})
	}
	return t
}

func TestSignalsLineExplainsEachKindThatAppeared(t *testing.T) {
	s := Summary{Signals: map[string]int{"agree": 2, "concern": 1}}
	got := s.signalsLine()
	want := "Signals: 2 agree (the agent agrees with the answer), 1 concern (the agent flagged doubt about part of its answer)"
	if got != want {
		t.Errorf("signals line = %q", got)
	}
	if strings.Contains(got, "block") {
		t.Errorf("a signal that did not appear is listed: %q", got)
	}
	if got := (Summary{Signals: map[string]int{"mystery": 1}}).signalsLine(); got != "Signals: 1 mystery" {
		t.Errorf("unknown kind: %q", got)
	}
}

func TestAnswerScreensCarryNoSeparateLegend(t *testing.T) {
	tr := trackerWith("concern")
	if out := (liveModel{o: Options{Crew: "c"}, t: tr}).render(); strings.Contains(out, "flagged doubt") {
		t.Errorf("full view has a legend line:\n%s", out)
	}
	out := closing(tr, Options{Crew: "c", ConversationID: "id"})
	if strings.Contains(out, "Legend:") || !strings.Contains(out, "- Signals: 1 concern (the agent flagged doubt") {
		t.Errorf("plain closing:\n%s", out)
	}
}

func TestPrintedFollowUpCommandsNameTheRunningBinary(t *testing.T) {
	restore := selfcmdOverride()
	defer restore()
	for _, got := range []string{FollowUp("c", "ns", "id", ""), WorkspaceFetch("c", "ns", "k", ""), Reattach("c", "ns", "id", "")} {
		if !strings.HasPrefix(got, `C:\My Tools\kmoot.exe conversation `) {
			t.Errorf("command = %q", got)
		}
	}
	restore()
	if got := FollowUp("c", "ns", "id", ""); !strings.HasPrefix(got, "kubectl kmoot conversation ask c") {
		t.Errorf("on the path: %q", got)
	}
}

func TestPrintedCommandsCarryTheContextTheUserPassed(t *testing.T) {
	flags := " --context kind-kubemoot --kubeconfig /k/config"
	for _, got := range []string{FollowUp("c", "ns", "id", flags), WorkspaceFetch("c", "ns", "k", flags), Reattach("c", "ns", "id", flags)} {
		if !strings.HasPrefix(got, "kubectl kmoot --context kind-kubemoot --kubeconfig /k/config conversation ") {
			t.Errorf("command lacks the global flags: %q", got)
		}
	}
	if got := FollowUp("c", "ns", "id", ""); strings.Contains(got, "--context") || !strings.Contains(got, "ask c '<next question>' -n ns") {
		t.Errorf("no flags given, single-quoted question: %q", got)
	}
}
