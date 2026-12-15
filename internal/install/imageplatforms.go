package install

import (
	"context"
	"fmt"
	"strings"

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

// operatorImageRef is the operator image of the Kubemoot the install is about to put in: the chosen release, or the
// newest published one. It is "" when the images are not in a registry the install can name (a chart on disk, or a
// chart reference that does not say where its images are).
func operatorImageRef(o Options) string {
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
	tag := o.Version
	if tag == "" {
		tag = "latest"
	}
	return fmt.Sprintf("%s/%s:%s", base, operatorImage, tag)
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

// armRefused decides, for a target whose nodes are all arm64, whether to refuse. The registry answers: an operator image
// that lists linux/arm64 goes on silently, one that does not is refused, and an answer that cannot be had (the registry is
// unreachable, or the images are not in one) goes on with a note, since nothing proves the images are amd64 only. With no
// lookup wired the images are taken to be amd64 only.
func (d *Deps) armRefused(ctx context.Context, image string) bool {
	if d.Platforms == nil {
		return true
	}
	if image == "" {
		d.noteArch("could not check whether the Kubemoot images support arm64 (they are not in a registry kmoot can read); going on")
		return false
	}
	platforms, err := d.Platforms(ctx, image)
	if err != nil {
		d.noteArch(fmt.Sprintf("could not check whether %s supports arm64 (%v); going on", image, err))
		return false
	}
	return !listsPlatform(platforms, platformARM64)
}

// listsBoth says whether the operator image runs natively on both architectures, so the emulation and mixed-node
// warnings, which say the images are amd64 only, are not true.
func (d *Deps) listsBoth(ctx context.Context, image string) bool {
	if d.Platforms == nil || image == "" {
		return false
	}
	platforms, err := d.Platforms(ctx, image)
	return err == nil && listsPlatform(platforms, platformARM64) && listsPlatform(platforms, platformAMD64)
}

func (d *Deps) noteArch(text string) {
	if d.Notice != nil {
		d.Notice("Architecture", text)
	}
}
