#!/usr/bin/env bash
# Medium-tier end-to-end test: kmctl against a real Kubemoot operator in a throwaway kind cluster.
#
#   KUBEMOOT_CHART=PATH_OR_OCI_REF scripts/e2e-kind.sh
#
# It creates a kind cluster with its own KUBECONFIG (your ~/.kube is never read or written),
# installs the Kubemoot operator chart, then walks the life of a crew with kmctl:
#   moot create, crew init, apply, crew list/get/describe, an update with apply, moot get,
#   crew delete, moot delete, and a check with kubectl that nothing is left.
# The cluster is deleted on exit, pass or fail.
#
# Environment:
#   KUBEMOOT_CHART           required: the operator chart, a directory or an oci:// reference
#   KUBEMOOT_CHART_VERSION   chart version, for a reference
#   KUBEMOOT_HELM_ARGS       extra helm arguments (values the chart needs on a bare cluster)
#   KMCTL                    the kmctl binary (default: built from this checkout)
#   KIND_NODE_IMAGE          kind node image (default: kind's own default)
#   WAIT_SECONDS             safety net for each wait (default 300); every wait polls state
set -euo pipefail
cd "$(dirname "$0")/.."

: "${KUBEMOOT_CHART:?set KUBEMOOT_CHART to the operator chart (a directory or an oci:// reference)}"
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

step "kind cluster ${cluster}"
kind_args=(--name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait 120s)
[ -n "${KIND_NODE_IMAGE:-}" ] && kind_args+=(--image "${KIND_NODE_IMAGE}")
kind create cluster "${kind_args[@]}"

step "Kubemoot operator ${KUBEMOOT_CHART}"
[ -d "${KUBEMOOT_CHART}" ] && helm dependency build "${KUBEMOOT_CHART}" >/dev/null
chart_args=(--namespace kubemoot --create-namespace --wait --timeout 6m)
[ -n "${KUBEMOOT_CHART_VERSION:-}" ] && chart_args+=(--version "${KUBEMOOT_CHART_VERSION}")
# shellcheck disable=SC2206
[ -n "${KUBEMOOT_HELM_ARGS:-}" ] && chart_args+=(${KUBEMOOT_HELM_ARGS})
version_args=(); [ -n "${KUBEMOOT_CHART_VERSION:-}" ] && version_args=(--version "${KUBEMOOT_CHART_VERSION}")
helm show crds "${KUBEMOOT_CHART}" "${version_args[@]}" | kubectl apply --server-side --force-conflicts -f - >/dev/null
helm upgrade --install kubemoot-operator "${KUBEMOOT_CHART}" "${chart_args[@]}"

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
