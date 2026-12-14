package oidcauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// ErrNotSignedIn means there is no usable sign-in: none saved, or it expired and could not be
// refreshed. The person runs kubectl kmoot login.
var ErrNotSignedIn = errors.New("not signed in")

// expirySkew is how long before an ID token expires kmoot stops sending it, so it does not
// expire on the way to the door.
const expirySkew = 30 * time.Second

// scopes kmoot asks for. The cross-client scope is added when the door's audience is not
// kmoot's own client id.
var baseScopes = []string{oidc.ScopeOpenID, "profile", "email", "groups", oidc.ScopeOfflineAccess}

// CrossClientScope is the scope (Dex's, and the de facto standard) that asks the issuer for
// an ID token that names another client as its audience.
func CrossClientScope(audience string) string {
	return "audience:server:client_id:" + audience
}

// connection is an issuer discovered: the OAuth client and the ID token verifier for the door's audience.
type connection struct {
	cfg      *oauth2.Config
	verifier *oidc.IDTokenVerifier
	ctx      context.Context
}

func (i *Issuer) connect(ctx context.Context) (*connection, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	hc, err := i.HTTPClient()
	if err != nil {
		return nil, err
	}
	ctx = oidc.ClientContext(ctx, hc)
	p, err := oidc.NewProvider(ctx, i.URL)
	if err != nil {
		return nil, fmt.Errorf("reach the issuer %s: %w", i.URL, safeError(err))
	}
	var doc struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if err := p.Claims(&doc); err != nil {
		return nil, fmt.Errorf("read the issuer's discovery document: %w", safeError(err))
	}
	if err := requireSecureEndpoints(p.Endpoint(), doc.JWKSURL); err != nil {
		return nil, err
	}
	scopes := append([]string(nil), baseScopes...)
	if i.Audience != i.ClientID {
		scopes = append(scopes, CrossClientScope(i.Audience))
	}
	return &connection{
		ctx: ctx,
		cfg: &oauth2.Config{
			ClientID: i.ClientID, // a public client: no secret
			Endpoint: p.Endpoint(),
			Scopes:   scopes,
		},
		verifier: p.Verifier(&oidc.Config{ClientID: i.Audience}),
	}, nil
}

// idTokenFrom verifies the ID token in a token response: signature, issuer, the door's audience, and times.
func (c *connection) idTokenFrom(tok *oauth2.Token, nonce string) (string, *oidc.IDToken, error) {
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return "", nil, errors.New("the issuer returned no ID token (a first sign-in needs the openid scope; a refresh may need the issuer to return one)")
	}
	idt, err := c.verifier.Verify(c.ctx, raw)
	if err != nil {
		return "", nil, fmt.Errorf("the issuer's ID token is not acceptable to the crew's door: %w", safeError(err))
	}
	if nonce != "" && idt.Nonce != nonce {
		return "", nil, errors.New("the ID token's nonce does not match this sign-in")
	}
	return raw, idt, nil
}

// requireSecureEndpoints refuses a discovery document that sends the person's code or refresh
// token to an address that is not https, whatever scheme the issuer's own URL has.
func requireSecureEndpoints(e oauth2.Endpoint, jwksURL string) error {
	for _, ep := range []struct{ name, url string }{
		{"authorization", e.AuthURL}, {"token", e.TokenURL}, {"device authorization", e.DeviceAuthURL}, {"signing keys", jwksURL},
	} {
		if ep.url != "" && !secureURL(ep.url) {
			return fmt.Errorf("the issuer's %s endpoint is not https", ep.name)
		}
	}
	return nil
}

// maxErrorText bounds what is shown of anything a server sent.
const maxErrorText = 200

// safeError keeps an error from the OAuth libraries free of anything a server echoed back: a
// RetrieveError and a failed discovery carry the response body. What is left is the status, the
// OAuth error code, or the text of a local failure, with control characters removed.
func safeError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) && re.Response != nil {
		if re.ErrorCode != "" {
			return fmt.Errorf("the issuer answered %s: %s", statusLine(re.Response), cleanText(re.ErrorCode))
		}
		return fmt.Errorf("the issuer answered %s", statusLine(re.Response))
	}
	return errors.New(cleanText(err.Error()))
}

// statusLine is the status code and its standard text; the issuer's own reason phrase is not shown.
func statusLine(r *http.Response) string {
	return fmt.Sprintf("%d %s", r.StatusCode, http.StatusText(r.StatusCode))
}

// cleanText drops control characters (a terminal escape sequence among them) and cuts the text short.
func cleanText(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			r = ' '
		}
		if len(out) >= maxErrorText {
			return string(out) + "..."
		}
		out = append(out, r)
	}
	return string(out)
}
