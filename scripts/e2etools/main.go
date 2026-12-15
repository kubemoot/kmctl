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
	"os"
	"path/filepath"

	"github.com/kubemoot/kmctl/internal/toolcache"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: e2etools DIR")
		os.Exit(64)
	}
	if err := link(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "e2etools:", err)
		os.Exit(1)
	}
}

func link(ctx context.Context, dir string) error {
	cache, err := toolcache.New()
	if err != nil {
		return err
	}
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
