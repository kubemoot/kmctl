// Package selfcmd names the program in the commands it prints: "kubectl kmoot" when the shell finds the plugin
// binary on the PATH, else the path it was run from, so a printed command works as printed on this machine.
package selfcmd

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

const (
	// binary is the file kubectl finds on the PATH as the plugin.
	binary = "kubectl-kmoot"
	// Program is how a printed command starts when the plugin is on the PATH.
	Program = "kubectl kmoot"
)

// Override is the name Name returns when it is set; a test sets it so its output does not depend on the machine.
var Override string

var (
	once   sync.Once
	cached string
)

// Resolve is "kubectl kmoot" when look finds the plugin binary, else the path executable gives, else "kubectl kmoot". A path with spaces is quoted
// for the shell of goos: PowerShell takes `& 'path'` (a bare quoted string is only text there), a POSIX shell the
// single-quoted path, which expands nothing.
func Resolve(goos string, look func(string) (string, error), executable func() (string, error)) string {
	if _, err := look(binary); err == nil {
		return Program
	}
	path, err := executable()
	if err != nil || path == "" {
		return Program
	}
	if !strings.ContainsAny(path, " \t") {
		return path
	}
	if goos == osWindows {
		return "& " + Quote(path, goos)
	}
	return Quote(path, goos)
}

const osWindows = "windows"

// Name is how a printed command starts.
func Name() string {
	if Override != "" {
		return Override
	}
	once.Do(func() { cached = Resolve(runtime.GOOS, exec.LookPath, os.Executable) })
	return cached
}

// commandRe finds "kubectl kmoot" followed by a subcommand: a command in a hint, not the program named in prose.
var commandRe = regexp.MustCompile(`\bkubectl kmoot (apply|agent|conversation|crew|dashboard|delete|fitness|install|login|logout|memory|model|moot|status|uninstall|version)\b`)

// Rewrite names kmoot by Name in every command a text prints.
func Rewrite(text string) string {
	name := Name()
	if name == Program {
		return text
	}
	return commandRe.ReplaceAllStringFunc(text, func(m string) string { return name + m[len(Program):] })
}

// Quote wraps text in single quotes, which neither a POSIX shell nor PowerShell reads into: a single quote inside
// is written '\” for POSIX and ” for PowerShell (goos "windows"). Every printed command that carries a
// question uses it.
func Quote(text, goos string) string {
	inner := "'\\''"
	if goos == osWindows {
		inner = "''"
	}
	return "'" + strings.ReplaceAll(text, "'", inner) + "'"
}

// plainArg is the text a shell takes as one word as written: letters, digits and a few marks. A backslash counts
// only for Windows, where it separates the parts of a path.
var plainArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// Arg is text as one argument of a printed command: as written when a shell needs no quoting for it, else
// quoted by Quote. A path with spaces, such as C:\Users\Jane Doe\model.yaml, stays one word.
func Arg(text, goos string) string {
	if goos == osWindows {
		text2 := strings.ReplaceAll(text, `\`, "/")
		if plainArg.MatchString(text2) {
			return text
		}
	} else if plainArg.MatchString(text) {
		return text
	}
	return Quote(text, goos)
}
