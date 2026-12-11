package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"github.com/charmbracelet/x/ansi"
)

// Measure is one reading of something whose progress can be measured: bytes downloaded, or a count of
// things ready ("3 of 5 pods ready").
type Measure struct {
	Done, Total int64
	Bytes       bool
	Noun        string // for a count: what is ready, "pods ready"
}

// The plain output prints a bar line when the percentage moved this far, or this long passed, so a CI log
// stays readable.
const (
	plainBarStep  = 10
	plainBarEvery = 15 * time.Second
	barWidth      = 10
)

// stepState is the step on screen: its counter, when it began, and the latest reading.
type stepState struct {
	mu          sync.Mutex
	n, total    int
	label       string
	start       time.Time
	reading     *Measure
	detail      string // the live detail of the wait: which pod it waits on, and why
	lastDetail  string // the detail last printed in plain mode
	priorDetail string // the one before it: a line that comes back after another is not printed again
	lastPct     int
	lastPrinted time.Time
	printed     bool
	soft        bool     // its failure does not stop the install
	notes       []string // notes made during the step, shown under its line
}

func (u *UI) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

// Step runs step n of total with its words: a spinner with the elapsed time on a terminal (and a bar when
// the step reports a measure), a start line and a done line otherwise. The step ends on its own state; the
// clock only shows how long it took.
func (u *UI) Step(ctx context.Context, n, total int, label string, run func(context.Context) error) error {
	st := &stepState{n: n, total: total, label: label, start: u.now(), lastPct: -plainBarStep}
	u.mu.Lock()
	st.soft, u.softNext = u.softNext, false
	u.mu.Unlock()
	u.mu.Lock()
	u.cur = st
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.cur = nil
		u.mu.Unlock()
	}()
	if total == 0 {
		return u.work(ctx, st, run)
	}
	if u.Plain {
		err := stoppedBy(ctx, run(ctx))
		if err != nil {
			u.stepFailed(st, err)
			return st.failure(err)
		}
		u.stepDone(st)
		return nil
	}
	return u.animateTrail(ctx, st, run)
}

// work runs a job that is not a numbered step (checking the clusters): a line, or a spinner on a terminal.
func (u *UI) work(ctx context.Context, st *stepState, run func(context.Context) error) error {
	if u.Plain {
		return run(ctx)
	}
	return u.animate(ctx, st, run)
}

// StepSoft is a step whose failure does not stop the install (the question put to the crew): the trail shows
// it failed, and goes on to its closer.
func (u *UI) StepSoft(ctx context.Context, n, total int, label string, run func(context.Context) error) error {
	u.softNext = true
	return u.Step(ctx, n, total, label, run)
}

// Work runs a quick job that is not one of the numbered steps (checking the clusters): a spinner on a
// terminal, a line otherwise.
func (u *UI) Work(ctx context.Context, label string, run func(context.Context) error) error {
	return u.Step(ctx, 0, 0, label, run)
}

// Detail puts a short live detail on the step in progress ("4 of 6 pods ready; waiting on the dashboard (missing
// Secret x)"); an empty text clears it. On a terminal it joins the step's words; in plain mode it is printed
// as a line only when it changes. A call outside a step is ignored.
func (u *UI) Detail(text string) {
	u.mu.Lock()
	st := u.cur
	u.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.detail = text
	if !u.Plain || text == "" || text == st.lastDetail || text == st.priorDetail {
		return
	}
	st.priorDetail, st.lastDetail = st.lastDetail, text
	u.printDetail(text)
}

// Report puts a reading on the step in progress; a call outside a step is ignored.
func (u *UI) Report(m Measure) {
	u.mu.Lock()
	st := u.cur
	u.mu.Unlock()
	if st == nil || m.Total <= 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.reading = &m
	if !u.Plain {
		return
	}
	pct := int(min(m.Done, m.Total) * 100 / m.Total)
	now := u.now()
	due := !st.printed || pct >= st.lastPct+plainBarStep || now.Sub(st.lastPrinted) >= plainBarEvery
	if pct >= 100 && st.lastPct >= 100 {
		due = false
	}
	if !due {
		return
	}
	st.printed, st.lastPct, st.lastPrinted = true, pct, now
	u.printDetail(barLine(m, now.Sub(st.start)))
}

// barLine is "[#####.....] 52% 1.1/2.1 GB 18 MB/s 0:42" for bytes, "[######....] 3 of 5 pods ready 0:42" for a count.
func barLine(m Measure, elapsed time.Duration) string {
	pct := float64(min(m.Done, m.Total)) / float64(m.Total)
	filled := int(pct * barWidth)
	bar := "[" + strings.Repeat("#", filled) + strings.Repeat(".", barWidth-filled) + "]"
	if !m.Bytes {
		return fmt.Sprintf("%s %d of %d %s %s", bar, m.Done, m.Total, m.Noun, clock(elapsed))
	}
	rate := ""
	if secs := elapsed.Seconds(); secs >= 1 {
		rate = " " + size(int64(float64(m.Done)/secs)) + "/s"
	}
	return fmt.Sprintf("%s %d%% %s/%s%s %s", bar, int(pct*100), size(m.Done), size(m.Total), rate, clock(elapsed))
}

