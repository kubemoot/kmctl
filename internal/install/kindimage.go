package install

import (
	"context"
	"fmt"
	"regexp"
)

// kindNodeImages is the node image each kind release boots by default (kind pins one per release).
var kindNodeImages = map[string]string{
	"0.31": "kindest/node:v1.35.0",
	"0.32": "kindest/node:v1.36.1",
	"0.33": "kindest/node:v1.37.0",
}

var kindVersionRe = regexp.MustCompile(`kind v?(\d+\.\d+)\.\d+`)

// kindRelease is the installed kind's release ("0.33"), or "" when kind does not say.
func (d *Deps) kindRelease(ctx context.Context) string {
	if out, err := d.Run.Run(ctx, "", toolKind, "version"); err == nil {
		if m := kindVersionRe.FindStringSubmatch(out); m != nil {
			return m[1]
		}
	}
	return ""
}

// KindNodeImage names the image a new kind cluster boots from: kind's default for the installed kind
// release when kmctl knows it, else a plain statement that kind picks its default.
func (d *Deps) KindNodeImage(ctx context.Context) string {
	release := d.kindRelease(ctx)
	if image, ok := kindNodeImages[release]; ok {
		return image
	}
	if release != "" {
		return "kind's default node image (kindest/node) for kind " + release
	}
	return "kind's default node image (kindest/node)"
}

var k8sVersionRe = regexp.MustCompile(`v\d+\.\d+\.\d+`)

// KindKubernetes is the Kubernetes row of a new kind cluster: "v1.37.0 (kind 0.33, kindest/node:v1.37.0)", or
// whose default it is when kmctl does not know the image of the installed kind.
func (d *Deps) KindKubernetes(ctx context.Context) string {
	release := d.kindRelease(ctx)
	image, ok := kindNodeImages[release]
	switch {
	case ok:
		return fmt.Sprintf("%s (kind %s, %s)", k8sVersionRe.FindString(image), release, image)
	case release != "":
		return "kind's default for kind " + release
	}
	return "kind's default node image"
}
