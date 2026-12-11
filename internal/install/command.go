package install

import (
	"os"
	"os/exec"

	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// commandName is how a printed command starts: "kmctl" when the shell finds it on the PATH, else the path
// kmctl was run from (quoted when it has spaces), so the command works as printed on this machine.
func commandName(look func(string) (string, error), executable func() (string, error)) string {
	return selfcmd.Resolve(look, executable)
}

// Self is the command name the printed commands start with.
func (d *Deps) Self() string {
	if d.Command != nil {
		return d.Command()
	}
	return commandName(exec.LookPath, os.Executable)
}
