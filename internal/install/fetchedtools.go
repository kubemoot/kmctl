package install

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/kubemoot/kmoot/internal/toolcache"
)

// helm and kind are never looked up on PATH. kmoot runs its own pinned, checksum-checked copies from its cache
// (fetched the first time a command runs them), or the program the person names in KUBEMOOT_HELM or KUBEMOOT_KIND,
// used as given.

// errDryRunFetch is what a dry run gets in place of a pinned program: it fetches and runs nothing.
var errDryRunFetch = errors.New("a dry run fetches nothing")

// pinnedTool is a tool kmoot fetches itself.
func pinnedTool(tool string) bool { return tool == toolHelm || tool == toolKind }

// haveTool is Deps.Have for the real machine: helm and kind are present wherever kmoot pins them or the person
// names their own; everything else must be on PATH.
func haveTool(tool string) bool {
	if pinnedTool(tool) {
		return toolcache.Override(tool) != "" || toolcache.Pinned(tool, runtime.GOOS, runtime.GOARCH)
	}
	_, err := exec.LookPath(tool)
	return err == nil
}

// toolResolver makes the program path for helm and kind (fetching on first use) and leaves other names alone. note
// says a fetch is starting, through the install's screen.
func toolResolver(note func(string)) func(context.Context, string) (string, error) {
	cache, cacheErr := toolcache.New()
	if cache != nil {
		cache.Note = note
	}
	return resolverFor(cache, cacheErr)
}

// resolverFor is the resolver of one cache (the cache is nil when it could not be made, with the reason in cacheErr).
func resolverFor(cache *toolcache.Cache, cacheErr error) func(context.Context, string) (string, error) {
	return func(ctx context.Context, tool string) (string, error) {
		if !pinnedTool(tool) {
			return tool, nil
		}
		if own := toolcache.Override(tool); own != "" {
			return own, nil
		}
		if cacheErr != nil {
			return "", cacheErr
		}
		return cache.Path(ctx, tool)
	}
}

// dryRunRunner runs everything but the pinned helm and kind, which a dry run does not fetch. A program the person
// named with the environment variable is their own and runs.
type dryRunRunner struct{ Runner }

// Run implements Runner.
func (d dryRunRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	if pinnedTool(name) && toolcache.Override(name) == "" {
		return "", errDryRunFetch
	}
	return d.Runner.Run(ctx, stdin, name, args...)
}

// WithKubeconfig implements Runner.
func (d dryRunRunner) WithKubeconfig(path string) Runner {
	return dryRunRunner{d.Runner.WithKubeconfig(path)}
}

// toolUse says which program runs for tool: the pinned release, or the program the person named.
func toolUse(tool string) string {
	if own := toolcache.Override(tool); own != "" {
		return fmt.Sprintf("%s (%s, used as given)", own, toolcache.EnvName(tool))
	}
	return toolcache.Version(tool) + " (pinned)"
}

// toolsRow is the plan's Tools row: the helm that runs, and the kind when a new cluster is made.
func (in *Installer) toolsRow(newKind bool) string {
	tools := []string{toolHelm}
	if newKind {
		tools = append(tools, toolKind)
	}
	parts := make([]string, len(tools))
	pinned := false
	for i, tool := range tools {
		parts[i] = tool + " " + toolUse(tool)
		pinned = pinned || toolcache.Override(tool) == ""
	}
	text := strings.Join(parts, ", ")
	switch {
	case pinned && in.O.DryRun:
		text += "; a dry run fetches nothing, a real install fetches the pinned ones into kmoot's cache on first use"
	case pinned:
		text += "; fetched into kmoot's cache on first use"
	}
	return text
}

// recordTools records which helm and kind an install ran, so the record says what built it.
func (r *run) recordTools() error {
	tools := []struct{ key, tool string }{{keyToolHelm, toolHelm}}
	if r.target.New {
		tools = append(tools, struct{ key, tool string }{keyToolKind, toolKind})
	}
	for _, t := range tools {
		if err := r.rec.Add(t.key, toolUse(t.tool)); err != nil {
			return err
		}
	}
	return nil
}

// toolOverrides refuses an override that is not a program file, before anything changes.
func toolOverrides() error {
	for _, tool := range []string{toolHelm, toolKind} {
		if err := toolcache.CheckOverride(tool); err != nil {
			return stop(err.Error()+". Nothing was changed.", "Point "+toolcache.EnvName(tool)+" at the program, or unset it to use the "+tool+" kmoot pins.")
		}
	}
	return nil
}

// kindUnsupported refuses a new kind cluster where kmoot has no kind to fetch and none was named.
func kindUnsupported(d *Deps) error {
	if d.Have(toolKind) {
		return nil
	}
	err := &toolcache.UnsupportedError{Tool: toolKind, GOOS: d.GOOS, GOARCH: d.GOARCH}
	return stop("A new kind cluster needs kind. Nothing was changed.", err.Error()+".")
}
