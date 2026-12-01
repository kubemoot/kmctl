package oidcauth

import (
	"bytes"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/oidcauth/oidctest"
	"golang.org/x/oauth2"
)

// browser is the person's browser: it follows the issuer's redirect to kmctl's loopback address.
func browser(t *testing.T) func(string) error {
	return func(u string) error {
		go func() {
			resp, err := http.Get(u)
			if err != nil {
				t.Logf("browser: %v", err)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}()
		return nil
	}
}

func testCache(t *testing.T) *Cache {
	return &Cache{Dir: filepath.Join(t.TempDir(), "kmctl", "tokens")}
}

func testIssuer(s *oidctest.Server, audience string) *Issuer {
	return &Issuer{URL: s.URL, ClientID: "kmctl", Audience: audience}
}

func signIn(t *testing.T, iss *Issuer, c *Cache) (*Result, string) {
	t.Helper()
	var out bytes.Buffer
	l := &Login{Out: &out, Open: browser(t), Cache: c}
	res, err := l.Run(t.Context(), iss)
	if err != nil {
		t.Fatalf("sign in: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func contains(t *testing.T, what, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Errorf("%s = %q, want it to contain %q", what, s, sub)
	}
}

func tokenWith(idToken string) *oauth2.Token {
	return (&oauth2.Token{AccessToken: "a"}).WithExtra(map[string]any{"id_token": idToken})
}
