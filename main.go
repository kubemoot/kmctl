// Command kubectl-kmoot is the kubectl plugin kmoot: the command-line tool for working with crews and Kubemoot.
package main

import (
	"os"

	// Registers the auth providers a kubeconfig can name (OIDC), as kubectl itself does, so a plugin
	// run through kubectl reaches clusters whose kubeconfig uses one.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/kubemoot/kmctl/internal/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
