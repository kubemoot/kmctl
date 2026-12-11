package conversation

import "strings"

// signalMeaning says in a few words what each signal kind means. A concern is a normal consensus signal, not
// an error, and the legend says so where the "!" shows.
var signalMeaning = []struct{ kind, text string }{
	{signalAgree, "the agent agrees with the answer"},
	{signalConcern, "the agent flagged doubt about part of its answer"},
	{signalBlock, "the agent objected to the answer"},
	{signalFailure, "the agent could not finish"},
	{signalStandAside, "the agent had nothing to add"},
}

// Legend is one line that explains the signals the agents gave, listing only the kinds that appeared: "concern:
// the agent flagged doubt about part of its answer". It is empty when no agent has signalled.
func Legend(t *Tracker) string {
	seen := map[string]bool{}
	for _, a := range t.Agents() {
		if a.Done() {
			seen[a.Signal] = true
		}
	}
	var parts []string
	for _, m := range signalMeaning {
		if seen[m.kind] {
			parts = append(parts, m.kind+": "+m.text)
		}
	}
	return strings.Join(parts, "; ")
}
