#!/usr/bin/env bash
# Medium-tier end-to-end test: kmctl against a real Kubemoot operator in a throwaway kind cluster.
#
#   scripts/e2e-kind.sh                       # the newest published operator chart
#   KUBEMOOT_CHART=PATH_OR_OCI_REF KUBEMOOT_CHART_VERSION=X.Y.Z scripts/e2e-kind.sh
#
# It creates a kind cluster with its own KUBECONFIG (your ~/.kube is never read or written),
# installs the Kubemoot operator chart, then walks the life of a crew with kmctl:
#   moot create, crew init (one coordinator), apply, agent add, crew list/get/describe, an update with apply, moot get,
#   crew delete, moot delete, and a check with kubectl that nothing is left.
# The cluster is deleted on exit, pass or fail.
#
# Environment:
#   KUBEMOOT_CHART           the operator chart, a directory or an oci:// reference
#                            (default: the newest published chart)
#   KUBEMOOT_CHART_VERSION   chart version, for a reference
#   KUBEMOOT_HELM_ARGS       extra helm arguments for the operator chart, split on spaces
#   QUICKSTART_DIR           a Kubemoot checkout's quickstart/ (default: cloned at the chart's tag)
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
for t in kind kubectl helm docker go git python3; do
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

# The install is the kind quickstart's (kubemoot/quickstart in the Kubemoot repository), step for
# step: NATS with the operator's trust, CloudNativePG, then the operator chart with the quickstart's
# own values (its admission webhooks are off there, so it needs no cert-manager). Ollama is left out:
# no model runs here. Each step waits on state (helm --wait: Deployments Available, Pods Ready).
chart_version="$(helm show chart "${KUBEMOOT_CHART}" "${version_args[@]}" | sed -n 's/^version: *//p')"
if [ -z "${QUICKSTART_DIR:-}" ]; then
  QUICKSTART_DIR="${work}/kubemoot/quickstart"
  git clone -q --depth 1 --branch "operator-chart-v${chart_version}" https://github.com/kubemoot/kubemoot "${work}/kubemoot" 2>/dev/null ||
    git clone -q --depth 1 https://github.com/kubemoot/kubemoot "${work}/kubemoot"
fi
[ -f "${QUICKSTART_DIR}/operator-values.yaml" ] || fail "no quickstart in ${QUICKSTART_DIR}"
# shellcheck disable=SC2016  # the pattern is sed text, not a shell expansion
cnpg_version="$(sed -n 's/^CNPG_CHART_VERSION="${CNPG_CHART_VERSION:-\(.*\)}"/\1/p' "${QUICKSTART_DIR}/quickstart.sh")"
[ -n "${cnpg_version}" ] || fail "the quickstart names no CloudNativePG chart version"

step "kind cluster ${cluster}"
kind create cluster --name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait 120s --image "${KIND_NODE_IMAGE}"

step "1/3 NATS JetStream, with the operator's trust"
export KUBEMOOT_CHART KUBEMOOT_CHART_VERSION="${KUBEMOOT_CHART_VERSION:-}"
kubectl create namespace kubemoot --dry-run=client -o yaml | kubectl apply -f - >/dev/null
trust_values="${work}/trust-values.yaml"
"${QUICKSTART_DIR}/bus-init.sh" | python3 -c '
import sys
secret, _, values = sys.stdin.read().partition("# ---- nats-values ----")
open(sys.argv[1], "w").write(values)
sys.stdout.write(secret)
' "${trust_values}" | kubectl apply -f - >/dev/null
nats_chart="$("${QUICKSTART_DIR}/fetch-chart.sh" nats https://nats-io.github.io/k8s/helm/charts/ nats "${work}/nats-chart")"
helm upgrade --install nats "${nats_chart}" --namespace nats --create-namespace \
  --values "${QUICKSTART_DIR}/nats-values.yaml" --values "${trust_values}" --wait --timeout 10m

step "2/3 CloudNativePG ${cnpg_version}"
helm upgrade --install cnpg cloudnative-pg --repo https://cloudnative-pg.github.io/charts --version "${cnpg_version}" \
  --namespace cnpg-system --create-namespace --wait --timeout 10m

step "3/3 Kubemoot operator ${KUBEMOOT_CHART}"
kubectl apply --server-side --force-conflicts -f "${crds}" >/dev/null
helm upgrade --install kubemoot-operator "${KUBEMOOT_CHART}" "${version_args[@]}" \
  --namespace kubemoot --create-namespace --values "${QUICKSTART_DIR}/operator-values.yaml" \
  --wait --timeout 10m "${helm_extra[@]}"

moot=e2e
dir="${work}/crews"
mkdir -p "${dir}"  # crew init writes into an existing directory

step "moot create ${moot}"
km moot create "${moot}"
wait_for "the Moot's namespace" kubectl get namespace "${moot}"
km moot get | grep -q "${moot}" || fail "moot get does not list ${moot}"
km moot describe "${moot}" >/dev/null

step "crew init and apply"
km crew init demo --dir "${dir}" --no-input --moot "${moot}"   # a crew of one coordinator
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

step "agent add, then apply"
km agent add pods --crew "${dir}/demo" --role tooler --purpose "Reads the pods of this namespace" --category kubernetes --no-input
km apply -f "${dir}/demo" | tee "${work}/apply4"
grep -q "demo-pods.*created" "${work}/apply4" || fail "the added agent was not created"
km agent list -n "${moot}" | grep -q kubernetes || fail "agent list does not show the category"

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
