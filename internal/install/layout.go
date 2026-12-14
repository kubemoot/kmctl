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
	styleRule    = lipgloss.NewStyle().Foreground(lipgloss.Color("63"))
	styleCommand = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleWarn    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
)

// Row is one label and value of a section. A value of several lines ("\n") lines up under its first.
type Row struct{ Label, Value string }

// warnMark starts a row value that is a warning: it is printed in the warning color on a terminal.
const warnMark = "\x01"

// A section's rule is the terminal's width less one (so a full line does not wrap by itself), up to 100
// columns; 80 when the output is not a terminal.
const (
	ruleDefault = 80
	ruleMax     = 100
)

// heading prints a blank line and then the section's rule: "── Title " and a line to the width, in the accent
// color on a terminal. The same characters are used in plain mode.
func (u *UI) heading(text string) {
	_, _ = fmt.Fprintf(u.writer(), "\n%s\n\n", u.rule(text))
}

// rule is the titled line of a section.
func (u *UI) rule(title string) string {
	line := u.plainRule(title)
	if u.Styled {
		line = styleRule.Render(line)
	}
	return line
}

// plainRule is the rule without color: its length in runes is its width on the screen.
func (u *UI) plainRule(title string) string {
	dash := u.dash()
	width := ruleDefault
	if w := u.termWidth(); w > 0 {
		width = min(w-1, ruleMax)
	}
	line := strings.Repeat(dash, 2) + " " + title + " "
	return line + strings.Repeat(dash, max(3, width-utf8.RuneCountInString(line)))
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

// answered prints one answered question as a row of the choices section; the labels share one column so the rows
// line up whichever of them appear.
func (u *UI) answered(r Row) {
	const column = 14
	lead := strings.Repeat(" ", sectionIndent) + r.Label + strings.Repeat(" ", column-utf8.RuneCountInString(r.Label))
	u.printWrapped(lead, strings.Repeat(" ", sectionIndent+column), r.Value)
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
		value, warn := strings.CutPrefix(r.Value, warnMark)
		var style *lipgloss.Style
		if warn {
			style = &styleWarn
		}
		for i, line := range strings.Split(value, "\n") {
			lead := strings.Repeat(" ", sectionIndent+column)
			if i == 0 {
				lead = strings.Repeat(" ", sectionIndent) + label
			}
			u.printStyled(lead, strings.Repeat(" ", sectionIndent+column), line, style)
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
func (u *UI) printWrapped(lead, hang, text string) { u.printStyled(lead, hang, text, nil) }

// printStyled is printWrapped with each line painted by style (nil for none) on a terminal in color.
func (u *UI) printStyled(lead, hang, text string, style *lipgloss.Style) {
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
		if style != nil && u.Styled {
			l = style.Render(l)
		}
		_, _ = fmt.Fprintln(u.writer(), l)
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

// blank prints the one blank line that sets a group apart from the one before it.
func (u *UI) blank() { _, _ = fmt.Fprintln(u.Out) }

// Title prints the first rule of the install, "── Title ───── right ──", with right (the kubectl kmoot version) at its end, and
// the one-line summary under it.
func (u *UI) Title(title, right, summary string) {
	line := u.plainRule(title)
	if right != "" {
		tail := " " + right + " " + strings.Repeat(u.dash(), 2)
		keep := max(utf8.RuneCountInString(line)-utf8.RuneCountInString(tail), utf8.RuneCountInString(title)+5)
		runes := []rune(line)
		if keep < len(runes) {
			runes = runes[:keep]
		}
		line = string(runes) + tail
	}
	if u.Styled {
		line = styleRule.Render(line)
	}
	_, _ = fmt.Fprintf(u.writer(), "\n%s\n\n", line)
	u.Text(sectionIndent, summary)
}

// dash is the character of a rule.
func (u *UI) dash() string {
	if u.ASCII {
		return "-"
	}
	return "\u2500"
}

// StepText prints the sentence of a numbered next step, its continuation lines under the words.
func (u *UI) StepText(text string) {
	u.printWrapped("  ", strings.Repeat(" ", stepBody), text)
}

// NextStep prints, after a blank line (but the first, which follows the section's own), a numbered sentence and its
// command, indented under it.
func (u *UI) NextStep(n int, sentence, command string) {
	if n > 1 {
		u.blank()
	}
	u.StepText(fmt.Sprintf("%d. %s", n, sentence))
	u.PrintCommandAt(stepIndent, command)
}
