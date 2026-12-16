package toolcache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/gofrs/flock"
)

// entryOf is the cache entry directory and program path of helm in c.
func entryOf(c *Cache) (entry, dest string) {
	entry = filepath.Join(c.Dir, Helm, oldVersion)
	return entry, filepath.Join(entry, Helm)
}

// holder takes the entry's lock the way another process would, and releases it at the end of the test.
func holder(t *testing.T, c *Cache) *flock.Flock {
	t.Helper()
	entry, _ := entryOf(c)
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	fl := flock.New(entry + lockSuffix)
	if err := fl.Lock(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fl.Close() })
	return fl
}

func lockCache(t *testing.T) (*Cache, *atomic.Int32, Source) {
	t.Helper()
	archive := tgzOf(t, archiveName)
	var hits atomic.Int32
	srv := serve(t, archive, &hits)
	src := helmSrc(srv.URL, archive)
	return newCache(t, srv, src), &hits, src
}

func TestLockCancelledWhileHeldLeavesLockUsable(t *testing.T) {
	c, _, _ := lockCache(t)
	_, dest := entryOf(c)
	other := holder(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.lock(ctx, Helm, dest); !errors.Is(err, context.Canceled) {
		t.Fatalf("want the cancelled error, got %v", err)
	}
	_ = other.Unlock()
	unlock, err := c.lock(context.Background(), Helm, dest)
	if err != nil {
		t.Fatalf("the lock file must stay usable: %v", err)
	}
	unlock()
}

func TestLockUnwritableParentFails(t *testing.T) {
	c, _, _ := lockCache(t)
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.Dir = file
	_, dest := entryOf(c)
	if _, err := c.lock(context.Background(), Helm, dest); err == nil {
		t.Fatal("a cache directory that cannot be created must fail the lock")
	}
}

func TestLockReleaseThenLockAgain(t *testing.T) {
	c, _, _ := lockCache(t)
	_, dest := entryOf(c)
	for range 2 {
		unlock, err := c.lock(context.Background(), Helm, dest)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
	}
}

// The process holding the lock finishes the install; the waiting fetch then finds the program and downloads nothing.
func TestReadyAfterLockUsesTheOtherFetchsResult(t *testing.T) {
	c, hits, src := lockCache(t)
	_, dest := entryOf(c)
	other := holder(t, c)
	done := make(chan error, 1)
	go func() { done <- c.ready(context.Background(), Helm, src, dest) }()
	if err := c.fetch(context.Background(), Helm, src, dest); err != nil {
		t.Fatal(err)
	}
	_ = other.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("want one download, got %d", n)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != fakeProgram {
		t.Fatalf("program %q err %v", got, err)
	}
}
