// Command e2etools makes the pinned helm and kind of kmoot available to the end-to-end test as plain
// programs in one directory: it asks kmoot's own tool cache for them (fetching, checking the pinned sha256),
// and links each into DIR. The end-to-end test then runs with the runner's own helm and kind off PATH, so
// everything it runs is the copy kmoot pins for the machine's architecture.
//
// Usage: go run ./scripts/e2etools DIR
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kubemoot/kmoot/internal/toolcache"
)

func main() {
	if code := run(context.Background(), os.Args[1:], toolcache.New, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// run is main with its inputs: the arguments, the way to make the cache and where messages go. It returns the exit code.
func run(ctx context.Context, args []string, newCache func() (*toolcache.Cache, error), stderr io.Writer) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "usage: e2etools DIR")
		return 64
	}
	cache, err := newCache()
	if err == nil {
		err = link(ctx, cache, args[0])
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "e2etools:", err)
		return 1
	}
	return 0
}

// link fetches helm and kind through cache and links each into dir.
func link(ctx context.Context, cache *toolcache.Cache, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, tool := range []string{toolcache.Helm, toolcache.Kind} {
		path, err := cache.Path(ctx, tool)
		if err != nil {
			return err
		}
		dest := filepath.Join(dir, tool)
		_ = os.Remove(dest)
		if err := os.Symlink(path, dest); err != nil {
			return err
		}
		fmt.Printf("%s %s -> %s\n", tool, toolcache.Version(tool), path)
	}
	return nil
}
