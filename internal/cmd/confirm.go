package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// confirmChange asks before a command does something that cannot be undone, unless
// the command was given --yes. The question goes to stderr and the answer is read
// from stdin, so output piped from the command stays clean. Anything but y or yes,
// including no input at all, is "Cancelled.": nothing is changed and the exit code is 0. With no
// terminal to answer (a script, a pipe, CI) it does not ask: without --yes it is a usage error.
func confirmChange(cmd *cobra.Command, yes bool, question string) error {
	if yes {
		return nil
	}
	if !canPrompt(cmd, false) {
		return usageError{fmt.Errorf("%s needs a confirmation and there is no terminal to ask on: pass --yes to proceed", question)}
	}
	if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "%s [y/N]: ", question); err != nil {
		return err
	}
	line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if !echoesAnswer(cmd.InOrStdin()) {
		// A terminal echoes the Enter that ends the answer; piped input does not, so end the line.
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return errCancelled
}

// addDryRunFlag registers --dry-run, which every command that changes state has.
func addDryRunFlag(cmd *cobra.Command, dryRun *bool) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "Show what would change and change nothing")
}

// addYesFlag registers --yes, which skips the confirmation of a destructive command.
func addYesFlag(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "Do not ask for confirmation")
}

// echoesAnswer reports whether in is a terminal, which shows the person's own Enter.
func echoesAnswer(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
