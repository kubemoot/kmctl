package install

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
)

// The layout of every screen of the install: a bold heading line, then content indented two spaces. Rows have
// their labels in one column; values wrap at the terminal's width with a hanging indent to the value column.
// Commands sit on lines of their own and are never wrapped. Only headings and commands take color.
const (
	sectionIndent = 2 // the content of a section
	stepIndent    = 7 // a command under a numbered step ("  1. " is five, and two more)
	labelGap      = 2 // the spaces between the longest label and its values
)

var (
	styleHeading = lipgloss.NewStyle().Bold(true)
	styleCommand = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
)

// Row is one label and value of a section. A value of several lines ("\n") lines up under its first.
type Row struct{ Label, Value string }

// heading prints a blank line, then the heading in bold on a terminal.
func (u *UI) heading(text string) {
	if u.Styled {
		text = styleHeading.Render(text)
	}
	_, _ = fmt.Fprintf(u.writer(), "\n%s\n", text)
}

// textWidth is the width lines wrap at, one less than the terminal's so a full line does not wrap by itself;
// 0 (no wrapping) when the output is not a terminal.
func (u *UI) textWidth() int {
	if w := u.termWidth(); w > 0 {
		return w - 1
	}
	return 0
}

// Section prints a heading and its rows, the labels aligned to the longest.
func (u *UI) Section(title string, rows ...Row) {
	u.heading(title)
	u.rows(rows)
}

// rows prints label and value rows at the section indent.
func (u *UI) rows(rows []Row) {
	column := 0
	for _, r := range rows {
		column = max(column, utf8.RuneCountInString(r.Label))
	}
	column += labelGap
	for _, r := range rows {
		label := r.Label + strings.Repeat(" ", column-utf8.RuneCountInString(r.Label))
		for i, line := range strings.Split(r.Value, "\n") {
			lead := strings.Repeat(" ", sectionIndent+column)
			if i == 0 {
				lead = strings.Repeat(" ", sectionIndent) + label
			}
			u.printWrapped(lead, strings.Repeat(" ", sectionIndent+column), line)
		}
	}
}

// Block prints a heading and lines of text under it, each wrapped with its continuation lines under its text.
func (u *UI) Block(title string, lines ...string) {
	u.heading(title)
	lead := strings.Repeat(" ", sectionIndent)
	for _, l := range lines {
		extra := strings.Repeat(" ", len(l)-len(strings.TrimLeft(l, " ")))
		u.printWrapped(lead+extra, lead+extra, l)
	}
}

// Text prints one sentence at an indent, its continuation lines under it.
func (u *UI) Text(indent int, text string) {
	pad := strings.Repeat(" ", indent)
	u.printWrapped(pad, pad, text)
}

// printWrapped prints text after lead, wrapped on word boundaries to the terminal's width, the continuation
// lines starting with hang. A word longer than the width stays whole.
func (u *UI) printWrapped(lead, hang, text string) {
	width := u.textWidth()
	line, empty := lead, true
	var out []string
	for _, w := range strings.Fields(text) {
		if !empty && width > 0 && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) > width {
			out = append(out, line)
			line, empty = hang, true
		}
		if !empty {
			line += " "
		}
		line += w
		empty = false
	}
	out = append(out, line)
	for _, l := range out {
		_, _ = fmt.Fprintln(u.Out, l)
	}
}

// PrintCommandAt prints a command on a line of its own at an indent, never wrapped or cut, so it copies
// cleanly even past the terminal's width. On a terminal it takes a color.
func (u *UI) PrintCommandAt(indent int, cmd string) {
	if u.Styled {
		cmd = styleCommand.Render(cmd)
	}
	_, _ = fmt.Fprintf(u.writer(), "%s%s\n", strings.Repeat(" ", indent), cmd)
}
