package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

const (
	defaultImageBase = "ghcr.io/kubemoot"
	operatorImage    = "kubemoot-operator"
	platformARM64    = "linux/arm64"
	platformAMD64    = "linux/amd64"
	chartPathSuffix  = "/charts/kubemoot-operator"
)

// platformLookupTimeout bounds the one registry round trip of the architecture check: a registry that does not answer
// in time is an answer that cannot be had, and the install goes on with a note.
const platformLookupTimeout = 5 * time.Second

// releaseLookupTimeout bounds the anonymous read of the release list that names the version the install pulls.
const releaseLookupTimeout = 5 * time.Second

// PlatformLookup says which platforms (os/arch, as "linux/arm64") the image at ref lists, read from its registry.
type PlatformLookup func(ctx context.Context, ref string) ([]string, error)

// RegistryPlatforms reads the platforms of an image anonymously and read-only: the manifests of an index, or the
// platform in the config of a single image.
func RegistryPlatforms(ctx context.Context, ref string) ([]string, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return nil, err
	}
	desc, err := remote.Get(r, remote.WithContext(ctx), remote.WithAuth(authn.Anonymous))
	if err != nil {
		return nil, err
	}
	if !desc.MediaType.IsIndex() {
		img, err := desc.Image()
		if err != nil {
			return nil, err
		}
		cfg, err := img.ConfigFile()
		if err != nil {
			return nil, err
		}
		return []string{cfg.OS + "/" + cfg.Architecture}, nil
	}
	idx, err := desc.ImageIndex()
	if err != nil {
		return nil, err
	}
	m, err := idx.IndexManifest()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, child := range m.Manifests {
		if child.Platform != nil {
			out = append(out, child.Platform.OS+"/"+child.Platform.Architecture)
		}
	}
	return out, nil
}

// operatorImageRef is the operator image of release version (the tag the install pulls: the chart's release). It is ""
// when version is empty, or when the images are not in a registry the install can name (a chart on disk, or a
// chart reference that does not say where its images are).
func operatorImageRef(o Options, version string) string {
	if version == "" {
		return ""
	}
	base := defaultImageBase
	switch {
	case o.Source != "":
		base = strings.TrimPrefix(strings.TrimRight(o.Source, "/"), "oci://")
	case o.Chart != "":
		ref, ok := strings.CutPrefix(o.Chart, "oci://")
		if !ok || !strings.HasSuffix(ref, chartPathSuffix) {
			return ""
		}
		base = strings.TrimSuffix(ref, chartPathSuffix)
	}
	return fmt.Sprintf("%s/%s:%s", base, operatorImage, version)
}

// listsPlatform says whether the lookup found plat among the platforms.
func listsPlatform(platforms []string, plat string) bool {
	for _, p := range platforms {
		if p == plat {
			return true
		}
	}
	return false
}

// imageFn names the operator image the install pulls, or "" and the reason it cannot be named.
type imageFn func(context.Context) (ref, why string)

const notInARegistry = "the images are not in a registry kmoot can read"

// platformsOf asks the registry once per image and keeps the answer, so the refusal and the warning of one install
// share one round trip. The lookup is bounded by platformLookupTimeout.
func (d *Deps) platformsOf(ctx context.Context, image string) ([]string, error) {
	d.platMu.Lock()
	defer d.platMu.Unlock()
	if r, ok := d.platCache[image]; ok {
		return r.platforms, r.err
	}
	ctx, cancel := context.WithTimeout(ctx, platformLookupTimeout)
	defer cancel()
	platforms, err := d.Platforms(ctx, image)
	if d.platCache == nil {
		d.platCache = map[string]platformAnswer{}
	}
	d.platCache[image] = platformAnswer{platforms, err}
	return platforms, err
}

type platformAnswer struct {
	platforms []string
	err       error
}

// armRefused decides, for a target whose nodes are all arm64, whether to refuse. The registry answers: an operator image
// that lists linux/arm64 goes on silently, one that does not is refused, and an answer that cannot be had (the registry is
// unreachable or too slow, or the images are not in one) goes on with a note, since nothing proves the images are amd64
// only. With no lookup wired the images are taken to be amd64 only. image resolves the operator image when it is needed.
func (d *Deps) armRefused(ctx context.Context, image imageFn) bool {
	if d.Platforms == nil {
		return true
	}
	ref, why := image(ctx)
	if ref == "" {
		d.noteArch("could not check whether the Kubemoot images support arm64 (" + why + "); going on")
		return false
	}
	platforms, err := d.platformsOf(ctx, ref)
	if err != nil {
		d.noteArch(fmt.Sprintf("could not check whether %s supports arm64 (%v); going on", ref, err))
		return false
	}
	return !listsPlatform(platforms, platformARM64)
}

// listsBoth says whether the operator image runs natively on both architectures, so the emulation and mixed-node
// warnings, which say the images are amd64 only, are not true.
func (d *Deps) listsBoth(ctx context.Context, image imageFn) bool {
	if d.Platforms == nil {
		return false
	}
	ref, _ := image(ctx)
	if ref == "" {
		return false
	}
	platforms, err := d.platformsOf(ctx, ref)
	return err == nil && listsPlatform(platforms, platformARM64) && listsPlatform(platforms, platformAMD64)
}

func (d *Deps) noteArch(text string) {
	if d.Notice != nil {
		d.Notice("Architecture", text)
	}
}

// operatorImage is the operator image the install will pull, read once: the release --version names, else the newest
// final release (what the install picks when nobody chooses), from an anonymous, bounded read of the release list.
// It returns "" and the reason when it cannot be named: a chart on disk, GitHub's rate limit (403, 429), or no answer.
func (in *Installer) operatorImage(ctx context.Context) (string, string) {
	if in.imageDone {
		return in.imageRef, in.imageWhy
	}
	in.imageDone = true
	version := in.O.Version
	why := notInARegistry
	if version == "" && in.D.Releases != nil {
		version, why = in.newestFinal(ctx)
	}
	in.imageRef = operatorImageRef(in.O, version)
	if in.imageRef != "" {
		why = ""
	} else if version != "" {
		why = notInARegistry
	}
	in.imageWhy = why
	return in.imageRef, in.imageWhy
}

// newestFinal is the newest final release and, when there is none to name, why.
func (in *Installer) newestFinal(ctx context.Context) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, releaseLookupTimeout)
	defer cancel()
	all, err := in.D.Releases.List(ctx)
	var status *releaseStatusError
	switch {
	case errors.As(err, &status) && status.rateLimited():
		return "", fmt.Sprintf("GitHub rate-limited the anonymous release lookup (%d)", status.Status)
	case err != nil:
		return "", "the newest Kubemoot release could not be read: " + err.Error()
	case len(all) == 0:
		return "", "no Kubemoot release is published"
	}
	return all[0].Version, ""
}
