package install

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// The identity Kubemoot's release files are signed with: the Publish Release workflow of
// kubemoot/kubemoot on refs/heads/main (the only ref it runs on), as GitHub's OIDC issuer certifies it.
// The match is exact: a tag or a feature branch does not verify.
const (
	signerIssuer   = "https://token.actions.githubusercontent.com"
	signerIdentity = "https://github.com/kubemoot/kubemoot/.github/workflows/publish-release.yaml@refs/heads/main"
)

// Verifier checks a Sigstore bundle against the file it signed.
type Verifier interface {
	Verify(artifact, bundleJSON []byte) error
}

// SigstoreVerifier verifies with sigstore-go: certificate chain, transparency log entry and signed
// certificate timestamp, and the pinned signer identity. It needs no cosign. The trusted root is
// fetched (and cached) through the Sigstore TUF repository on first use, unless one is given.
type SigstoreVerifier struct {
	Trusted root.TrustedMaterial // nil: the public-good Sigstore root, fetched on first use

	once sync.Once
	tm   root.TrustedMaterial
	err  error
}

// Verify implements Verifier.
func (v *SigstoreVerifier) Verify(artifact, bundleJSON []byte) error {
	var b bundle.Bundle
	if err := b.UnmarshalJSON(bundleJSON); err != nil {
		return fmt.Errorf("the signature file is not a Sigstore bundle: %w", err)
	}
	v.once.Do(func() {
		v.tm = v.Trusted
		if v.tm == nil {
			v.tm, v.err = root.FetchTrustedRoot()
		}
	})
	if v.err != nil {
		return fmt.Errorf("cannot load the Sigstore trusted root (needs network access to the Sigstore TUF repository): %w", v.err)
	}
	return verifyEntity(v.tm, &b, artifact, true)
}

// verifyEntity is the verification itself, on any signed entity. A real Fulcio certificate carries a
// signed certificate timestamp, which is required (sct); the test CA issues none.
func verifyEntity(tm root.TrustedMaterial, entity verify.SignedEntity, artifact []byte, sct bool) error {
	opts := []verify.VerifierOption{verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1)}
	if sct {
		opts = append(opts, verify.WithSignedCertificateTimestamps(1))
	}
	verifier, err := verify.NewVerifier(tm, opts...)
	if err != nil {
		return err
	}
	id, err := verify.NewShortCertificateIdentity(signerIssuer, "", signerIdentity, "")
	if err != nil {
		return err
	}
	_, err = verifier.Verify(entity, verify.NewPolicy(verify.WithArtifact(bytes.NewReader(artifact)), verify.WithCertificateIdentity(id)))
	return err
}
