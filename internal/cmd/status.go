package cmd

import (
	"fmt"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/output"
	"github.com/spf13/cobra"
)

// newStatusCommand checks connectivity to the cluster and whether Kubemoot is
// installed (its API group is served).
func newStatusCommand(f *client.Factory) *cobra.Command {
	var outFmt string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check cluster connectivity and whether Kubemoot is installed",
		Example: `  kubectl kmoot status
  kubectl kmoot status -o json | jq .kubemoot.installed`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkDataOutput(outFmt); err != nil {
				return err
			}
			disc, err := f.Discovery()
			if err != nil {
				return fmt.Errorf("build discovery client: %w", err)
			}
			ver, err := disc.ServerVersion()
			if err != nil {
				return fmt.Errorf("cannot reach cluster (context %q): %w", f.CurrentContext(), err)
			}

			installed, err := client.KubemootInstalled(disc)
			if err != nil {
				return fmt.Errorf("query API groups: %w", err)
			}
			if outFmt != "" {
				return output.Print(cmd.OutOrStdout(), output.Format(outFmt), statusReport{
					Cluster:  clusterStatus{Reachable: true, Context: f.CurrentContext(), Version: ver.GitVersion},
					Kubemoot: kubemootStatus{Installed: installed, Group: client.KubemootGroup},
				})
			}
			out := output.NewWriter(cmd.OutOrStdout())
			out.Printf("Cluster:   reachable (context %s, %s)\n", f.CurrentContext(), ver.GitVersion)
			if installed {
				out.Printf("Kubemoot:  installed (%s)\n", client.KubemootGroup)
			} else {
				out.Printf("Kubemoot:  not found (no %s API group)\n", client.KubemootGroup)
			}
			return out.Err()
		},
	}
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", output.DataFormatHelp(""))
	return cmd
}

// statusReport is `kubectl kmoot status` as -o json and -o yaml print it.
type statusReport struct {
	Cluster  clusterStatus  `json:"cluster"`
	Kubemoot kubemootStatus `json:"kubemoot"`
}

type clusterStatus struct {
	Reachable bool   `json:"reachable"`
	Context   string `json:"context"`
	Version   string `json:"version"`
}

type kubemootStatus struct {
	Installed bool   `json:"installed"`
	Group     string `json:"group"`
}
