package cmd

import (
	"testing"

	"k8s.io/cli-runtime/pkg/genericclioptions"

	"github.com/kubemoot/kmctl/internal/client"
)

func TestGlobalFlagsRepeatTheContextAndKubeconfigGiven(t *testing.T) {
	ctx, kc, empty := "kind-kubemoot", "/k/config", ""
	cases := []struct {
		name string
		f    *client.Factory
		want string
	}{
		{"nil factory", nil, ""},
		{"no flags", &client.Factory{ConfigFlags: genericclioptions.NewConfigFlags(true)}, ""},
		{"empty values", &client.Factory{ConfigFlags: &genericclioptions.ConfigFlags{Context: &empty, KubeConfig: &empty}}, ""},
		{"context", &client.Factory{ConfigFlags: &genericclioptions.ConfigFlags{Context: &ctx}}, " --context kind-kubemoot"},
		{"both", &client.Factory{ConfigFlags: &genericclioptions.ConfigFlags{Context: &ctx, KubeConfig: &kc}}, " --context kind-kubemoot --kubeconfig /k/config"},
	}
	for _, tc := range cases {
		if got := globalFlags(tc.f); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
