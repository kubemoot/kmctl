package install

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// ErrBack is returned by a question when the person asked to go back to the one before: Esc in a menu, b in a
// plain prompt. It is a signal to the flow, never shown.
var ErrBack = errors.New("back")

// plainBack is what a person types at a plain prompt to go back.
const plainBack = "b"

const (
	helpBase = "Enter: choose"
	helpBack = "Esc: back"
	helpQuit = "Ctrl-C: quit"
)

// helpLine is the one line of keys under a menu; the first question has no way back.
func helpLine(canGoBack bool) string {
	parts := []string{helpBase}
	if canGoBack {
		parts = append(parts, helpBack)
	}
	return strings.Join(append(parts, helpQuit), "   ")
}

// filterKeepsEsc says whether Esc belongs to the field first: a select that is filtering (Esc sets the filter) or
// that holds a filter (Esc clears it) uses it before a second Esc goes back.
func filterKeepsEsc(f huh.Field) bool {
	if f == nil {
		return false
	}
	for _, b := range f.KeyBinds() {
		if !b.Enabled() {
			continue
		}
		if d := b.Help().Desc; d == "set filter" || d == "clear filter" {
			return true
		}
	}
	return false
}

// backFilter is the program filter that turns Esc into a quit of the form with *back set, except while a filter
// is in use. With canGoBack false Esc is swallowed: the first question has nothing before it.
func backFilter(focused func() huh.Field, canGoBack bool, back *bool) func(tea.Model, tea.Msg) tea.Msg {
	return func(_ tea.Model, msg tea.Msg) tea.Msg {
		k, ok := msg.(tea.KeyPressMsg)
		if !ok || k.String() != "esc" || filterKeepsEsc(focused()) {
			return msg
		}
		if !canGoBack {
			return nil
		}
		*back = true
		return tea.QuitMsg{}
	}
}
