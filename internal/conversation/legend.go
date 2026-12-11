package conversation

// signalMeaning says in a few words what each signal kind means. A concern is a normal consensus signal, not
// an error, and the Signals line says so.
var signalMeaning = []struct{ kind, text string }{
	{signalAgree, "the agent agrees with the answer"},
	{signalConcern, "the agent flagged doubt about part of its answer"},
	{signalBlock, "the agent objected to the answer"},
	{signalFailure, "the agent could not finish"},
	{signalStandAside, "the agent had nothing to add"},
}

// meaningNote is " (what the signal means)" for a known kind, so the Signals line explains itself; "" for a kind
// kmctl does not know.
func meaningNote(kind string) string {
	for _, m := range signalMeaning {
		if m.kind == kind {
			return " (" + m.text + ")"
		}
	}
	return ""
}