// size is a byte count in the unit a person reads: 1.1 GB, 18 MB.
func size(b int64) string {
	const kb = 1000
	switch {
	case b >= kb*kb*kb:
		return fmt.Sprintf("%.1f GB", float64(b)/(kb*kb*kb))
	case b >= kb*kb:
		return fmt.Sprintf("%.0f MB", float64(b)/(kb*kb))
	case b >= kb:
		return fmt.Sprintf("%.0f kB", float64(b)/kb)
	}
	return fmt.Sprintf("%d B", b)
}

// clock is elapsed time as m:ss (h:mm:ss from an hour).
func clock(d time.Duration) string {
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s%3600/60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// animate redraws one line on a terminal: a spinner frame, the step's words and the elapsed time, and a
// bubbles progress bar when the step reports a measure. It is not used without a terminal.
func (u *UI) animate(ctx context.Context, st *stepState, run func(context.Context) error) error {
	out := u.writer()
	sp := spinner.Dot
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(sp.FPS)
		defer tick.Stop()
		for i := 0; ; i++ {
			_, _ = fmt.Fprint(out, "\r\x1b[K"+u.frame(st, sp.Frames[i%len(sp.Frames)], bar))
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	err := run(ctx)
	close(done)
	<-stopped
	// work that is not a numbered step leaves nothing behind: the result is reported in the section that follows
	_, _ = fmt.Fprint(out, "\r\x1b[K")
	return err
}

// Terminal fitting: the width kept when the terminal's is unknown, and the width below which the bar goes.
const (
	fallbackWidth = 80
	minBarWidth   = 50
)

// frame is one redraw of the progress line, fitted to the terminal's current width.
func (u *UI) frame(st *stepState, glyph string, bar progress.Model) string {
	st.mu.Lock()
	defer st.mu.Unlock()
	width := u.termWidth()
	if width <= 0 {
		width = fallbackWidth
	}
	return fitFrame(width, glyph, st, u.now().Sub(st.start), bar, u.glyphs().ellipsis)
}

// fitFrame builds the line in at most width-1 cells, so it never wraps (a wrapped line leaves a row behind on
// every redraw). In order of priority it keeps the glyph, "Step N of M", the elapsed time, the bar with its
// percent and size, and last the step's words, which are cut with an ellipsis. Under minBarWidth the bar goes
// and the percent stays.
func fitFrame(width int, glyph string, st *stepState, elapsed time.Duration, bar progress.Model, cut string) string {
	budget := width - 1
	head := glyph
	if st.total > 0 {
		head += fmt.Sprintf(" Step %d of %d", st.n, st.total)
	}
	head += "  " + clock(elapsed)
	var tails []string
	if m := st.reading; m != nil {
		tails = measureTails(*m, elapsed, bar, width)
	}
	tail := fitTail(head, tails, budget)
	line := head + tail
	extra := 1 // the space before the words; a step counter adds its colon
	if st.total > 0 {
		extra = 2
	}
	if room := budget - ansi.StringWidth(line) - extra; room >= 2 {
		if words := stepWords(st, room); words != "" {
			// the words go between the step counter and the clock: rebuild with them
			lead := glyph
			if st.total > 0 {
				lead += fmt.Sprintf(" Step %d of %d:", st.n, st.total)
			}
			line = lead + " " + ansi.Truncate(words, room, cut) + "  " + clock(elapsed) + tail
		}
	}
	return ansi.Truncate(line, budget, "")
}

// fitTail is the richest of the tails that fits after the head, or none.
func fitTail(head string, tails []string, budget int) string {
	for _, t := range tails {
		if ansi.StringWidth(head+t) <= budget {
			return t
		}
	}
	return ""
}

// stepWords are the step's words with the live detail after them; when both do not fit in room, the detail,
// which is the telling part, stays alone.
func stepWords(st *stepState, room int) string {
	if st.detail == "" {
		return st.label
	}
	if both := st.label + " - " + st.detail; ansi.StringWidth(both) <= room {
		return both
	}
	return st.detail
}

// measureTails are the ways to show a reading, richest first: the bar with its detail, the bar with the
// percent, the percent alone. A narrow terminal gets only the last.
func measureTails(m Measure, elapsed time.Duration, bar progress.Model, width int) []string {
	frac := float64(min(m.Done, m.Total)) / float64(m.Total)
	short := fmt.Sprintf("%d%%", int(frac*100))
	if !m.Bytes {
		short = fmt.Sprintf("%d of %d", m.Done, m.Total)
	}
	if width < minBarWidth {
		return []string{"  " + short}
	}
	b := bar.ViewAs(frac)
	return []string{"  " + b + " " + barDetail(m, elapsed), "  " + b + " " + short, "  " + short}
}

// barDetail is the words after the bar: "52% 1.1/2.1 GB 18 MB/s" or "3 of 5 pods ready".
func barDetail(m Measure, elapsed time.Duration) string {
	line := barLine(m, elapsed)
	_, after, _ := strings.Cut(line, "] ")
	return strings.TrimSuffix(after, " "+clock(elapsed))
}

// failure is the error a failed step returns: the underlying one, marked as already shown by the trail.
func (st *stepState) failure(err error) error {
	if st.soft {
		return err
	}
	return &StepError{N: st.n, Total: st.total, Label: st.label, Err: err}
}

// stoppedBy marks a step's error as a stop by a signal when the install's context was cancelled: whatever the
// interrupted command reported ("signal: killed"), the cause is the person's.
func stoppedBy(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return errors.Join(ErrStopped, err)
	}
	return err
}
