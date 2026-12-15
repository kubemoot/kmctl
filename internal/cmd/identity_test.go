package cmd

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmoot/internal/oidcauth"
	"github.com/kubemoot/kmoot/internal/oidcauth/oidctest"
)

// signInEnv points the saved sign-ins at a temporary directory and the browser at a
// client that follows the issuer's redirect, as a person's browser would.
func signInEnv(t *testing.T) *oidcauth.Cache {
	t.Helper()
	cache := &oidcauth.Cache{Dir: filepath.Join(t.TempDir(), "tokens")}
	oldCache, oldOpen := newTokenCache, openBrowser
	newTokenCache = func() (*oidcauth.Cache, error) { return cache, nil }
	openBrowser = func(u string) error {
		go func() {
			if resp, err := http.Get(u); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	t.Cleanup(func() { newTokenCache, openBrowser = oldCache, oldOpen })
	return cache
}

// oidcMoot is the fields of a Moot whose door verifies sign-ins at issuer.
func oidcMoot(issuer string, extra map[string]any) map[string]any {
	access := map[string]any{"oidc": map[string]any{"issuerURL": issuer, "audience": "kmoot"}}
	for k, v := range extra {
		access[k] = v
	}
	return mootAccessFields(access)
}

func mootAccessFields(access map[string]any) map[string]any {
	return map[string]any{"spec": map[string]any{"door": map[string]any{"access": access}}}
}

// savedToken is the ID token the sign-in kept.
func savedToken(t *testing.T, cache *oidcauth.Cache, issuer string) string {
	t.Helper()
	e, err := cache.Load(&oidcauth.Issuer{URL: issuer, ClientID: "kmoot", Audience: "kmoot"})
	if err != nil {
		t.Fatal(err)
	}
	return e.IDToken
}

func TestLogin_ThenAskSendsThePersonsTokenAndNotTheKubeconfigs(t *testing.T) {
	idp := oidctest.New(t)
	cache := signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, nil))

	out, errOut, err := s.kmoot(t, "login", "--crew", "demo")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	assertContains(t, "login", out, "Signed in as alice@example.org")
	token := savedToken(t, cache, idp.URL)
	if strings.Contains(out+errOut, token) {
		t.Error("login printed the token")
	}

	out, errOut, err = s.kmoot(t, "conversation", "ask", "demo", "hi")
	if err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer "+token)
	if strings.Contains(out+errOut, token) || strings.Contains(out+errOut, "fake-token") {
		t.Error("a token was printed")
	}
}

func TestConversation_NotSignedInSaysRunLogin(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, map[string]any{"tokenReview": false}))
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"you are not signed in", "kubectl kmoot login --crew demo -n " + contextNS}, nil)
	if len(*seen) != 0 {
		t.Error("the gateway was called with no identity")
	}
}

func TestConversation_NotSignedInWithACertificateKubeconfigSaysRunLogin(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	s, _ := gatewayWithHeaders(t)
	s.withoutToken(t)
	s.addMoot(oidcMoot(idp.URL, nil))
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"kubectl kmoot login --crew demo"}, nil)
}

func TestConversation_NotSignedInKeepsTheKubeconfigTokenWhereTheCrewTakesIt(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, nil)) // tokenReview defaults to true
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer fake-token")
}

func TestConversation_AServiceAccountOutranksTheSavedSignIn(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, nil))
	if _, _, err := s.kmoot(t, "login", "--crew", "demo"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "--token-service-account", "ops/crew-operator"); err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer minted-crew-operator")
}

func TestConversation_ACrewWithoutOIDCKeepsTheKubeconfigToken(t *testing.T) {
	signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.addMoot(mootAccessFields(map[string]any{"tokenReview": true}))
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer fake-token")
}

func TestConversation_AnExpiredSignInWithoutARefreshTokenSaysRunLogin(t *testing.T) {
	idp := oidctest.New(t)
	cache := signInEnv(t)
	s, _ := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, map[string]any{"tokenReview": false}))
	iss := &oidcauth.Issuer{URL: idp.URL, ClientID: "kmoot", Audience: "kmoot"}
	if err := cache.Save(iss, &oidcauth.Entry{IDToken: "old-id-token", Expiry: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"kubectl kmoot login --crew demo"}, []string{"old-id-token"})
}

