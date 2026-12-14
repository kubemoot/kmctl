package cmd

import (
	"io"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/output"
	"github.com/spf13/cobra"
)

// newInfoCommand reports the resolved connection: context, namespace, server,
// and server version. The analog of `kubectl cluster-info` / `helm env`.
func newInfoCommand(f *client.Factory) *cobra.Command {
	var outFmt string
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show the resolved context, namespace, and cluster connection",
		Long: `Show the connection kmoot will use: the active context and namespace
(after applying --context / --namespace), the API server address, and the
server version if the cluster is reachable.

When there is no cluster to reach (none configured, or the server does not answer), info still
prints what it resolved, then says "no cluster" on stderr and exits 1, so a script can tell.`,
		Example: `  kubectl kmoot info
  kubectl kmoot info -o json | jq -r .server`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkDataOutput(outFmt); err != nil {
				return err
			}
			info := map[string]string{
				"context":   f.CurrentContext(),
				"namespace": f.Namespace(),
				"server":    unresolvedServer,
				"version":   unreachableVersion,
			}
			if cfg, err := f.RESTConfig(); err == nil {
				info["server"] = cfg.Host
			}
			if disc, err := f.Discovery(); err == nil {
				if v, verr := disc.ServerVersion(); verr == nil {
					info["version"] = v.GitVersion
				}
			}

			if err := printInfo(cmd.OutOrStdout(), outFmt, info); err != nil {
				return err
			}
			return noClusterError(info)
		},
	}
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", output.DataFormatHelp(""))
	return cmd
}

func printInfo(w io.Writer, outFmt string, info map[string]string) error {
	if outFmt != "" {
		return output.Print(w, output.Format(outFmt), info)
	}
	out := output.NewWriter(w)
	out.Printf("Context:        %s\n", info["context"])
	out.Printf("Namespace:      %s\n", info["namespace"])
	out.Printf("Server:         %s\n", info["server"])
	out.Printf("Server version: %s\n", info["version"])
	return out.Err()
}

// noClusterError is the failure of an info that found no cluster to talk to: none configured, or
// a server that did not answer.
func noClusterError(info map[string]string) error {
	switch {
	case info["server"] == unresolvedServer:
		return clierr.New("no cluster: no Kubernetes cluster is configured (the kubeconfig has no current context)",
			"Set KUBECONFIG or pass --kubeconfig, and pick a context with --context", nil)
	case info["version"] == unreachableVersion:
		return clierr.New("no cluster: "+info["server"]+" did not answer", "Check that the cluster is up and that your context points at it: kubectl config get-contexts", nil)
	}
	return nil
}

const (
	unresolvedServer   = "(unresolved)"
	unreachableVersion = "(unreachable)"
)
