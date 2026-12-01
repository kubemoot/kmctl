package oidcauth

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/oidcauth/oidctest"
	"golang.org/x/oauth2"
)

// runLogin signs in against s and returns the error and the cache.
func runLogin(t *testing.T, iss *Issuer) (*Cache, error) {
	t.Helper()
	c := testCache(t)
	_, err := (&Login{Out: &bytes.Buffer{}, Open: browser(t), Cache: c}).Run(shortCtx(t), iss)
	return c, err
}

func assertNothingSaved(t *testing.T, c *Cache) {
	t.Helper()
	if _, err := os.Stat(c.Dir); err == nil {
		t.Error("a sign-in was saved")
	}
}

func TestLogin_RefusesAnIDTokenThatIsNotForThisSignIn(t *testing.T) {
	cases := map[string]struct {
		set  func(s *oidctest.Server)
		want string
	}{
		"another nonce":  {func(s *oidctest.Server) { s.WrongNonce = true }, "nonce"},
		"another issuer": {func(s *oidctest.Server) { s.IssuerClaim = "https://evil.example/dex" }, "not acceptable"},
		"expired":        {func(s *oidctest.Server) { s.TTL = -time.Hour }, "expired"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := oidctest.New(t)
			tc.set(s)
			c, err := runLogin(t, testIssuer(s, "kmctl"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to say %q", err, tc.want)
			}
			assertNothingSaved(t, c)
		})
	}
}

func TestLogin_AnIssuerThatFailsDiscoveryIsNotQuoted(t *testing.T) {
	s := oidctest.New(t)
	s.DiscoveryBody = "SECRET-DETAIL \x1b[31mred\x1b[0m " + strings.Repeat("long ", 200)
	_, err := runLogin(t, testIssuer(s, "kmctl"))
	if err == nil {
		t.Fatal("no error")
	}
	msg := err.Error()
	if strings.ContainsRune(msg, 0x1b) {
		t.Error("an escape sequence from the issuer reaches the terminal")
	}
	if len(msg) > 600 {
		t.Errorf("the error is %d characters: the issuer's body is not bounded", len(msg))
	}
}

func TestLogin_AnEndpointThatIsNotHTTPSIsRefused(t *testing.T) {
	s := oidctest.New(t)
	s.AuthEndpoint = "http://idp.example.org/auth"
	_, err := runLogin(t, testIssuer(s, "kmctl"))
	if err == nil || !strings.Contains(err.Error(), "not https") {
		t.Errorf("err = %v", err)
	}
}

func TestHTTPClient_RefusesARedirectToClearText(t *testing.T) {
	hc, err := (&Issuer{}).HTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	for target, ok := range map[string]bool{"https://idp.example.org/x": true, "http://127.0.0.1:1/x": true, "http://idp.example.org/x": false, "ftp://idp.example.org/x": false} {
		u, _ := url.Parse(target)
		err := hc.CheckRedirect(&http.Request{URL: u}, nil)
		if (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok=%v", target, err, ok)
		}
	}
}

func TestLogin_DeviceFlowRefusesAHostileAddressAndCleansTheCode(t *testing.T) {
	s := oidctest.New(t)
	s.DeviceURI = "http://evil.example.org/device"
	_, err := (&Login{Out: &bytes.Buffer{}, Device: true, Cache: testCache(t)}).Run(t.Context(), testIssuer(s, "kmctl"))
	if err == nil || !strings.Contains(err.Error(), "not https") {
		t.Errorf("err = %v", err)
	}

	s = oidctest.New(t)
	s.DeviceUserCode = "AB\x1b[2JCD"
	var out bytes.Buffer
	if _, err := (&Login{Out: &out, Device: true, Cache: testCache(t)}).Run(t.Context(), testIssuer(s, "kmctl")); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out.String(), 0x1b) {
		t.Error("an escape sequence from the issuer reaches the terminal")
	}
}