func TestConversation_ARefusedSignInSaysSignInAgain(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	s, _ := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, nil))
	if _, _, err := s.kmoot(t, "login", "--crew", "demo"); err != nil {
		t.Fatal(err)
	}
	s.setProxy(askPath, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusUnauthorized) })
	s.mirrorDoor()
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"did not accept your sign-in", "kubectl kmoot login --crew demo"}, []string{"Kubernetes token"})
}

func TestConversation_OIDCFlagsNeedNoCrewBlock(t *testing.T) {
	idp := oidctest.New(t)
	cache := signInEnv(t)
	s, seen := gatewayWithHeaders(t)
	s.add("crews", contextNS, "demo", nil)
	if _, _, err := s.kmoot(t, "login", "--crew", "demo", "--oidc-issuer", idp.URL); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi", "--oidc-issuer", idp.URL); err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer "+savedToken(t, cache, idp.URL))
}

func TestLogout(t *testing.T) {
	idp := oidctest.New(t)
	cache := signInEnv(t)
	s, _ := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, map[string]any{"tokenReview": false}))
	if _, _, err := s.kmoot(t, "login", "--crew", "demo"); err != nil {
		t.Fatal(err)
	}
	out, _, err := s.kmoot(t, "logout", "--crew", "demo")
	if err != nil || !strings.Contains(out, "Deleted the saved sign-in") {
		t.Fatalf("out %q err %v", out, err)
	}
	if files, _ := os.ReadDir(cache.Dir); len(files) != 0 {
		t.Errorf("files left: %d", len(files))
	}
	out, _, _ = s.kmoot(t, "logout", "--crew", "demo")
	assertContains(t, "logout twice", out, "There was no saved sign-in")
	if _, _, err := s.kmoot(t, "login", "--crew", "demo"); err != nil {
		t.Fatal(err)
	}
	out, _, _ = s.kmoot(t, "logout")
	assertContains(t, "logout all", out, "Deleted 1 saved sign-in")
}

func TestLogin_Errors(t *testing.T) {
	signInEnv(t)
	s, _ := gatewayWithHeaders(t)
	s.add("crews", contextNS, "plain", nil)
	stderr, code := s.run(t, "login")
	wantInStderr(t, stderr, code, []string{"name a crew of the namespace", "--oidc-issuer"}, nil)
	stderr, code = s.run(t, "login", "--crew", "plain")
	wantInStderr(t, stderr, code, []string{`the Moot of namespace "team-a" does not verify OIDC sign-ins`, "spec.door.access.oidc"}, []string{"built-in defaults", "has no Moot"})
	s.addMoot(mootAccessFields(map[string]any{"allowAnonymous": true}))
	stderr, code = s.run(t, "login", "--crew", "plain")
	wantInStderr(t, stderr, code, []string{`the Moot of namespace "team-a" does not verify OIDC sign-ins`}, nil)
	stderr, code = s.run(t, "login", "--oidc-issuer", "http://dex.example.org")
	wantInStderr(t, stderr, code, []string{"sign-in failed", "must be https"}, nil)
}

func TestBrowserCommand(t *testing.T) {
	for goos, want := range map[string]string{"linux": "xdg-open", "darwin": "open", "windows": "rundll32", "freebsd": "xdg-open"} {
		name, args, err := browserCommand(goos, "https://idp.example.org/auth?x=1")
		if err != nil || name != want || args[len(args)-1] != "https://idp.example.org/auth?x=1" {
			t.Errorf("%s: %q %v %v", goos, name, args, err)
		}
	}
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "calc.exe", "-flag", ""} {
		if _, _, err := browserCommand("windows", bad); err == nil {
			t.Errorf("%q was opened", bad)
		}
	}
}

func TestConversation_NoPlaceToKeepSignInsIsNoSignIn(t *testing.T) {
	idp := oidctest.New(t)
	signInEnv(t)
	newTokenCache = func() (*oidcauth.Cache, error) { return nil, errors.New("no config directory") }
	s, seen := gatewayWithHeaders(t)
	s.addMoot(oidcMoot(idp.URL, nil)) // the crew also takes Kubernetes tokens
	if _, _, err := s.kmoot(t, "conversation", "ask", "demo", "hi"); err != nil {
		t.Fatal(err)
	}
	wantAuthorization(t, *seen, "Bearer fake-token")

	s.addMoot(oidcMoot(idp.URL, map[string]any{"tokenReview": false}))
	stderr, code := s.run(t, "conversation", "ask", "demo", "hi")
	wantInStderr(t, stderr, code, []string{"kubectl kmoot login --crew demo"}, nil)
}
