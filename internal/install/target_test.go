package install

import (
	"context"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

func TestPreflightRefusals(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		cluster *KubeCluster
		helmHas bool
		want    []string
	}{
		{"fine", newTestCluster(t, clusterOpts{}), false, nil},
		{"old Kubernetes", newTestCluster(t, clusterOpts{minor: "33+"}), false, []string{"Kubernetes 1.35 or later", "1.33"}},
		{"newer major", newTestCluster(t, clusterOpts{major: "2", minor: "0"}), false, nil},
		{"no default storage class", newTestCluster(t, clusterOpts{noStorage: true}), false, []string{"default StorageClass", "in-cluster Ollama"}},
		{"cannot create CRDs", newTestCluster(t, clusterOpts{deny: "customresourcedefinitions"}), false, []string{"create customresourcedefinitions"}},
		{"already installed (CRDs)", newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}}), false, []string{"already installed", "kubectl kmoot uninstall"}},
		{"already installed (release)", newTestCluster(t, clusterOpts{}), true, []string{"already installed"}},
		{"too little memory", newTestCluster(t, clusterOpts{memGiB: 2}), false, []string{"2.0 GiB free"}},
	} {
		d := newTestDeps(t, depsOpts{contexts: []string{"prod"}, cluster: tc.cluster, helmInstalled: tc.helmHas})
		_, _, err := d.Preflight(ctx, "prod", nil)
		if len(tc.want) == 0 {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		ce, ok := clierr.As(err)
		if !ok {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		text := ce.Message + " " + ce.Hint
		for _, w := range tc.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: %q not in %q", tc.name, w, text)
			}
		}
	}
}

func TestPreflightUnreachable(t *testing.T) {
	d := newTestDeps(t, depsOpts{contexts: []string{"prod"}})
	d.kube.clusters = map[string]Cluster{} // the API server does not answer
	_, _, err := d.Preflight(context.Background(), "prod", nil)
	ce, ok := clierr.As(err)
	if !ok || !strings.Contains(ce.Message, "unreachable") || !strings.Contains(ce.Hint, "kubectl --context prod version") {
		t.Errorf("err = %#v", err)
	}
}

func TestFingerprint(t *testing.T) {
	ctx := context.Background()
	c := newTestCluster(t, clusterOpts{})
	good := recordWith(t, "context=prod", "fingerprint_uid="+testUID, "fingerprint_server="+testServer)
	if err := CheckFingerprint(ctx, good, c); err != nil {
		t.Errorf("same cluster refused: %v", err)
	}
	other := recordWith(t, "context=prod", "fingerprint_uid=other-uid", "fingerprint_server="+testServer)
	if err := CheckFingerprint(ctx, other, c); err == nil || !strings.Contains(err.Error(), "not the cluster kmoot installed into") {
		t.Errorf("another cluster accepted: %v", err)
	}
	none := recordWith(t, "context=prod")
	if err := CheckFingerprint(ctx, none, c); err == nil || !strings.Contains(err.Error(), "no cluster fingerprint") {
		t.Errorf("no fingerprint accepted: %v", err)
	}
}
