package install

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The trail is the "Installing" section: an opener, a line for each step with its time in one right-aligned
// column, the live detail of a running step on the line under it, and a closer. Every line is indented two spaces.
//
//	  ┌  Kubemoot 0.98.0 into kind-kubemoot
//	  │
//	  ◇  Preparing the cluster                                         0:42
//	  ◒  Installing Kubemoot                                           1:12
//	  │  starting Kubemoot (3 of 5 ready)
//	  │
//	  └  Installed in 4:18

// spinEvery is the time of one frame of the running mark.
const spinEvery = 80 * time.Millisecond

// lineFmt is one indented trail line: a glyph and its text.
const lineFmt = "  %s  %s\n"

// trailGlyphs are the marks of the trail: Unicode, or ASCII for a console that cannot show them.
type trailGlyphs struct {
	open, bar, done, failed, closer string
	spin                            []string
	ellipsis                        string // what marks a cut text: "…", or "..." where the console cannot draw it
}

var (
	unicodeTrail = trailGlyphs{"┌", "│", "◇", "▲", "└", []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}, "…"}
	asciiTrail   = trailGlyphs{"+", "|", "o", "x", "+", []string{"|", "/", "-", "\\"}, "..."}
)

// glyphs are the marks to draw with.
func (u *UI) glyphs() trailGlyphs {
	if u.ASCII {
		return asciiTrail
	}
	return unicodeTrail
}

// spinFrames are the frames of the running mark: they cycle in color, and stay one mark otherwise.
func (u *UI) spinFrames() []string {
	if g := u.glyphs(); u.Styled {
		return g.spin
	}
	return g0(u.glyphs())
}

func g0(g trailGlyphs) []string { return g.spin[:1] }

// rowEnd is the column the times end at: the width of the terminal, up to 100 (80 without a terminal), less two.
func (u *UI) rowEnd() int {
	width := ruleDefault
	if w := u.termWidth(); w > 0 {
		width = min(w, ruleMax)
	}
	return width - 2
}

// trailLine is "  <mark>  text" with the time ending at the row's end; a text too long for the room is cut.
func (u *UI) trailLine(mark, text, elapsed string) string {
	lead := "  " + mark + "  "
	room := u.rowEnd() - ansi.StringWidth(lead) - ansi.StringWidth(elapsed) - 2
	text = ansi.Truncate(text, max(room, 1), u.glyphs().ellipsis)
	gap := u.rowEnd() - ansi.StringWidth(lead+text) - ansi.StringWidth(elapsed)
	return lead + text + strings.Repeat(" ", max(gap, 2)) + elapsed
}

// color paints a mark in color mode.
func (u *UI) color(code, s string) string {
	if !u.Styled {
		return s
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(code)).Render(s)
}

// TrailOpen starts the trail: a blank line, the opener with what is being installed, and a bar line.
func (u *UI) TrailOpen(text string) {
	g := u.glyphs()
	_, _ = fmt.Fprintf(u.writer(), "  %s  %s\n  %s\n", u.color("63", g.open), text, u.color("63", g.bar))
}

// TrailClose ends the trail: a bar line, and the closer with the total time.
func (u *UI) TrailClose(total time.Duration) {
	g := u.glyphs()
	_, _ = fmt.Fprintf(u.writer(), "  %s\n  %s  %s in %s\n", u.color("63", g.bar), u.color("63", g.closer), u.doneWord(), clock(total))
}

// stepDone prints the line of a finished step.
func (u *UI) stepDone(st *stepState) {
	_, _ = fmt.Fprintln(u.writer(), u.trailLine(u.color("2", u.glyphs().done), st.label, clock(u.now().Sub(st.start))))
	u.printNotes(st)
}

// stepFailed prints the line of a failed step, the cause and what to do under it on bar lines, and the closer
// that says where the install stopped.
func (u *UI) stepFailed(st *stepState, err error) {
	g := u.glyphs()
	out := u.writer()
	_, _ = fmt.Fprintln(out, u.trailLine(u.color("1", g.failed), st.label, clock(u.now().Sub(st.start))))
	u.printNotes(st)
	lead := "  " + u.color("63", g.bar) + "  "
	u.printBarParagraphs(lead, u.failureWords(err, st.label))
	if st.soft {
		return
	}
	_, _ = fmt.Fprintf(out, "  %s\n  %s  %s at step %d of %d (%s)\n", u.color("63", g.bar), u.color("63", g.closer), u.stopWord(), st.n, st.total, st.label)
}

