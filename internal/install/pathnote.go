package install

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/kubemoot/kmctl/internal/toolcache"
)

// A helm or kind on PATH is mentioned, never run: kmoot looks for the file only to tell the person that its own
// pinned copy is the one in use, and how to use theirs instead.

// onPath is Deps.OnPath for the real machine: a regular file named tool in a PATH directory. It reads the directory
// entries and runs nothing.
func onPath(tool string) bool {
	names := []string{tool}
	if runtime.GOOS == "windows" {
		names = append(names, tool+".exe")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		for _, name := range names {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
				return true
			}
		}
	}
	return false
}

// pathNote is the one line said for a pinned tool the person also has on PATH. It names no version for their copy,
// which kmoot does not run to ask.
func pathNote(tool string) string {
	return "Using the pinned " + tool + " " + toolcache.Version(tool) + "; a " + tool + " is on your PATH (set " +
		toolcache.EnvName(tool) + " to use it)."
}

// notePathTools keeps, for the plan, a line for each pinned tool the install uses that is also on PATH. A tool the
// person named in its environment variable gets none: they chose their own.
func (in *Installer) notePathTools(newKind bool) {
	if in.D.OnPath == nil || in.D.Notice == nil {
		return
	}
	tools := []string{toolHelm}
	if newKind {
		tools = append(tools, toolKind)
	}
	for _, tool := range tools {
		if toolcache.Override(tool) == "" && in.D.OnPath(tool) {
			in.D.Notice("On PATH", pathNote(tool))
		}
	}
}
