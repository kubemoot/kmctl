package oidcauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// LoginTimeout is how long a person has to finish signing in.
const LoginTimeout = 5 * time.Minute

// Login signs a person in.
type Login struct {
	// Out receives the URL to open, and the code for the device flow.
	Out io.Writer
	// Open opens a URL in the person's browser; nil, or a failure, leaves the printed URL.
	Open func(url string) error
	// Device uses the device authorization flow, for a machine without a browser.
	Device bool
	// Cache keeps the result.
	Cache *Cache
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Result is who signed in.
type Result struct {
	// Subject is the person's sub claim; Email their email claim when there is one.
	Subject, Email string
	Expiry         time.Time
}

// Run signs the person in and saves the sign-in.
func (l *Login) Run(ctx context.Context, iss *Issuer) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, LoginTimeout)
	defer cancel()
	conn, err := iss.connect(ctx)
	if err != nil {
		return nil, err
	}
	var tok *oauth2.Token
	var nonce string
	if l.Device {
		tok, err = l.deviceFlow(conn)
	} else {
		tok, nonce, err = l.codeFlow(conn)
	}
	if err != nil {
		return nil, err
	}
	raw, idt, err := conn.idTokenFrom(tok, nonce)
	if err != nil {
		return nil, err
	}
	var claims struct {
		Email string `json:"email"`
	}
	_ = idt.Claims(&claims)
	if err := l.Cache.Save(iss, NewEntry(iss, raw, tok.RefreshToken, idt.Expiry)); err != nil {
		return nil, err
	}
	return &Result{Subject: idt.Subject, Email: claims.Email, Expiry: idt.Expiry}, nil
}

// codeFlow is the authorization code flow with PKCE on a loopback redirect: the listener
// binds 127.0.0.1 only, the redirect names that address and the port the OS chose, and the
// callback is accepted once, for the state this sign-in made.
func (l *Login) codeFlow(conn *connection) (*oauth2.Token, string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, "", fmt.Errorf("listen on the loopback address for the sign-in redirect: %w", err)
	}
	defer func() { _ = ln.Close() }()
	cfg := *conn.cfg
	host := ln.Addr().String()
	cfg.RedirectURL = "http://" + host + "/callback"

	state, nonce, verifier := randomString(), randomString(), oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidcNonce(nonce))

	cb := newCallback(host, state)
	srv := &http.Server{Handler: cb, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		// Let the browser finish reading its answer before the listener closes.
		sctx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = srv.Shutdown(sctx)
	}()

	l.announce(authURL)
	code, err := cb.wait(conn.ctx)
	if err != nil {
		return nil, "", err
	}
	tok, err := cfg.Exchange(conn.ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, "", fmt.Errorf("exchange the sign-in code: %w", safeError(err))
	}
	return tok, nonce, nil
}

func oidcNonce(n string) oauth2.AuthCodeOption { return oauth2.SetAuthURLParam("nonce", n) }

func (l *Login) announce(authURL string) {
	msg := "Open this address in a browser to sign in:"
	if l.Open != nil && l.Open(authURL) == nil {
		msg = "Opened your browser to sign in. If it did not open, visit:"
	}
	_, _ = fmt.Fprintln(l.Out, msg)
	_, _ = fmt.Fprintln(l.Out, authURL)
}

// deviceFlow is the device authorization flow, when the issuer advertises it.
func (l *Login) deviceFlow(conn *connection) (*oauth2.Token, error) {
	if conn.cfg.Endpoint.DeviceAuthURL == "" {
		return nil, errors.New("the issuer does not advertise a device authorization endpoint; sign in without --device")
	}
	da, err := conn.cfg.DeviceAuth(conn.ctx)
	if err != nil {
		return nil, fmt.Errorf("start the device sign-in: %w", safeError(err))
	}
	if !secureURL(da.VerificationURI) || (da.VerificationURIComplete != "" && !secureURL(da.VerificationURIComplete)) {
		return nil, errors.New("the issuer's device sign-in address is not https")
	}
	if da.VerificationURIComplete != "" {
		_, _ = fmt.Fprintf(l.Out, "Open this address on any device to sign in:\n%s\n", cleanText(da.VerificationURIComplete))
	} else {
		_, _ = fmt.Fprintf(l.Out, "Open %s on any device and enter the code %s\n", cleanText(da.VerificationURI), cleanText(da.UserCode))
	}
	tok, err := conn.cfg.DeviceAccessToken(conn.ctx, da)
	if err != nil {
		return nil, fmt.Errorf("finish the device sign-in: %w", safeError(err))
	}
	return tok, nil
}

func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS has no randomness: nothing safe can follow
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// callback receives the issuer's redirect. It answers one request that carries the state this
// sign-in made, on the loopback host it was given, and refuses everything else.
type callback struct {
	host, state string
	once        sync.Once
	result      chan callbackResult
}

type callbackResult struct {
	code string
	err  error
}

func newCallback(host, state string) *callback {
	return &callback{host: host, state: state, result: make(chan callbackResult, 1)}
}

func (c *callback) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	// A request for another host name is a rebound DNS name, not the issuer's redirect.
	if r.Host != c.host || r.URL.Path != "/callback" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(c.state)) != 1 {
		http.Error(w, "This sign-in was not started by kmctl. Close this window.", http.StatusBadRequest)
		return
	}
	res := callbackResult{code: q.Get("code")}
	switch {
	case q.Get("error") != "":
		res = callbackResult{err: fmt.Errorf("the issuer refused the sign-in: %s", sanitize(q.Get("error")))}
	case res.code == "":
		res = callbackResult{err: errors.New("the issuer's redirect carried no code")}
	}
	accepted := false
	c.once.Do(func() { c.result <- res; accepted = true })
	if !accepted {
		http.Error(w, "This sign-in was already finished. Close this window.", http.StatusConflict)
		return
	}
	if res.err != nil {
		http.Error(w, "Sign-in failed. Return to kmctl.", http.StatusBadRequest)
		return
	}
	_, _ = io.WriteString(w, "Signed in. You can close this window and return to kmctl.\n")
}

func (c *callback) wait(ctx context.Context) (string, error) {
	select {
	case r := <-c.result:
		return r.code, r.err
	case <-ctx.Done():
		return "", errors.New("the sign-in was not finished in time")
	}
}

// sanitize quotes a value from the network before it is shown.
func sanitize(s string) string {
	if len(s) > 80 {
		s = s[:80]
	}
	return strconv.Quote(url.QueryEscape(s))
}