// wrapText breaks text into lines of at most width cells on word boundaries; a longer word stays whole.
func wrapText(text string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(text) {
		if line != "" && ansi.StringWidth(line)+1+ansi.StringWidth(w) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(lines, line)
}

// printDetail prints a line of the live detail of a step on the bar line, in plain mode.
func (u *UI) printDetail(text string) {
	_, _ = fmt.Fprintf(u.writer(), lineFmt, u.color("63", u.glyphs().bar), text)
}

// trailFrame is the two lines drawn while a step runs: the step with its time, and under it the bar of a
// measure or the live detail.
func (u *UI) trailFrame(st *stepState, glyph string, bar progress.Model) (line, under string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	elapsed := u.now().Sub(st.start)
	line = u.trailLine(u.color("63", glyph), st.label, clock(elapsed))
	under = "  " + u.color("63", u.glyphs().bar)
	switch {
	case st.reading != nil:
		width := max(u.rowEnd(), 20)
		if tails := measureTails(*st.reading, elapsed, bar, width); len(tails) > 0 {
			under += " " + strings.TrimLeft(fitTail("", tails, width-4), " ")
		}
	case st.detail != "":
		under += "  " + ansi.Truncate(st.detail, max(u.rowEnd()-5, 10), u.glyphs().ellipsis)
	}
	return line, under
}

// animateTrail redraws the two lines of a running step on a terminal, and leaves the step's own line when it ends.
func (u *UI) animateTrail(ctx context.Context, st *stepState, run func(context.Context) error) error {
	out := u.writer()
	frames := u.spinFrames()
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(spinEvery)
		defer tick.Stop()
		for i := 0; ; i++ {
			line, under := u.trailFrame(st, frames[i%len(frames)], bar)
			_, _ = fmt.Fprint(out, "\r\x1b[K"+line+"\n\x1b[K"+under+"\x1b[1A\r")
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	err := stoppedBy(ctx, run(ctx))
	close(done)
	<-stopped
	_, _ = fmt.Fprint(out, "\r\x1b[K")
	if err != nil {
		u.stepFailed(st, err)
		_, _ = fmt.Fprint(out, "\x1b[K")
		return st.failure(err)
	}
	_, _ = fmt.Fprintln(out, u.trailLine(u.color("2", u.glyphs().done), st.label, clock(u.now().Sub(st.start))))
	u.printNotes(st)
	_, _ = fmt.Fprint(out, "\x1b[K")
	return nil
}

// CheckLine is a line of the "Checking this machine" trail: a result, or a detail that hangs under the line above.
type CheckLine struct {
	Text   string
	Detail bool
}

// TrailChecks prints the section that says what was found before the plan: the opener, one line for each
// check (details on bar lines under it), and the closer.
func (u *UI) TrailChecks(title, opener, closer string, lines []CheckLine) {
	g := u.glyphs()
	out := u.writer()
	u.heading(title)
	_, _ = fmt.Fprintf(out, "  %s  %s\n  %s\n", u.color("63", g.open), opener, u.color("63", g.bar))
	for _, l := range lines {
		if l.Detail {
			_, _ = fmt.Fprintf(out, lineFmt, u.color("63", g.bar), l.Text)
			continue
		}
		_, _ = fmt.Fprintf(out, lineFmt, u.color("2", g.done), l.Text)
	}
	_, _ = fmt.Fprintf(out, "  %s\n  %s  %s\n", u.color("63", g.bar), u.color("63", g.closer), closer)
}

// Words sets what the trail's closer says: "Installed" and "Install stopped" by default.
func (u *UI) Words(done, stopped string) { u.done, u.stopped = done, stopped }

func (u *UI) doneWord() string {
	if u.done == "" {
		return "Installed"
	}
	return u.done
}

func (u *UI) stopWord() string {
	if u.stopped == "" {
		return "Install stopped"
	}
	return u.stopped
}

// Note puts a note on the step in progress: it shows on a bar line under the step's own line, never loose between
// steps. A call outside a step is ignored.
func (u *UI) Note(text string) {
	u.mu.Lock()
	st := u.cur
	u.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.notes = append(st.notes, text)
	st.mu.Unlock()
}

// printNotes shows the notes of a step on bar lines, wrapped, under its line.
func (u *UI) printNotes(st *stepState) {
	st.mu.Lock()
	notes := st.notes
	st.mu.Unlock()
	lead := "  " + u.color("63", u.glyphs().bar) + "  "
	for _, n := range notes {
		u.printBarParagraphs(lead, n)
	}
}

// trailWrap is the width of the words on a bar line; with no terminal width the lines are not wrapped.
func (u *UI) trailWrap() int {
	if w := u.textWidth(); w > 0 {
		return max(w-5, 20)
	}
	return 1 << 20
}

// printBarParagraphs prints text on bar lines: each paragraph (a line of the text) wrapped, except one that starts
// with two spaces, which is a command and stays whole so it copies cleanly.
func (u *UI) printBarParagraphs(lead, text string) {
	for _, para := range strings.Split(text, "\n") {
		if strings.HasPrefix(para, "  ") {
			_, _ = fmt.Fprintln(u.writer(), lead+para)
			continue
		}
		for _, l := range wrapText(para, u.trailWrap()) {
			_, _ = fmt.Fprintln(u.writer(), lead+l)
		}
	}
}