func TestLogin_AnIssuerWithAPrivateCAIsTrustedOnlyThroughTheBundle(t *testing.T) {
	s := oidctest.NewTLS(t)
	iss := testIssuer(s, "kmctl")
	if _, err := (&Login{Out: &bytes.Buffer{}, Cache: testCache(t)}).Run(shortCtx(t), iss); err == nil {
		t.Fatal("signed in to an issuer whose certificate nothing trusts")
	}
	iss.CABundle = s.CAPEM()
	c := testCache(t)
	open := func(u string) error {
		go func() {
			if resp, err := s.Client().Get(u); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	if _, err := (&Login{Out: &bytes.Buffer{}, Open: open, Cache: c}).Run(shortCtx(t), iss); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Source{Cache: c}).IDToken(t.Context(), iss); err != nil {
		t.Errorf("saved token: %v", err)
	}
}

func TestSafeErrorCutsAndCleans(t *testing.T) {
	got := safeError(errors.New("a\x1b[31mb" + strings.Repeat("x", 500))).Error()
	if strings.ContainsRune(got, 0x1b) || len(got) > maxErrorText+10 {
		t.Errorf("got %d characters %q", len(got), got[:20])
	}
}

func TestLogin_SigningKeysOverClearTextAreRefused(t *testing.T) {
	s := oidctest.New(t)
	s.JWKSURI = "http://idp.example.org/keys"
	_, err := runLogin(t, testIssuer(s, "kmctl"))
	if err == nil || !strings.Contains(err.Error(), "signing keys endpoint is not https") {
		t.Errorf("err = %v", err)
	}
}

func TestCheckRedirect(t *testing.T) {
	first := &http.Request{URL: &url.URL{Scheme: "https", Host: "idp.example.org"}}
	to := func(raw string) *http.Request { u, _ := url.Parse(raw); return &http.Request{URL: u} }
	if err := checkRedirect(to("https://idp.example.org/next"), []*http.Request{first}); err != nil {
		t.Errorf("a redirect on the same host: %v", err)
	}
	if err := checkRedirect(to("https://evil.example.org/next"), []*http.Request{first}); err == nil {
		t.Error("a redirect to another host was followed")
	}
	if err := checkRedirect(to("http://idp.example.org/next"), []*http.Request{first}); err == nil {
		t.Error("a redirect to clear text was followed")
	}
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = first
	}
	if err := checkRedirect(to("https://idp.example.org/next"), via); err == nil {
		t.Error("eleven redirects were followed")
	}
}

func TestSafeErrorDoesNotShowTheIssuersReasonPhrase(t *testing.T) {
	err := safeError(&oauth2.RetrieveError{
		Response:  &http.Response{StatusCode: 400, Status: "400 \x1b[31mpwned"},
		ErrorCode: "invalid_grant",
	})
	if strings.ContainsRune(err.Error(), 0x1b) || !strings.Contains(err.Error(), "400 Bad Request: invalid_grant") {
		t.Errorf("err = %q", err)
	}
}

func TestEndedSignIn(t *testing.T) {
	re := func(code int, oauthCode string) error {
		return &oauth2.RetrieveError{Response: &http.Response{StatusCode: code}, ErrorCode: oauthCode}
	}
	cases := map[string]struct {
		err  error
		want bool
	}{
		"invalid_grant":               {re(400, "invalid_grant"), true},
		"401 with no code":            {re(401, ""), true},
		"invalid_client":              {re(401, "invalid_client"), false},
		"invalid_scope":               {re(400, "invalid_scope"), false},
		"rate limited":                {re(429, ""), false},
		"server error":                {re(500, ""), false},
		"a network error":             {errors.New("dial tcp: refused"), false},
		"a retrieve with no response": {&oauth2.RetrieveError{}, false},
	}
	for name, c := range cases {
		if got := endedSignIn(c.err); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestSource_ARefreshWithNoIDTokenKeepsTheRotatedRefreshToken(t *testing.T) {
	s := oidctest.New(t)
	c, iss := testCache(t), testIssuer(s, "kmctl")
	signIn(t, iss, c)
	first, _ := c.Load(iss)
	s.NoIDTokenOnRefresh = true
	src := &Source{Cache: c, Now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	if _, err := src.IDToken(t.Context(), iss); err == nil || errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v, want a failure that is not a sign-out", err)
	}
	kept, err := c.Load(iss)
	if err != nil {
		t.Fatal(err)
	}
	if kept.RefreshToken == first.RefreshToken || kept.RefreshToken == "" {
		t.Error("the refresh token the issuer rotated was lost, and the sign-in with it")
	}
	s.NoIDTokenOnRefresh = false
	if _, err := src.IDToken(t.Context(), iss); err != nil {
		t.Errorf("the next refresh: %v", err)
	}
}
