package oidcauth

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func mootWith(access map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"door": map[string]any{"access": access}},
	}}
}

// crewWithOldAccess is a Crew from before the door moved up: its access block is not read.
func crewWithOldAccess(access map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"discussion": map[string]any{"access": access}},
	}}
}

func oidcBlock() map[string]any {
	return map[string]any{"oidc": map[string]any{
		"issuerURL": "https://dex.example.org/dex", "audience": "door", "usernameClaim": "email", "caBundle": "PEM",
	}}
}

func TestAccessFromMoot_ReadsTheOIDCBlock(t *testing.T) {
	a := AccessFromMoot(mootWith(oidcBlock()), Overrides{})
	if a.Issuer == nil {
		t.Fatal("no issuer")
	}
	want := Issuer{URL: "https://dex.example.org/dex", ClientID: "kmctl", Audience: "door", CABundle: "PEM"}
	if *a.Issuer != want {
		t.Errorf("issuer = %+v, want %+v", *a.Issuer, want)
	}
	if !a.TokenReview {
		t.Error("tokenReview is on by default")
	}
}

func TestAccessFromMoot_TokenReviewOff(t *testing.T) {
	b := oidcBlock()
	b["tokenReview"] = false
	if AccessFromMoot(mootWith(b), Overrides{}).TokenReview {
		t.Error("tokenReview: false was ignored")
	}
}

func TestAccessFromMoot_NoOIDCBlock(t *testing.T) {
	for name, crew := range map[string]*unstructured.Unstructured{
		"no door":      {Object: map[string]any{"spec": map[string]any{}}},
		"access {}":    mootWith(map[string]any{}),
		"unreadable":   nil,
		"a crew's own": crewWithOldAccess(oidcBlock()),
	} {
		if a := AccessFromMoot(crew, Overrides{}); a.Issuer != nil || !a.TokenReview {
			t.Errorf("%s: got %+v, want no issuer and tokenReview", name, a)
		}
	}
}

func TestAccessFromMoot_FlagsOverride(t *testing.T) {
	a := AccessFromMoot(mootWith(oidcBlock()), Overrides{IssuerURL: "https://other.example.org", ClientID: "mine"})
	if a.Issuer.URL != "https://other.example.org" || a.Issuer.ClientID != "mine" {
		t.Errorf("got %+v", *a.Issuer)
	}
	if a.Issuer.Audience != "mine" || a.Issuer.CABundle != "" {
		t.Errorf("the Moot's audience and CA bundle belong to its own issuer: %+v", *a.Issuer)
	}
	same := AccessFromMoot(mootWith(oidcBlock()), Overrides{IssuerURL: "https://dex.example.org/dex", ClientID: "mine"})
	if same.Issuer.Audience != "door" || same.Issuer.CABundle != "PEM" {
		t.Errorf("a flag that names the Moot's own issuer keeps its audience and bundle: %+v", *same.Issuer)
	}
}

func TestAccessFromMoot_FlagsAloneNeedNoMoot(t *testing.T) {
	a := AccessFromMoot(nil, Overrides{IssuerURL: "https://other.example.org", ClientID: "mine"})
	if a.Issuer == nil || a.Issuer.Audience != "mine" {
		t.Errorf("without a Moot the audience is the client id: %+v", a.Issuer)
	}
}

func TestIssuerValidate(t *testing.T) {
	cases := map[string]struct {
		url string
		ok  bool
	}{
		"https":             {"https://dex.example.org/dex", true},
		"http on loopback":  {"http://127.0.0.1:5556", true},
		"http on localhost": {"http://localhost:5556", true},
		"http elsewhere":    {"http://dex.example.org", false},
		"not a url":         {"::", false},
		"no scheme":         {"dex.example.org", false},
		"javascript scheme": {"javascript://x", false},
	}
	for name, c := range cases {
		err := (&Issuer{URL: c.url, ClientID: "kmctl", Audience: "kmctl"}).Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", name, err, c.ok)
		}
	}
	if (&Issuer{URL: "https://x.example.org"}).Validate() == nil {
		t.Error("an issuer with no client id is not valid")
	}
}

func TestIssuerKeyIsPerIssuerClientAndAudience(t *testing.T) {
	base := Issuer{URL: "https://a", ClientID: "c", Audience: "d"}
	seen := map[string]bool{base.Key(): true}
	for _, v := range []Issuer{{URL: "https://b", ClientID: "c", Audience: "d"}, {URL: "https://a", ClientID: "x", Audience: "d"}, {URL: "https://a", ClientID: "c", Audience: "y"}} {
		if seen[v.Key()] {
			t.Errorf("%+v shares a key", v)
		}
		seen[v.Key()] = true
	}
}

func TestHTTPClientRefusesABundleWithNoCertificate(t *testing.T) {
	if _, err := (&Issuer{CABundle: "not pem"}).HTTPClient(); err == nil {
		t.Error("a bundle with no certificate was accepted")
	}
	if _, err := (&Issuer{}).HTTPClient(); err != nil {
		t.Error(err)
	}
}
