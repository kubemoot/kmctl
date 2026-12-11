package install

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// crdPoll is how often the wait for an earlier uninstall looks at the cluster.
var crdPoll = time.Second

// crdGroupsOfTheInstall are the API groups whose CRDs an install puts in the cluster, and an uninstall removes.
var crdGroupsOfTheInstall = []string{crdGroup, "cnpg.io"}

// terminatingCRDs are the CRDs of the install's groups that Kubernetes is still deleting.
func (r *run) terminatingCRDs(ctx context.Context) []string {
	out, err := r.kubectl.Run(ctx, "", toolKubectl, "get", "crd", "-o", `jsonpath={range .items[*]}{.metadata.name}{" "}{.metadata.deletionTimestamp}{"\n"}{end}`)
	if err != nil {
		return nil
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		for _, g := range crdGroupsOfTheInstall {
			if strings.HasSuffix(f[0], "."+g) {
				names = append(names, f[0])
			}
		}
	}
	return names
}

// waitPreviousUninstall waits until no CRD of the install is still being deleted: helm creates the chart's CRDs and
// then applies its templates, and a CRD that is going away from an earlier uninstall serves no kind. The wait ends
// on that state; the readiness timeout is its safety net.
func (r *run) waitPreviousUninstall(ctx context.Context) error {
	deadline := r.in.D.Now().Add(r.in.O.readiness())
	for {
		left := r.terminatingCRDs(ctx)
		if len(left) == 0 {
			r.in.UI.Detail("")
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !r.in.D.Now().Before(deadline) {
			return fmt.Errorf("the previous uninstall has not finished removing these definitions: %s", strings.Join(left, ", "))
		}
		r.in.UI.Detail("waiting for the previous uninstall to finish")
		r.in.D.Sleep(crdPoll)
	}
}
