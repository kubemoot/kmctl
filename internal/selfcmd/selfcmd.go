// Package selfcmd names kmctl in the commands kmctl prints: "kmctl" when the shell finds it on the PATH,
// else the path it was run from, so a printed command works as printed on this machine.
package selfcmd

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

// program is what kmctl is called.
const program = "kmctl"

// Override is the name Name returns when it is set; a test sets it so its output does not depend on the machine.
var Override string

var (
	once   sync.Once
	cached string
)

// Resolve is "kmctl" when look finds it, else the path executable gives (quoted when it has spaces), else "kmctl".
func Resolve(look func(string) (string, error), executable func() (string, error)) string {
	if _, err := look(program); err == nil {
		return program
	}
	path, err := executable()
	if err != nil || path == "" {
		return program
	}
	if strings.ContainsAny(path, " \t") {
		return `"` + path + `"`
	}
	return path
}

// Name is how a printed command starts.
func Name() string {
	if Override != "" {
		return Override
	}
	once.Do(func() { cached = Resolve(exec.LookPath, os.Executable) })
	return cached
}

// commandRe finds "kmctl" followed by a subcommand: a command in a hint, not the program named in prose.
var commandRe = regexp.MustCompile(`\bkmctl (apply|agent|conversation|crew|dashboard|delete|fitness|install|login|logout|memory|model|moot|status|uninstall|version)\b`)

// Rewrite names kmctl by Name in every command a text prints.
func Rewrite(text string) string {
	name := Name()
	if name == program {
		return text
	}
	return commandRe.ReplaceAllStringFunc(text, func(m string) string { return name + m[len("kmctl"):] })
}

// Quote wraps text in single quotes, which neither a POSIX shell nor PowerShell reads into: a single quote inside
// is written '\” for POSIX and ” for PowerShell (goos "windows"). Every printed command that carries a
// question uses it.
func Quote(text, goos string) string {
	inner := "'\\''"
	if goos == "windows" {
		inner = "''"
	}
	return "'" + strings.ReplaceAll(text, "'", inner) + "'"
}
