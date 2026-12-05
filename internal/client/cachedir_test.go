package client

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultCacheDir(t *testing.T) {
	home := func() (string, error) { return "/home/u", nil }
	noHome := func() (string, error) { return "", errors.New("no home") }
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, tc := range []struct {
		name string
		env  map[string]string
		home func() (string, error)
		want string
	}{
		{"XDG_CACHE_HOME is followed", map[string]string{"XDG_CACHE_HOME": "/x/cache"}, home, "/x/cache/kmctl"},
		{"KUBECACHEDIR wins over XDG", map[string]string{"KUBECACHEDIR": "/k", "XDG_CACHE_HOME": "/x/cache"}, home, "/k"},
		{"a relative XDG_CACHE_HOME is ignored, as the spec says", map[string]string{"XDG_CACHE_HOME": "cache"}, home, "/home/u/.kube/cache"},
		{"nothing set falls back to ~/.kube/cache", nil, home, "/home/u/.kube/cache"},
		{"no home leaves client-go's default", nil, noHome, ""},
		{"an empty home leaves client-go's default", nil, func() (string, error) { return "", nil }, ""},
	} {
		if got := DefaultCacheDir(env(tc.env), tc.home); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNewFactory_CacheDirFollowsXDG(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("KUBECACHEDIR", "")
	t.Setenv("XDG_CACHE_HOME", xdg)
	f := NewFactory()
	if f.ConfigFlags.CacheDir == nil || *f.ConfigFlags.CacheDir != filepath.Join(xdg, "kmctl") {
		t.Errorf("cache dir = %v, want %s", f.ConfigFlags.CacheDir, filepath.Join(xdg, "kmctl"))
	}
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "/h")
	if got := *NewFactory().ConfigFlags.CacheDir; got != filepath.Join("/h", ".kube", "cache") && os.Getenv("HOME") == "/h" {
		t.Errorf("fallback = %q", got)
	}
}
