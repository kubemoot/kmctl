package install

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// contextCheckTimeout bounds the check of each context in the "where" menu.
var contextCheckTimeout = 3 * time.Second

// checkContext says what the install's own checks (Preflight, the same ones a pick runs) would say about a
// context: "" when it is usable, else the words for the menu. A check that does not finish in time reads
// "did not answer in 3 s"; a refused or failed connection reads "not reachable".
func (d *Deps) checkContext(ctx context.Context, name string) string {
	cctx, cancel := context.WithTimeout(ctx, contextCheckTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Preflight(cctx, name, nil)
		done <- err
	}()
	select {
	case err := <-done:
		return contextNote(err)
	case <-cctx.Done():
		return timedOutNote()
	}
}

// timedOutNote is the note for a context that gave no answer within the check's budget: "did not answer in 3 s".
func timedOutNote() string {
	d := contextCheckTimeout
	if d >= time.Second && d%time.Second == 0 {
		return fmt.Sprintf("did not answer in %d s", int(d/time.Second))
	}
	return "did not answer in " + d.String()
}

// contextNote turns a refusal into the menu's words.
func contextNote(err error) string {
	var short *MemoryShortfall
	var installed *installedError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return timedOutNote()
	case errors.Is(err, errArm64):
		return noteARM64
	case errors.Is(err, errUnreachable):
		return "not reachable"
	case errors.As(err, &installed) && installed.version != "":
		return "already has Kubemoot " + installed.version + "; kmctl does not install over it"
	case errors.Is(err, errAlreadyInstalled):
		return "already has Kubemoot"
	case errors.Is(err, errMissingFeatures):
		return "missing what the install needs"
	case errors.As(err, &short):
		return fmt.Sprintf("too little memory (%s free, %s needed)", gib(short.Reading.FreeMiB), gib(short.Needed))
	}
	return "could not be checked"
}

// checkContexts checks every context at once, behind a spinner, and returns the note of each that has one.
func (in *Installer) checkContexts(ctx context.Context, names []string) map[string]string {
	notes := map[string]string{}
	var mu sync.Mutex
	_ = in.UI.Work(ctx, "Checking your clusters", func(ctx context.Context) error {
		var wg sync.WaitGroup
		for _, n := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if note := in.D.checkContext(ctx, n); note != "" {
					mu.Lock()
					notes[n] = note
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return nil
	})
	return notes
}

// sortUsableFirst keeps the order of names but puts the ones with no note before the ones with one.
func sortUsableFirst(names []string, notes map[string]string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if notes[n] == "" {
			out = append(out, n)
		}
	}
	for _, n := range names {
		if notes[n] != "" {
			out = append(out, n)
		}
	}
	return out
}
