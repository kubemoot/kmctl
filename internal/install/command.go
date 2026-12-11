package install

import "github.com/kubemoot/kmctl/internal/selfcmd"

// Self is the command name the printed commands start with.
func (d *Deps) Self() string {
	if d.Command != nil {
		return d.Command()
	}
	return selfcmd.Name()
}
