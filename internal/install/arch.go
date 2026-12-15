package install

import (
	"context"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// The architectures kmoot tells apart. Whether Kubemoot's images run on arm64 is asked of the registry (imageplatforms.go).
const (
	archAMD64 = "amd64"
	archARM64 = "arm64"

	noteARM64      = "arm64: not supported yet"
	warnEmulation  = "Kubemoot's images are built for amd64; Docker Desktop runs them under emulation (turn on Rosetta in Docker Desktop, Settings, General), which is slower."
	warnMixedNodes = "Kubemoot's images are built for amd64; this cluster has arm64 and amd64 nodes, and the agents need the amd64 nodes."
)

// normArch names an architecture the way Kubernetes does: aarch64 is arm64, x86_64 is amd64; "" stays "".
func normArch(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "arm64", "aarch64":
		return archARM64
	case "amd64", "x86_64", "x86-64":
		return archAMD64
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// archVerdict reads the architectures of the nodes: nothing to say, a warning (the install goes on), or a refusal.
// emulated says amd64 images run under emulation on this target (Docker Desktop on an Apple silicon Mac).
func archVerdict(archs []string, emulated bool) (warn string, refuse bool) {
	var arm, other int
	for _, a := range archs {
		if normArch(a) == archARM64 {
			arm++
		} else {
			other++
		}
	}
	switch {
	case arm == 0:
		return "", false
	case other > 0:
		return warnMixedNodes, false
	case emulated:
		return warnEmulation, false
	}
	return "", true
}

// dockerHosted says the target's nodes are Docker containers on this machine: Docker Desktop's Kubernetes or a kind cluster.
func dockerHosted(contextName string) bool {
	return isDockerDesktop(contextName, false) || strings.HasPrefix(contextName, "kind-")
}

// emulates is true for a Docker-hosted target on a Mac, where Docker Desktop can run amd64 images under emulation.
func (d *Deps) emulates(contextName string) bool {
	return d.GOOS == goosDarwin && dockerHosted(contextName)
}

func nodeArchs(ctx context.Context, c Cluster) []string {
	nodes, err := c.Nodes(ctx)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Arch)
	}
	return out
}

// clusterArch is the verdict for an existing context.
func (d *Deps) clusterArch(ctx context.Context, c Cluster, contextName string) (string, bool) {
	return archVerdict(nodeArchs(ctx, c), d.emulates(contextName))
}

// refuseARM is the refusal for a cluster whose nodes are all arm64 and cannot emulate amd64.
func refuseARM(what string) error {
	return clierr.New("Kubemoot's images are built for amd64 only; "+what+" are arm64. Nothing was changed.", "Use an amd64 machine or cluster.", errArm64)
}

// kindArch is the verdict for a new kind cluster: its nodes run on the architecture of the Docker engine.
func (d *Deps) kindArch(ctx context.Context) (string, bool) {
	out, err := d.Run.Run(ctx, "", toolDocker, "info", "--format", "{{.Architecture}}")
	if err != nil {
		return "", false
	}
	return archVerdict([]string{out}, d.GOOS == goosDarwin)
}

// archWarning is the warning the plan shows, "" for none; the refusals have been made before.
func (in *Installer) archWarning(ctx context.Context, t Target, c Cluster) string {
	var warn string
	if t.New {
		warn, _ = in.D.kindArch(ctx)
	} else if c != nil {
		warn, _ = in.D.clusterArch(ctx, c, t.Context)
	}
	// Images that list both platforms run natively: the warnings that say they are amd64 only are not true.
	if warn != "" && in.D.listsBoth(ctx, operatorImageRef(in.O)) {
		return ""
	}
	return warn
}
