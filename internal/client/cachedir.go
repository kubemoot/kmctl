package client

import (
	"os"
	"path/filepath"
)

// DefaultCacheDir is where kmoot keeps the discovery and HTTP caches when --cache-dir is not given:
// KUBECACHEDIR when set (as kubectl honors it), else kmoot's folder under XDG_CACHE_HOME when that
// is set, else ~/.kube/cache, where kubectl keeps its own. It returns "" when none can be named,
// which leaves client-go's own default.
func DefaultCacheDir(getenv func(string) string, home func() (string, error)) string {
	if dir := getenv("KUBECACHEDIR"); dir != "" {
		return dir
	}
	if xdg := getenv("XDG_CACHE_HOME"); xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "kmoot")
	}
	h, err := home()
	if err != nil || h == "" {
		return ""
	}
	return filepath.Join(h, ".kube", "cache")
}

// defaultCacheDir is DefaultCacheDir for this process.
func defaultCacheDir() string { return DefaultCacheDir(os.Getenv, os.UserHomeDir) }
