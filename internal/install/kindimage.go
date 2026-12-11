package install

import (
	"context"
	"regexp"
)

// kindNodeImages is the node image each kind release boots by default (kind pins one per release).
var kindNodeImages = map[string]string{
	"0.31": "kindest/node:v1.35.0",
	"0.32": "kindest/node:v1.36.1",
	"0.33": "kindest/node:v1.37.0",
}

var kindVersionRe = regexp.MustCompile(`kind v?(\d+\.\d+)\.\d+`)

// KindNodeImage names the image a new kind cluster boots from: kind's default for the installed kind
// release when kmctl knows it, else a plain statement that kind picks its default.
func (d *Deps) KindNodeImage(ctx context.Context) string {
	out, err := d.Run.Run(ctx, "", toolKind, "version")
	if err == nil {
		if m := kindVersionRe.FindStringSubmatch(out); m != nil {
			if image, ok := kindNodeImages[m[1]]; ok {
				return image
			}
			return "kind's default node image (kindest/node) for kind " + m[1]
		}
	}
	return "kind's default node image (kindest/node)"
}
