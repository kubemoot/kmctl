//go:build windows

package cmd

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableVirtualTerminal turns on ANSI escape processing for the console behind f, which colour and the menus need.
// It is false for a console that does not support it (an old conhost); the install then uses plain prompts.
func enableVirtualTerminal(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return false
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return true
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}

// consoleUTF8 is true when the console's output code page is UTF-8 (65001), so the box-drawing line of a
// section rule renders; with another code page the rule falls back to hyphens.
func consoleUTF8() bool {
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleOutputCP")
	cp, _, _ := proc.Call()
	return cp == 65001
}
