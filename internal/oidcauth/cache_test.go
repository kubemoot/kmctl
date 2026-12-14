package oidcauth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCache_SaveIsPrivateAndLoadsBack(t *testing.T) {
	c := testCache(t)
	iss := &Issuer{URL: "https://a", ClientID: "kmctl", Audience: "kmctl"}
	want := &Entry{Issuer: "https://a", ClientID: "kmctl", Audience: "kmctl", IDToken: "id", RefreshToken: "rt", Expiry: time.Now().Add(time.Hour).Round(time.Second)}
	if err := c.Save(iss, want); err != nil {
		t.Fatal(err)
	}
	dir, _ := os.Stat(c.Dir)
	file, _ := os.Stat(c.path(iss))
	if dir.Mode().Perm() != 0o700 || file.Mode().Perm() != 0o600 {
		t.Errorf("modes: dir %o, file %o; want 700 and 600", dir.Mode().Perm(), file.Mode().Perm())
	}
	got, err := c.Load(iss)
	if err != nil {
		t.Fatal(err)
	}
	if got.IDToken != "id" || got.RefreshToken != "rt" || !got.Expiry.Equal(want.Expiry) {
		t.Errorf("got %+v", got)
	}
	leftovers, _ := filepath.Glob(filepath.Join(c.Dir, ".tmp-*"))
	if len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
}

func TestCache_SaveTightensADirectoryThatWasOpen(t *testing.T) {
	c := testCache(t)
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(&Issuer{URL: "https://a"}, &Entry{IDToken: "id"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(c.Dir); st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %o", st.Mode().Perm())
	}
}

func TestCache_LoadMissingIsNotSignedIn(t *testing.T) {
	if _, err := testCache(t).Load(&Issuer{URL: "https://a"}); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v", err)
	}
}

func TestCache_LoadRefusesAFileOthersCanRead(t *testing.T) {
	c := testCache(t)
	iss := &Issuer{URL: "https://a"}
	if err := c.Save(iss, &Entry{IDToken: "secret-id-token"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(c.path(iss), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := c.Load(iss)
	if err == nil || errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v, want a permissions error", err)
	}
	contains(t, "error", err.Error(), "kubectl kmoot logout")
	if strings.Contains(err.Error(), "secret-id-token") {
		t.Error("the error holds the token")
	}
}

func TestCache_LoadGarbageIsNotSignedIn(t *testing.T) {
	c := testCache(t)
	iss := &Issuer{URL: "https://a"}
	_ = os.MkdirAll(c.Dir, 0o700)
	if err := os.WriteFile(c.path(iss), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Load(iss); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v", err)
	}
}

func TestCache_DeleteAndDeleteAll(t *testing.T) {
	c := testCache(t)
	a, b := &Issuer{URL: "https://a"}, &Issuer{URL: "https://b"}
	for _, i := range []*Issuer{a, b} {
		if err := c.Save(i, &Entry{IDToken: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if had, err := c.Delete(a); !had || err != nil {
		t.Errorf("Delete = %v, %v", had, err)
	}
	if had, _ := c.Delete(a); had {
		t.Error("deleted twice")
	}
	if n, err := c.DeleteAll(); n != 1 || err != nil {
		t.Errorf("DeleteAll = %d, %v", n, err)
	}
	if n, err := (&Cache{Dir: filepath.Join(t.TempDir(), "none")}).DeleteAll(); n != 0 || err != nil {
		t.Errorf("DeleteAll on no directory = %d, %v", n, err)
	}
}

func TestCache_LoadRefusesALinkAndAFileThatIsNotPlain(t *testing.T) {
	c := testCache(t)
	iss := &Issuer{URL: "https://a"}
	if err := c.Save(iss, &Entry{IDToken: "x"}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(c.Dir, "real")
	if err := os.Rename(c.path(iss), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, c.path(iss)); err != nil {
		t.Skip("no symlinks here")
	}
	_, err := c.Load(iss)
	if err == nil || errors.Is(err, ErrNotSignedIn) || !strings.Contains(err.Error(), "not a plain file") {
		t.Errorf("a link was read: %v", err)
	}
}

func TestCache_ModesAreNotCheckedWhereTheySayNothing(t *testing.T) {
	old := checkModes
	checkModes = false // Windows reports 0666 for every file
	t.Cleanup(func() { checkModes = old })
	c := testCache(t)
	iss := &Issuer{URL: "https://a"}
	if err := c.Save(iss, &Entry{IDToken: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(c.path(iss), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Load(iss); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestCache_LoadRefusesADirectoryAtTheFilesPath(t *testing.T) {
	c := testCache(t)
	iss := &Issuer{URL: "https://a"}
	if err := os.MkdirAll(c.path(iss), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Load(iss); err == nil || !strings.Contains(err.Error(), "not a plain file") {
		t.Errorf("err = %v", err)
	}
}
