package oidcauth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/oidcauth/oidctest"
)

func TestLogin_CodeFlowWithPKCESavesTheSignIn(t *testing.T) {
	s := oidctest.New(t)
	c := testCache(t)
	iss := testIssuer(s, "kmctl")
	res, out := signIn(t, iss, c)

	if res.Subject != "alice-sub" || res.Email != "alice@example.org" {
		t.Errorf("result = %+v", res)
	}
	e, err := c.Load(iss)
	if err != nil || e.IDToken == "" || e.RefreshToken == "" {
		t.Fatalf("entry = %+v, err %v", e, err)
	}
	checkAuthRequest(t, out)
	if strings.Contains(out, e.IDToken) || strings.Contains(out, e.RefreshToken) {
		t.Error("the output holds a token")
	}
	last := s.Requests[len(s.Requests)-1]
	if last.Form.Get("code_verifier") == "" || last.Form.Get("client_secret") != "" {
		t.Errorf("the code exchange needs the verifier and no secret: %v", last.Form)
	}
}

// checkAuthRequest checks the address kmctl printed: PKCE, loopback redirect, state, nonce, scopes.
func checkAuthRequest(t *testing.T, out string) {
	t.Helper()
	u, _ := url.Parse(strings.TrimSpace(out[strings.Index(out, "http"):]))
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Errorf("the request carries no PKCE challenge: %s", u.RawQuery)
	}
	if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") || !strings.HasSuffix(q.Get("redirect_uri"), "/callback") {
		t.Errorf("redirect_uri = %q, want the loopback address", q.Get("redirect_uri"))
	}
	if q.Get("state") == "" || q.Get("nonce") == "" {
		t.Error("state and nonce are required")
	}
	for _, want := range []string{"openid", "profile", "email", "groups", "offline_access"} {
		if !strings.Contains(" "+q.Get("scope")+" ", " "+want+" ") {
			t.Errorf("scope %q lacks %s", q.Get("scope"), want)
		}
	}
	if strings.Contains(q.Get("scope"), "audience:") {
		t.Error("a cross-client scope was asked for though the audience is kmctl's own client id")
	}
}

func TestLogin_AsksForTheDoorsAudienceWhenItIsAnotherClient(t *testing.T) {
	s := oidctest.New(t)
	c := testCache(t)
	iss := testIssuer(s, "door")
	_, out := signIn(t, iss, c)
	if !strings.Contains(out, url.QueryEscape("audience:server:client_id:door")) {
		t.Errorf("no cross-client scope in %s", out)
	}
	if _, err := c.Load(iss); err != nil {
		t.Fatal(err)
	}
}

func TestLogin_AnAudienceTheIssuerDoesNotTrustFails(t *testing.T) {
	s := oidctest.New(t)
	c := testCache(t)
	var out bytes.Buffer
	_, err := (&Login{Out: &out, Open: browser(t), Cache: c}).Run(shortCtx(t), testIssuer(s, "stranger"))
	if err == nil {
		t.Fatal("signed in for an audience the issuer does not trust")
	}
	contains(t, "error", err.Error(), "invalid_scope")
	if _, err := c.Load(testIssuer(s, "stranger")); err == nil {
		t.Error("a sign-in was saved")
	}
}

func shortCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestLogin_AWrongStateIsRefusedAndNothingIsSaved(t *testing.T) {
	s := oidctest.New(t)
	s.WrongState = true
	c := testCache(t)
	var out bytes.Buffer
	_, err := (&Login{Out: &out, Open: browser(t), Cache: c}).Run(shortCtx(t), testIssuer(s, "kmctl"))
	if err == nil {
		t.Fatal("a callback with the wrong state was accepted")
	}
	contains(t, "error", err.Error(), "not finished")
	if _, err := os.Stat(c.Dir); err == nil {
		t.Error("the cache was written")
	}
	for _, r := range s.Requests {
		if r.Grant == "authorization_code" {
			t.Error("the code was exchanged")
		}
	}
}

func TestLogin_NoBrowserPrintsTheAddress(t *testing.T) {
	s := oidctest.New(t)
	var out bytes.Buffer
	opened := false
	l := &Login{Out: &out, Cache: testCache(t), Open: func(u string) error { opened = true; return browser(t)(u) }}
	if _, err := l.Run(shortCtx(t), testIssuer(s, "kmctl")); err != nil {
		t.Fatal(err)
	}
	contains(t, "output", out.String(), s.URL+"/auth?")
	if !opened {
		t.Error("the browser was not asked to open")
	}
}

func TestLogin_AFailedOpenStillPrintsTheAddress(t *testing.T) {
	s := oidctest.New(t)
	var out bytes.Buffer
	open := func(u string) error { _ = browser(t)(u); return os.ErrNotExist }
	if _, err := (&Login{Out: &out, Cache: testCache(t), Open: open}).Run(shortCtx(t), testIssuer(s, "kmctl")); err != nil {
		t.Fatal(err)
	}
	contains(t, "output", out.String(), "Open this address")
}

