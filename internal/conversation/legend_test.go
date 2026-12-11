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

func TestLegendListsOnlyTheSignalsThatAppeared(t *testing.T) {
	got := Legend(trackerWith("agree", "concern", "agree"))
	if got != "agree: the agent agrees with the answer; concern: the agent flagged doubt about part of its answer" {
		t.Errorf("legend = %q", got)
	}
	if strings.Contains(got, "block") || strings.Contains(got, "stand_aside") {
		t.Errorf("a signal that did not appear is listed: %q", got)
	}
}

func TestLegendIsEmptyWithoutSignalsAndIgnoresUnknownOnes(t *testing.T) {
	if got := Legend(trackerWith()); got != "" {
		t.Errorf("no agents: %q", got)
	}
	if got := Legend(trackerWith("mystery")); got != "" {
		t.Errorf("unknown signal: %q", got)
	}
}

func TestLegendShowsUnderTheAgentRowsAndInThePlainClosing(t *testing.T) {
	tr := trackerWith("concern")
	m := liveModel{o: Options{Crew: "c"}, t: tr}
	if out := m.render(); !strings.Contains(out, "concern: the agent flagged doubt") {
		t.Errorf("full view:\n%s", out)
	}
	if out := closing(tr, Options{Crew: "c", ConversationID: "id"}); !strings.Contains(out, "Legend: concern: the agent flagged doubt") {
		t.Errorf("plain closing:\n%s", out)
	}
	if out := closing(trackerWith(), Options{Crew: "c"}); strings.Contains(out, "Legend:") {
		t.Errorf("no signals, no legend:\n%s", out)
	}
}

func TestPrintedFollowUpCommandsNameTheRunningBinary(t *testing.T) {
	restore := selfcmdOverride()
	defer restore()
	for _, got := range []string{FollowUp("c", "ns", "id"), WorkspaceFetch("c", "ns", "k"), Reattach("c", "ns", "id")} {
		if !strings.HasPrefix(got, `C:\My Tools\kmctl.exe conversation `) {
			t.Errorf("command = %q", got)
		}
	}
	restore()
	if got := FollowUp("c", "ns", "id"); !strings.HasPrefix(got, "kmctl conversation ask c") {
		t.Errorf("on the path: %q", got)
	}
}
