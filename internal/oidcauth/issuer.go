// Package oidcauth signs a person in through a crew's OpenID Connect issuer and keeps
// the ID token for the crew's door. The token goes to the discussion gateway only,
// never to the Kubernetes API server: Kubernetes does not see the person.
package oidcauth

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// DefaultClientID is the OIDC client id of the CLI at the issuer (it keeps the name kmctl, which issuers already register): a public client, so it holds no secret.
const DefaultClientID = "kmctl"

// Issuer is what kmoot needs to sign a person in and to use the token at a crew's door.
type Issuer struct {
	// URL is the issuer's URL, exactly as in the tokens' iss claim.
	URL string
	// ClientID is kmoot's client at the issuer.
	ClientID string
	// Audience is the client id the door requires in the token's aud claim. It is the
	// ClientID when the door trusts kmoot's own client, and another client's id when the
	// issuer issues cross-client tokens.
	Audience string
	// CABundle is PEM certificates that sign the issuer's TLS certificate, added to the
	// system roots.
	CABundle string
}

// Overrides are the flags that replace what the Moot says.
type Overrides struct {
	IssuerURL string
	ClientID  string
}

// Access is what a Moot's spec.door.access says that kmoot needs.
type Access struct {
	// Issuer is nil when the Moot has no oidc block and no override was given.
	Issuer *Issuer
	// TokenReview is whether the door also accepts a Kubernetes token (the default).
	TokenReview bool
}

// AccessFromMoot reads spec.door.access of a Moot, which decides who may ask every crew of its
// namespace. A nil Moot (a namespace that has none, or one that could not be read) yields only the
// overrides and the built-in defaults: Kubernetes tokens are checked and there is no issuer.
func AccessFromMoot(moot *unstructured.Unstructured, o Overrides) Access {
	a := Access{TokenReview: true}
	var oidc map[string]any
	if moot != nil {
		if access, ok, _ := unstructured.NestedMap(moot.Object, "spec", "door", "access"); ok {
			if v, found, _ := unstructured.NestedBool(access, "tokenReview"); found {
				a.TokenReview = v
			}
			oidc, _, _ = unstructured.NestedMap(access, "oidc")
		}
	}
	str := func(key string) string { s, _, _ := unstructured.NestedString(oidc, key); return s }
	if str("issuerURL") == "" && o.IssuerURL == "" {
		return a
	}
	iss := &Issuer{
		URL:      firstNonEmpty(o.IssuerURL, str("issuerURL")),
		ClientID: firstNonEmpty(o.ClientID, DefaultClientID),
	}
	// The Moot's audience and CA bundle belong to the Moot's issuer, not to one the flag names instead.
	if iss.URL == str("issuerURL") {
		iss.Audience, iss.CABundle = str("audience"), str("caBundle")
	}
	if iss.Audience == "" {
		iss.Audience = iss.ClientID
	}
	a.Issuer = iss
	return a
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// Validate refuses an issuer URL that could send a person's credentials in clear text:
// only https, or http on a loopback address (a local test issuer).
func (i *Issuer) Validate() error {
	if _, err := url.Parse(i.URL); err != nil {
		return fmt.Errorf("the issuer URL %q is not a URL", i.URL)
	}
	if !secureURL(i.URL) {
		return fmt.Errorf("the issuer URL %q must be https", i.URL)
	}
	if i.ClientID == "" || i.Audience == "" {
		return errors.New("the issuer needs a client id and an audience")
	}
	return nil
}

// secureURL reports whether a person's credentials may go to the address: https, or http on a
// loopback address (a local test issuer).
func secureURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u.Hostname()))
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkRedirect lets a request follow at most ten redirects, each to https (or loopback http) and
// none to another host than the one first asked, so the person's code or refresh token is not sent on.
func checkRedirect(req *http.Request, via []*http.Request) error {
	switch {
	case len(via) >= 10:
		return errors.New("the issuer redirected too many times")
	case !secureURL(req.URL.String()):
		return errors.New("the issuer redirected to an address that is not https")
	case len(via) > 0 && req.URL.Host != via[0].URL.Host:
		return errors.New("the issuer redirected to another host")
	}
	return nil
}

// Key names the cache entry: one per issuer, client and audience, so a token made for one
// audience is never read back for another. Every crew that names the same issuer and audience
// shares the sign-in, as every client of one OIDC provider does; the token is for that audience's
// door, so ask only crews whose author you trust with it.
func (i *Issuer) Key() string {
	sum := sha256.Sum256([]byte(i.URL + "\n" + i.ClientID + "\n" + i.Audience))
	return hex.EncodeToString(sum[:16])
}

// HTTPClient trusts the system roots and the issuer's CA bundle, and gives up on a
// request that does not finish.
func (i *Issuer) HTTPClient() (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if i.CABundle != "" && !pool.AppendCertsFromPEM([]byte(i.CABundle)) {
		return nil, errors.New("the crew's oidc caBundle holds no certificate")
	}
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{
		Transport: tr,
		Timeout:   30 * time.Second,
		// An https issuer never sends the person's code or refresh token over clear text, even by a redirect.
		CheckRedirect: checkRedirect,
	}, nil
}
