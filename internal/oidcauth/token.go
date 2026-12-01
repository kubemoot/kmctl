package oidcauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

// Source gives the saved ID token for an issuer, refreshing it when it has expired.
type Source struct {
	Cache *Cache
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (s *Source) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// IDToken returns an ID token to send to the door. It never starts a sign-in: with none saved,
// or one that expired and cannot be refreshed, it returns ErrNotSignedIn.
func (s *Source) IDToken(ctx context.Context, iss *Issuer) (string, error) {
	e, err := s.Cache.Load(iss)
	if err != nil {
		return "", err
	}
	if s.now().Add(expirySkew).Before(e.Expiry) {
		return e.IDToken, nil
	}
	if e.RefreshToken == "" {
		return "", ErrNotSignedIn
	}
	return s.refresh(ctx, iss, e)
}

func (s *Source) refresh(ctx context.Context, iss *Issuer, e *Entry) (string, error) {
	conn, err := iss.connect(ctx)
	if err != nil {
		return "", err
	}
	// An already expired access token makes the source ask the issuer for a new one.
	tok, err := conn.cfg.TokenSource(conn.ctx, &oauth2.Token{RefreshToken: e.RefreshToken, Expiry: s.now().Add(-time.Hour)}).Token()
	if err != nil {
		if endedSignIn(err) {
			if raw, ok := s.refreshedElsewhere(iss, e); ok {
				return raw, nil
			}
			return "", ErrNotSignedIn
		}
		return "", fmt.Errorf("refresh the sign-in: %w", safeError(err))
	}
	refresh := tok.RefreshToken
	if refresh == "" {
		refresh = e.RefreshToken
	}
	// Refresh tokens rotate: the one just spent is dead, so keep the new one before anything can fail.
	if refresh != e.RefreshToken {
		kept := *e
		kept.RefreshToken = refresh
		if err := s.Cache.Save(iss, &kept); err != nil {
			return "", err
		}
	}
	raw, idt, err := conn.idTokenFrom(tok, "")
	if err != nil {
		return "", err
	}
	if err := s.Cache.Save(iss, NewEntry(iss, raw, refresh, idt.Expiry)); err != nil {
		return "", err
	}
	return raw, nil
}

// endedSignIn reports whether the issuer refused the refresh token: an OAuth error (400 or 401),
// not a rate limit, a server fault or an unreachable issuer, which the person cannot cure by
// signing in again.
func endedSignIn(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) || re.Response == nil {
		return false
	}
	refused := re.Response.StatusCode == http.StatusBadRequest || re.Response.StatusCode == http.StatusUnauthorized
	// invalid_grant is the issuer saying the refresh token is spent or revoked; another error code is a
	// problem with kmctl's client or request, which signing in again does not cure.
	return refused && (re.ErrorCode == "" || re.ErrorCode == "invalid_grant")
}

// refreshedElsewhere finds the sign-in another kmctl saved while this one refused: refresh
// tokens rotate, so of two kmctl processes that refresh at once the second is refused although
// the first just saved a fresh one.
func (s *Source) refreshedElsewhere(iss *Issuer, used *Entry) (string, bool) {
	cur, err := s.Cache.Load(iss)
	if err != nil || cur.RefreshToken == used.RefreshToken || !s.now().Add(expirySkew).Before(cur.Expiry) {
		return "", false
	}
	return cur.IDToken, true
}
