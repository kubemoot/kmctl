package install

import (
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/testing/ca"
)

const goodSigner = "https://github.com/kubemoot/kubemoot/.github/workflows/publish-release.yaml@refs/heads/main"

func TestVerifyEntity(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	expect(t, err == nil, "virtual sigstore: %v", err)
	sums := []byte("abc  installer-manifests.tar.gz\n")
	cases := map[string]struct {
		identity, issuer string
		artifact         []byte
		ok               bool
	}{
		"the Publish Release workflow verifies":       {goodSigner, signerIssuer, sums, true},
		"a feature branch ref is refused":             {strings.Replace(goodSigner, "heads/main", "heads/agent/x", 1), signerIssuer, sums, false},
		"a ref that only starts with main is refused": {goodSigner + "-evil", signerIssuer, sums, false},
		"a tag ref of the workflow is refused":        {strings.Replace(goodSigner, "heads/main", "tags/operator-chart-v1.0.0", 1), signerIssuer, sums, false},
		"another workflow is refused":                 {strings.Replace(goodSigner, "publish-release", "other", 1), signerIssuer, sums, false},
		"another repository is refused":               {strings.Replace(goodSigner, "kubemoot/kubemoot", "evil/kubemoot", 1), signerIssuer, sums, false},
		"another issuer is refused":                   {goodSigner, "https://accounts.example.com", sums, false},
		"a signature over other bytes is refused":     {goodSigner, signerIssuer, []byte("tampered\n"), false},
	}
	for name, c := range cases {
		entity, err := vs.Sign(c.identity, c.issuer, sums)
		expect(t, err == nil, "%s: sign: %v", name, err)
		err = verifyEntity(vs, entity, c.artifact, false)
		expect(t, (err == nil) == c.ok, "%s: err = %v", name, err)
	}
}

func TestSigstoreVerifierRefusesANonBundle(t *testing.T) {
	v := &SigstoreVerifier{}
	err := v.Verify([]byte("x"), []byte("not json"))
	expect(t, err != nil && strings.Contains(err.Error(), "not a Sigstore bundle"), "err = %v", err)
}

// A candidate's checksums are signed by the same Publish Release job on main, so the pinned identity and issuer
// are the ones a final uses, and a candidate signed any other way is refused.
func TestCandidateSignerIsTheSameAsAFinals(t *testing.T) {
	expect(t, signerIdentity == "https://github.com/kubemoot/kubemoot/.github/workflows/publish-release.yaml@refs/heads/main", "identity %q", signerIdentity)
	expect(t, signerIssuer == "https://token.actions.githubusercontent.com", "issuer %q", signerIssuer)
	expect(t, goodSigner == signerIdentity, "the test's good signer drifted from the pinned identity")
	_, isReal := RealDeps(nil).Verifier.(*SigstoreVerifier)
	expect(t, isReal, "the real install does not verify with the Sigstore verifier")
	vs, err := ca.NewVirtualSigstore()
	expect(t, err == nil, "virtual sigstore: %v", err)
	sums := []byte("abc  installer-manifests.tar.gz\n")
	for name, c := range map[string]struct {
		identity, issuer string
		ok               bool
	}{
		"a candidate signed by Publish Release on main verifies": {signerIdentity, signerIssuer, true},
		"a candidate signed on its rc tag ref is refused":        {strings.Replace(signerIdentity, "heads/main", "tags/operator-chart-v0.98.0-rc.66", 1), signerIssuer, false},
		"a candidate signed from a branch is refused":            {strings.Replace(signerIdentity, "heads/main", "heads/agent/rc", 1), signerIssuer, false},
		"a candidate signed by another issuer is refused":        {signerIdentity, "https://accounts.example.com", false},
	} {
		entity, err := vs.Sign(c.identity, c.issuer, sums)
		expect(t, err == nil, "%s: sign: %v", name, err)
		err = verifyEntity(vs, entity, sums, false)
		expect(t, (err == nil) == c.ok, "%s: err = %v", name, err)
	}
}
