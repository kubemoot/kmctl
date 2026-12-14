package oidcauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Entry is what is kept of one sign-in.
type Entry struct {
	Issuer       string    `json:"issuer"`
	ClientID     string    `json:"clientId"`
	Audience     string    `json:"audience"`
	IDToken      string    `json:"idToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	Expiry       time.Time `json:"expiry"`
}

// Cache keeps Entries as files in one directory, readable by the person only.
type Cache struct{ Dir string }

// DefaultCache is the user's config directory: kmoot/tokens under os.UserConfigDir.
func DefaultCache() (*Cache, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("find your config directory: %w", err)
	}
	return &Cache{Dir: filepath.Join(base, "kmoot", "tokens")}, nil
}

func (c *Cache) path(i *Issuer) string { return filepath.Join(c.Dir, i.Key()+".json") }

// Load returns the entry for the issuer, or ErrNotSignedIn when there is none. A file that
// others can read is not trusted: it is an error that says how to fix it.
func (c *Cache) Load(i *Issuer) (*Entry, error) {
	p := c.path(i)
	raw, err := readPrivate(p)
	if err != nil {
		return nil, err
	}
	var e Entry
	if json.Unmarshal(raw, &e) != nil || e.IDToken == "" {
		return nil, ErrNotSignedIn
	}
	return &e, nil
}

// checkModes is whether file modes mean anything here; Windows reports 0666 for every file.
var checkModes = runtime.GOOS != "windows"

// readPrivate reads a file kmoot wrote: a regular file, not a link, that others cannot read.
// The checks and the read use one open file, so the file cannot change in between.
func readPrivate(p string) ([]byte, error) {
	link, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotSignedIn
	}
	if err != nil {
		return nil, fmt.Errorf(readSignInFormat, err)
	}
	if !link.Mode().IsRegular() {
		return nil, fmt.Errorf("the saved sign-in %s is not a plain file; run kubectl kmoot logout and sign in again", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, fmt.Errorf(readSignInFormat, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf(readSignInFormat, err)
	}
	if !os.SameFile(link, st) {
		return nil, fmt.Errorf("the saved sign-in %s is not a plain file; run kubectl kmoot logout and sign in again", p)
	}
	if checkModes && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the saved sign-in %s is readable by others (mode %o); run kubectl kmoot logout and sign in again", p, st.Mode().Perm())
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, fmt.Errorf(readSignInFormat, err)
	}
	return raw, nil
}

// NewEntry is what is kept of a sign-in.
func NewEntry(iss *Issuer, idToken, refreshToken string, expiry time.Time) *Entry {
	return &Entry{Issuer: iss.URL, ClientID: iss.ClientID, Audience: iss.Audience, IDToken: idToken, RefreshToken: refreshToken, Expiry: expiry}
}

// Save writes the entry with mode 0600 in a directory with mode 0700, replacing the
// file whole so a reader never sees half of it.
func (c *Cache) Save(i *Issuer, e *Entry) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return fmt.Errorf(saveSignInFormat, err)
	}
	if err := os.Chmod(c.Dir, 0o700); err != nil {
		return fmt.Errorf(saveSignInFormat, err)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.Dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf(saveSignInFormat, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf(saveSignInFormat, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf(saveSignInFormat, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf(saveSignInFormat, err)
	}
	if err := os.Rename(tmp.Name(), c.path(i)); err != nil {
		return fmt.Errorf(saveSignInFormat, err)
	}
	return nil
}

// Delete removes the issuer's entry; it reports whether there was one.
func (c *Cache) Delete(i *Issuer) (bool, error) {
	err := os.Remove(c.path(i))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// DeleteAll removes every entry and reports how many.
func (c *Cache) DeleteAll() (int, error) {
	files, err := os.ReadDir(c.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		if err := os.Remove(filepath.Join(c.Dir, f.Name())); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// The messages of a saved sign-in that could not be read or written.
const (
	readSignInFormat = "read the saved sign-in: %w"
	saveSignInFormat = "save the sign-in: %w"
)
