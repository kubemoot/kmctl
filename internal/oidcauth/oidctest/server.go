// Package oidctest is a small OpenID Connect issuer for tests: discovery, signing keys,
// an authorization endpoint that checks PKCE, a token endpoint with the code and refresh
// grants, and the device flow. It stands in for Dex where a test must not need a cluster.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Server is the issuer. Set the exported fields before the first request.
type Server struct {
	*httptest.Server
	// ClientID is the one public client the issuer knows.
	ClientID string
	// TrustedPeer is the one client whose audience a cross-client scope may name.
	TrustedPeer string
	// Subject and Email are the claims of the person who signs in.
	Subject, Email string
	// TTL is how long an ID token lives; zero is an hour.
	TTL time.Duration
	// NoRefreshToken makes the issuer issue no refresh token.
	NoRefreshToken bool
	// RefuseRefresh makes the refresh grant fail with invalid_grant.
	RefuseRefresh bool
	// WrongState makes the authorization endpoint redirect with a state the client did not send.
	WrongState bool
	// RefreshStatus, when set, is the HTTP status the refresh grant answers with, with an empty body.
	RefreshStatus int
	// WrongNonce makes the ID token carry another nonce than the request's.
	WrongNonce bool
	// IssuerClaim, when set, is the iss claim of ID tokens, instead of the issuer's URL.
	IssuerClaim string
	// AuthEndpoint, when set, is the authorization endpoint discovery advertises.
	AuthEndpoint string
	// DeviceURI and DeviceUserCode, when set, are what the device endpoint answers with.
	DeviceURI, DeviceUserCode string
	// DiscoveryBody, when set, is served with status 500 instead of the discovery document.
	DiscoveryBody string
	// JWKSURI, when set, is the signing key address discovery advertises.
	JWKSURI string
	// NoIDTokenOnRefresh makes the refresh grant answer with no ID token.
	NoIDTokenOnRefresh bool
	// NoDevice leaves the device endpoint out of discovery.
	NoDevice bool

	key *rsa.PrivateKey

	mu       sync.Mutex
	codes    map[string]authz
	refresh  map[string]authz
	issued   int
	Requests []Request
}

type authz struct {
	challenge, nonce, redirect, audience string
}

// Request is what the token endpoint was asked, with no values kept: the grant and the
// names of the form fields.
type Request struct {
	Grant string
	Form  url.Values
}

// New starts an issuer and stops it when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		ClientID: "kmctl", TrustedPeer: "door", Subject: "alice-sub", Email: "alice@example.org",
		key: key, codes: map[string]authz{}, refresh: map[string]authz{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("/keys", s.keys)
	mux.HandleFunc("/auth", s.auth)
	mux.HandleFunc("/token", s.token)
	mux.HandleFunc("/device/code", s.deviceCode)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// NewTLS is New over https with a certificate nothing trusts but CAPEM.
func NewTLS(t *testing.T) *Server {
	t.Helper()
	s := New(t)
	s.Close()
	srv := httptest.NewUnstartedServer(s.Config.Handler)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	s.Server = srv
	return s
}

// CAPEM is the certificate of an issuer made by NewTLS.
func (s *Server) CAPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
}

func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	if s.DiscoveryBody != "" {
		http.Error(w, s.DiscoveryBody, http.StatusInternalServerError)
		return
	}
	doc := map[string]any{
		"issuer": s.URL, "authorization_endpoint": firstNonEmpty(s.AuthEndpoint, s.URL+"/auth"), "token_endpoint": s.URL + "/token",
		"jwks_uri": firstNonEmpty(s.JWKSURI, s.URL+"/keys"), "id_token_signing_alg_values_supported": []string{algRS256},
		"response_types_supported": []string{responseTypeCode}, "subject_types_supported": []string{"public"},
	}
	if !s.NoDevice {
		doc["device_authorization_endpoint"] = s.URL + "/device/code"
	}
	writeJSON(w, doc)
}

func (s *Server) keys(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": algRS256, "use": "sig", "kid": "k1",
		"n": b64(s.key.N.Bytes()), "e": b64(big.NewInt(int64(s.key.E)).Bytes()),
	}}})
}

// auth is the authorization endpoint: it is what the person's browser reaches. It signs the
// person in at once and redirects to the client's redirect_uri.
func (s *Server) auth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, ok := s.checkAuthRequest(q)
	if !ok {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	audience, trusted := s.audienceFor(q.Get("scope"))
	if !trusted {
		redirectWith(w, r, redirect, url.Values{"error": {"invalid_scope"}, "state": {q.Get("state")}})
		return
	}
	code := randomID()
	s.mu.Lock()
	s.codes[code] = authz{q.Get("code_challenge"), q.Get("nonce"), redirect.String(), audience}
	s.mu.Unlock()
	state := q.Get("state")
	if s.WrongState {
		state = "not-the-state-kmctl-sent"
	}
	redirectWith(w, r, redirect, url.Values{paramCode: {code}, "state": {state}})
}