func TestLogin_DeviceFlow(t *testing.T) {
	s := oidctest.New(t)
	c := testCache(t)
	var out bytes.Buffer
	iss := testIssuer(s, "kmctl")
	if _, err := (&Login{Out: &out, Device: true, Cache: c}).Run(t.Context(), iss); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	contains(t, "output", out.String(), "ABCD-EFGH")
	if _, err := c.Load(iss); err != nil {
		t.Fatal(err)
	}
}

func TestLogin_DeviceFlowNeedsTheIssuerToOfferIt(t *testing.T) {
	s := oidctest.New(t)
	s.NoDevice = true
	_, err := (&Login{Out: &bytes.Buffer{}, Device: true, Cache: testCache(t)}).Run(t.Context(), testIssuer(s, "kmctl"))
	if err == nil {
		t.Fatal("device flow without an endpoint")
	}
	contains(t, "error", err.Error(), "device authorization endpoint")
}

func TestLogin_RefusesAnIssuerInClearText(t *testing.T) {
	_, err := (&Login{Out: &bytes.Buffer{}, Cache: testCache(t)}).Run(t.Context(), &Issuer{URL: "http://dex.example.org", ClientID: "kmctl", Audience: "kmctl"})
	if err == nil {
		t.Fatal("http issuer accepted")
	}
}

func TestLogin_AnUnreachableIssuerSaysSo(t *testing.T) {
	s := oidctest.New(t)
	iss := testIssuer(s, "kmctl")
	s.Close()
	_, err := (&Login{Out: &bytes.Buffer{}, Cache: testCache(t)}).Run(shortCtx(t), iss)
	if err == nil {
		t.Fatal("no error")
	}
	contains(t, "error", err.Error(), "reach the issuer")
}

// The callback handler is security code: each refusal is tested on its own.
func serveCallback(t *testing.T, cb *callback, method, host, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	w := httptest.NewRecorder()
	cb.ServeHTTP(w, r)
	return w
}

const cbHost = "127.0.0.1:4000"

func TestCallback_TheRightStateDeliversTheCodeOnce(t *testing.T) {
	cb := newCallback(cbHost, "good")
	w := serveCallback(t, cb, "GET", cbHost, "/callback?code=abc&state=good")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("code %d, headers %v", w.Code, w.Header())
	}
	if r := <-cb.result; r.code != "abc" || r.err != nil {
		t.Errorf("result %+v", r)
	}
	if w := serveCallback(t, cb, "GET", cbHost, "/callback?code=again&state=good"); w.Code != http.StatusConflict {
		t.Errorf("a second callback answered %d", w.Code)
	}
	if len(cb.result) != 0 {
		t.Error("a second code was delivered")
	}
}

func TestCallback_Refusals(t *testing.T) {
	refused := map[string]struct {
		method, host, target string
		code                 int
	}{
		"wrong state":       {"GET", cbHost, "/callback?code=abc&state=bad", 400},
		"no state":          {"GET", cbHost, "/callback?code=abc", 400},
		"empty both":        {"GET", cbHost, "/callback?state=", 400},
		"another host name": {"GET", "evil.example.org:4000", "/callback?code=abc&state=good", 404},
		"another port":      {"GET", "127.0.0.1:4001", "/callback?code=abc&state=good", 404},
		"another path":      {"GET", cbHost, "/other?code=abc&state=good", 404},
		"POST":              {"POST", cbHost, "/callback?code=abc&state=good", 404},
	}
	for name, c := range refused {
		t.Run(name, func(t *testing.T) {
			cb := newCallback(cbHost, "good")
			if w := serveCallback(t, cb, c.method, c.host, c.target); w.Code != c.code {
				t.Errorf("answered %d, want %d", w.Code, c.code)
			}
			if len(cb.result) != 0 {
				t.Error("a result was delivered")
			}
		})
	}
}

func TestCallback_AnErrorFromTheIssuer(t *testing.T) {
	cb := newCallback(cbHost, "good")
	w := serveCallback(t, cb, "GET", cbHost, "/callback?error=access_denied&state=good")
	if w.Code != 400 || strings.Contains(w.Body.String(), "access_denied") {
		t.Errorf("code %d body %q: the page must not echo what the network sent", w.Code, w.Body.String())
	}
	if r := <-cb.result; r.err == nil || !strings.Contains(r.err.Error(), "access_denied") {
		t.Errorf("result %+v", r)
	}
}

func TestCallback_NoCode(t *testing.T) {
	cb := newCallback(cbHost, "good")
	serveCallback(t, cb, "GET", cbHost, "/callback?state=good")
	if r := <-cb.result; r.err == nil {
		t.Error("no error for a callback without a code")
	}
}

func TestCallbackListensOnLoopbackOnly(t *testing.T) {
	s := oidctest.New(t)
	var out bytes.Buffer
	redirect := make(chan string, 1)
	open := func(u string) error {
		parsed, _ := url.Parse(u)
		redirect <- parsed.Query().Get("redirect_uri")
		return errors.New("no browser here")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = (&Login{Out: &out, Open: open, Cache: testCache(t)}).Run(ctx, testIssuer(s, "kmctl"))
	}()
	got := <-redirect
	u, _ := url.Parse(got)
	if u.Hostname() != "127.0.0.1" {
		t.Errorf("redirect host %q", u.Hostname())
	}
	cancel()
	<-done
}
