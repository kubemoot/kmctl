//go:build !windows

package cmd

import (
	"os"
	"syscall"
)

// interruptSignals are the signals that stop a run where it is.
var interruptSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}
