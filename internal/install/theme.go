package install

import (
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

// accentTheme is the theme of the questions: the bar at the left of the focused question has the accent color
// of the section rules, and the question sits under its section's two-space indent.
func accentTheme(isDark bool) *huh.Styles {
	t := huh.ThemeCharm(isDark)
	t.Focused.Base = t.Focused.Base.BorderForeground(lipgloss.Color("63")).MarginLeft(sectionIndent)
	t.Focused.Card = t.Focused.Base
	t.Blurred.Base = t.Blurred.Base.MarginLeft(sectionIndent)
	t.Blurred.Card = t.Blurred.Base
	return t
}
