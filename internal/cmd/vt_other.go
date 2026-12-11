//go:build !windows

package cmd

import "os"

// enableVirtualTerminal is always true: Unix terminals take ANSI escapes.
func enableVirtualTerminal(*os.File) bool { return true }

// consoleUTF8 is always true: Unix terminals take UTF-8.
func consoleUTF8() bool { return true }
