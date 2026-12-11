package cmd

import (
	"github.com/kubemoot/kmctl/internal/client"
)

// globalFlags are the --context and --kubeconfig the person passed, as " --context X --kubeconfig Y", for the
// commands a report prints: install leaves the current context unchanged, so a printed command must name its cluster.
func globalFlags(f *client.Factory) string {
	var out string
	if f == nil || f.ConfigFlags == nil {
		return out
	}
	if c := f.ConfigFlags.Context; c != nil && *c != "" {
		out += " --context " + *c
	}
	if k := f.ConfigFlags.KubeConfig; k != nil && *k != "" {
		out += " --kubeconfig " + *k
	}
	return out
}
