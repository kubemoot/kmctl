#!/usr/bin/env bash
# Medium-tier end-to-end test: kmctl against a real Kubemoot operator in a throwaway kind cluster.
#
#   scripts/e2e-kind.sh                       # the newest published operator chart
#   KUBEMOOT_CHART=PATH_OR_OCI_REF KUBEMOOT_CHART_VERSION=X.Y.Z scripts/e2e-kind.sh
#
# It creates a kind cluster with its own KUBECONFIG (your ~/.kube is never read or written),
# installs the Kubemoot operator chart, then walks the life of a crew with kmctl:
#   moot create, crew init, apply, crew list/get/describe, an update with apply, moot get,
#   crew delete, moot delete, and a check with kubectl that nothing is left.
# The cluster is deleted on exit, pass or fail.
#
# Environment:
#   KUBEMOOT_CHART           the operator chart, a directory or an oci:// reference
#                            (default: the newest published chart)
#   KUBEMOOT_CHART_VERSION   chart version, for a reference
#   KUBEMOOT_HELM_ARGS       extra helm arguments, split on spaces (values the chart needs on a bare cluster)
#   KMCTL                    the kmctl binary (default: built from this checkout)
#   KIND_NODE_IMAGE          kind node image (default: a Kubernetes 1.35 image pinned by digest)
#
# A chart whose CRDs have no Moot (a Kubemoot older than 0.98) cannot run this walk: the script
# says which chart version lacks Moots and exits 0, so a staging run against it stays green.
#   WAIT_SECONDS             safety net for each wait (default 300); every wait polls state
set -euo pipefail
cd "$(dirname "$0")/.."

KUBEMOOT_CHART="${KUBEMOOT_CHART:-oci://ghcr.io/kubemoot/charts/kubemoot-operator}"
KIND_NODE_IMAGE="${KIND_NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
WAIT_SECONDS="${WAIT_SECONDS:-300}"
for t in kind kubectl helm docker go; do
  command -v "$t" >/dev/null || { echo "e2e: missing tool: $t" >&2; exit 2; }
done

work="$(mktemp -d)"
cluster="kmctl-e2e-$$"
export KUBECONFIG="${work}/kubeconfig"
cleanup() {
  kind delete cluster --name "${cluster}" >/dev/null 2>&1 || true
  rm -rf "${work}"
}
trap cleanup EXIT

step() { printf '\n== %s ==\n' "$*"; }
fail() { echo "e2e FAILED: $*" >&2; exit 1; }

# wait_for LABEL COMMAND...: poll until COMMAND exits 0; the budget only stops a run that cannot finish.
wait_for() {
  local label="$1"; shift
  local deadline=$(( $(date +%s) + WAIT_SECONDS ))
  until "$@" >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "${deadline}" ] || fail "gave up waiting for ${label}"
    sleep 2
  done
}

if [ -z "${KMCTL:-}" ]; then
  KMCTL="${work}/kmctl"
  go build -o "${KMCTL}" .
fi
km() { "${KMCTL}" "$@"; }

version_args=()
[ -n "${KUBEMOOT_CHART_VERSION:-}" ] && version_args=(--version "${KUBEMOOT_CHART_VERSION}")
helm_extra=()
read -r -a helm_extra <<<"${KUBEMOOT_HELM_ARGS:-}"

# Moots arrive with Kubemoot 0.98. Ask the chart before spending a cluster on it.
[ -d "${KUBEMOOT_CHART}" ] && helm dependency build "${KUBEMOOT_CHART}" >/dev/null
crds="${work}/crds.yaml"
helm show crds "${KUBEMOOT_CHART}" "${version_args[@]}" >"${crds}"
if ! grep -q 'moots\.kubemoot\.ai' "${crds}"; then
  chart_version="$(helm show chart "${KUBEMOOT_CHART}" "${version_args[@]}" | sed -n 's/^version: *//p')"
  msg="chart ${KUBEMOOT_CHART} version ${chart_version:-unknown} has no Moot CRD; the end-to-end test needs Kubemoot 0.98 or later and is skipped"
  echo "::notice::${msg}"
  [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "e2e skipped: ${msg}" >>"${GITHUB_STEP_SUMMARY}"
  echo "e2e skipped: ${msg}"
  exit 0
fi

step "kind cluster ${cluster}"
kind create cluster --name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait 120s --image "${KIND_NODE_IMAGE}"

step "Kubemoot operator ${KUBEMOOT_CHART}"
kubectl apply --server-side --force-conflicts -f "${crds}" >/dev/null
helm upgrade --install kubemoot-operator "${KUBEMOOT_CHART}" "${version_args[@]}" \
  --namespace kubemoot --create-namespace --wait --timeout 6m "${helm_extra[@]}"

moot=e2e
dir="${work}/crews"
mkdir -p "${dir}"  # crew init writes into an existing directory

step "moot create ${moot}"
km moot create "${moot}"
wait_for "the Moot's namespace" kubectl get namespace "${moot}"
km moot get | grep -q "${moot}" || fail "moot get does not list ${moot}"
km moot describe "${moot}" >/dev/null

step "crew init and apply"
km crew init demo --dir "${dir}" --members 1 --no-input --moot "${moot}"
kubectl apply -f "${dir}/demo/access" >/dev/null
km apply -f "${dir}/demo" | tee "${work}/apply1"
grep -q created "${work}/apply1" || fail "the first apply did not say created"
wait_for "the Crew" kubectl get crew demo -n "${moot}"

step "crew list, get, describe"
km crew list -n "${moot}" | grep -q demo || fail "crew list does not show demo"
km crew get demo -n "${moot}" -o yaml | grep -q "name: demo" || fail "crew get -o yaml"
km crew get demo -n "${moot}" -o name | grep -q "demo" || fail "crew get -o name"
km crew describe demo -n "${moot}" >/dev/null

step "update with apply"
km apply -f "${dir}/demo" | tee "${work}/apply2"
grep -q unchanged "${work}/apply2" || fail "the second apply did not say unchanged"
sed -i 's/^  description: .*/  description: "Changed by the e2e."/' "${dir}/demo/crew.yaml"
km apply -f "${dir}/demo" | tee "${work}/apply3"
grep -q configured "${work}/apply3" || fail "an apply after a change did not say configured"
km crew get demo -n "${moot}" -o yaml | grep -q "Changed by the e2e" || fail "the update did not land"

step "crew delete, moot delete"
km crew delete demo -n "${moot}" --yes
wait_for "the Crew to go" bash -c "! kubectl get crew demo -n ${moot}"
km delete -f "${dir}/demo" --ignore-not-found >/dev/null   # idempotent: nothing left to delete
km moot delete "${moot}" --yes
wait_for "the namespace to go" bash -c "! kubectl get namespace ${moot}"

step "nothing is left"
left="$(kubectl get moots,crews --all-namespaces --no-headers 2>/dev/null || true)"
[ -z "${left}" ] || fail "kubectl still shows: ${left}"
echo "e2e passed"
