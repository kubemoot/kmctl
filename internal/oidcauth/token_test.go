package oidcauth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/oidcauth/oidctest"
)

func refreshGrants(s *oidctest.Server) int {
	n := 0
	for _, r := range s.Requests {
		if r.Grant == "refresh_token" {
			n++
		}
	}
	return n
}

func TestSource_ASavedTokenThatIsStillValidIsUsedWithoutTheNetwork(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	before := len(s.Requests)
	s.Close() // nothing may be asked of the issuer
	got, err := (&Source{Cache: c}).IDToken(t.Context(), iss)
	if err != nil || got == "" {
		t.Fatalf("token %q, err %v", got, err)
	}
	if len(s.Requests) != before {
		t.Error("the issuer was asked")
	}
}

func TestSource_AnExpiredTokenIsRefreshedAndSaved(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "door")
	signIn(t, iss, c)
	old, _ := c.Load(iss)

	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	got, err := src.IDToken(t.Context(), iss)
	if err != nil {
		t.Fatal(err)
	}
	if got == old.IDToken {
		t.Error("the expired token was returned")
	}
	if refreshGrants(s) != 1 {
		t.Errorf("refresh grants: %d", refreshGrants(s))
	}
	saved, _ := c.Load(iss)
	if saved.IDToken != got || saved.RefreshToken == old.RefreshToken || saved.RefreshToken == "" {
		t.Error("the refreshed sign-in, with its rotated refresh token, was not saved")
	}
	if form := s.Requests[len(s.Requests)-1].Form; form.Get("client_secret") != "" {
		t.Error("a secret was sent")
	}
}

func TestSource_ATokenAboutToExpireIsRefreshed(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(time.Hour - 10*time.Second) }}
	if _, err := src.IDToken(t.Context(), iss); err != nil {
		t.Fatal(err)
	}
	if refreshGrants(s) != 1 {
		t.Error("a token with 10 seconds left was sent as it was")
	}
}

func TestSource_ExpiredWithoutARefreshTokenSaysSignIn(t *testing.T) {
	s := oidctest.New(t)
	s.NoRefreshToken = true
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	if _, err := src.IDToken(t.Context(), iss); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v, want ErrNotSignedIn", err)
	}
	if refreshGrants(s) != 0 {
		t.Error("a refresh was tried with no refresh token")
	}
}

func TestSource_ARefusedRefreshSaysSignIn(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	s.RefuseRefresh = true
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	if _, err := src.IDToken(t.Context(), iss); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v, want ErrNotSignedIn", err)
	}
}

func TestSource_AnUnreachableIssuerIsNotASignOut(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	s.Close()
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	_, err := src.IDToken(shortCtx(t), iss)
	if err == nil || errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v: an issuer that cannot be reached has not ended the sign-in", err)
	}
}

func TestSource_NothingSavedSaysSignIn(t *testing.T) {
	s := oidctest.New(t)
	if _, err := (&Source{Cache: testCache(t)}).IDToken(t.Context(), testIssuer(s, "kmctl")); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("err = %v", err)
	}
}

func TestErrorsNeverHoldATokenOrTheIssuersBody(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	saved, _ := c.Load(iss)
	s.RefuseRefresh = true
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	_, err := src.IDToken(t.Context(), iss)
	if err != nil && (strings.Contains(err.Error(), saved.IDToken) || strings.Contains(err.Error(), saved.RefreshToken)) {
		t.Error("the error holds a token")
	}
	// A token for another audience is not acceptable, and the message does not repeat it.
	conn, cerr := iss.connect(t.Context())
	if cerr != nil {
		t.Fatal(cerr)
	}
	other := s.Sign("someone-else", "", time.Hour)
	_, _, verr := conn.idTokenFrom(tokenWith(other), "")
	if verr == nil || strings.Contains(verr.Error(), other) {
		t.Errorf("err = %v", verr)
	}
}

func TestSource_AThrottledOrFailingIssuerIsNotASignOut(t *testing.T) {
	for _, status := range []int{429, 500, 503, 408} {
		s := oidctest.New(t)
		c, iss := testCache(t), testIssuer(s, "kmctl")
		signIn(t, iss, c)
		s.RefreshStatus = status
		src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
		_, err := src.IDToken(t.Context(), iss)
		if err == nil || errors.Is(err, ErrNotSignedIn) {
			t.Errorf("status %d: err = %v, want a plain failure, not a sign-out", status, err)
		}
	}
}

func TestSource_ARefusalAfterAnotherKmctlRefreshedUsesItsSignIn(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	used, _ := c.Load(iss)
	src := &Source{Cache: c}

	if _, ok := src.refreshedElsewhere(iss, used); ok {
		t.Error("the entry that was used counts as a newer one")
	}
	newer := NewEntry(iss, "fresh-id-token", "rotated", time.Now().Add(time.Hour))
	if err := c.Save(iss, newer); err != nil {
		t.Fatal(err)
	}
	if got, ok := src.refreshedElsewhere(iss, used); !ok || got != "fresh-id-token" {
		t.Errorf("got %q, %v", got, ok)
	}
	stale := NewEntry(iss, "stale", "rotated-again", time.Now().Add(-time.Hour))
	_ = c.Save(iss, stale)
	if _, ok := src.refreshedElsewhere(iss, used); ok {
		t.Error("an expired entry was used")
	}
}