// checkAuthRequest is the issuer's check of an authorization request: its client, PKCE, state,
// and a redirect to the loopback callback.
func (s *Server) checkAuthRequest(q url.Values) (*url.URL, bool) {
	if q.Get("client_id") != s.ClientID || q.Get("response_type") != responseTypeCode ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		return nil, false
	}
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Hostname() != "127.0.0.1" || redirect.Path != "/callback" {
		return nil, false
	}
	return redirect, true
}

func redirectWith(w http.ResponseWriter, r *http.Request, to *url.URL, v url.Values) {
	u := *to
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// audienceFor is the aud the scopes ask for: the client itself, or a trusted peer through the
// cross-client scope.
func (s *Server) audienceFor(scope string) (string, bool) {
	for _, sc := range strings.Fields(scope) {
		if peer, ok := strings.CutPrefix(sc, "audience:server:client_id:"); ok {
			return peer, peer == s.TrustedPeer
		}
	}
	return s.ClientID, true
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, "invalid_request")
		return
	}
	form := r.PostForm
	s.mu.Lock()
	s.Requests = append(s.Requests, Request{Grant: form.Get("grant_type"), Form: form})
	s.mu.Unlock()
	if form.Get("client_id") != s.ClientID && !s.basicClient(r) {
		oauthError(w, "invalid_client")
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		s.codeGrant(w, form)
	case "refresh_token":
		s.refreshGrant(w, form)
	case "urn:ietf:params:oauth:grant-type:device_code":
		s.issue(w, authz{audience: s.ClientID})
	default:
		oauthError(w, "unsupported_grant_type")
	}
}

func (s *Server) basicClient(r *http.Request) bool {
	id, _, ok := r.BasicAuth()
	return ok && id == s.ClientID
}

func (s *Server) codeGrant(w http.ResponseWriter, form url.Values) {
	s.mu.Lock()
	a, ok := s.codes[form.Get(paramCode)]
	delete(s.codes, form.Get(paramCode)) // a code works once
	s.mu.Unlock()
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if !ok || b64(sum[:]) != a.challenge || form.Get("redirect_uri") != a.redirect {
		oauthError(w, "invalid_grant")
		return
	}
	s.issue(w, a)
}

func (s *Server) refreshGrant(w http.ResponseWriter, form url.Values) {
	s.mu.Lock()
	a, ok := s.refresh[form.Get("refresh_token")]
	delete(s.refresh, form.Get("refresh_token")) // refresh tokens rotate
	s.mu.Unlock()
	if s.RefreshStatus != 0 {
		w.WriteHeader(s.RefreshStatus)
		return
	}
	if !ok || s.RefuseRefresh {
		oauthError(w, "invalid_grant")
		return
	}
	a.nonce = ""
	if s.NoIDTokenOnRefresh {
		rt := randomID()
		s.mu.Lock()
		s.refresh[rt] = a
		s.mu.Unlock()
		writeJSON(w, map[string]any{"access_token": randomID(), "token_type": "bearer", fieldExpiresIn: 3600, "refresh_token": rt})
		return
	}
	s.issue(w, a)
}

func (s *Server) issue(w http.ResponseWriter, a authz) {
	ttl := s.TTL
	if ttl == 0 {
		ttl = time.Hour
	}
	resp := map[string]any{
		"access_token": randomID(), "token_type": "bearer", fieldExpiresIn: int(ttl.Seconds()),
		"id_token": s.Sign(a.audience, a.nonce, ttl),
	}
	if !s.NoRefreshToken {
		rt := randomID()
		s.mu.Lock()
		s.refresh[rt] = a
		s.mu.Unlock()
		resp["refresh_token"] = rt
	}
	writeJSON(w, resp)
}

// Sign makes an ID token for the person, with the given audience.
func (s *Server) Sign(audience, nonce string, ttl time.Duration) string {
	s.mu.Lock()
	s.issued++
	n := s.issued
	s.mu.Unlock()
	now := time.Now()
	claims := map[string]any{
		"iss": firstNonEmpty(s.IssuerClaim, s.URL), "sub": s.Subject, "aud": audience, "azp": s.ClientID, "email": s.Email,
		"iat": now.Unix(), "exp": now.Add(ttl).Unix(), "jti": fmt.Sprint(n),
	}
	if s.WrongNonce {
		nonce = "a-nonce-nobody-sent"
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	return sign(s.key, claims)
}

func (s *Server) deviceCode(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.PostForm.Get("client_id") != s.ClientID {
		oauthError(w, "invalid_client")
		return
	}
	writeJSON(w, map[string]any{
		"device_code": "dev", "user_code": firstNonEmpty(s.DeviceUserCode, "ABCD-EFGH"), "verification_uri": firstNonEmpty(s.DeviceURI, s.URL+"/device"),
		fieldExpiresIn: 60, "interval": 1,
	})
}

func sign(key *rsa.PrivateKey, claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": algRS256, "typ": "JWT", "kid": "k1"})
	body, _ := json.Marshal(claims)
	signing := b64(header) + "." + b64(body)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signing + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b64(b)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
