//go:build windows

package cmd

import "os"

// interruptSignals are the signals that stop a run where it is (Ctrl-C is the portable one on Windows).
var interruptSignals = []os.Signal{os.Interrupt}
