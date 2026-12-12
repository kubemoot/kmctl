#!/usr/bin/env bash
# Medium-tier end-to-end test: kmctl against a real Kubemoot operator in a throwaway kind cluster.
#
#   scripts/e2e-kind.sh                       # the newest published Kubemoot release
#   KUBEMOOT_CHART=PATH_OR_OCI_REF KUBEMOOT_CHART_VERSION=X.Y.Z scripts/e2e-kind.sh
#
# It creates a kind cluster with its own KUBECONFIG (your ~/.kube is never read or written) and its
# own config directory, installs Kubemoot with the kmctl under test (`kmctl install`, as a user does:
# NATS and its trust, CloudNativePG, the operator and the starter crew), then walks the life of a crew
# with kmctl:
#   moot create, crew init (one coordinator), apply, agent add, crew list/get/describe, an update with apply, moot get,
#   crew delete, moot delete, and a check with kubectl that nothing is left,
# and ends with `kmctl uninstall` and a check that the cluster is clean.
# The cluster is deleted on exit, pass or fail.
#
# kmctl install has no mode without a model, so it runs with --model-server cpu: the install downloads
# the small CPU model the starter crew needs, once per run.
#
# Environment:
#   KUBEMOOT_CHART           the operator chart for --chart, a directory or an oci:// reference
#                            (default: the published chart of the release)
#   KUBEMOOT_CHART_VERSION   the release for --version (default: the newest final)
#   KMCTL_INSTALL_ARGS       extra kmctl install arguments, split on spaces (for example --manifests DIR
#                            with a local chart)
#   KMCTL                    the kmctl binary (default: built from this checkout)
#   KIND_NODE_IMAGE          kind node image (default: a Kubernetes 1.35 image pinned by digest)
#   INSTALL_TIMEOUT          safety net for each wait of kmctl install (default 30m; the model download is slow on a slow link)
#   WAIT_SECONDS             safety net for each wait (default 300); every wait polls state
#
# A release whose CRDs have no Moot (a Kubemoot older than 0.98) cannot run this walk: the script
# checks the chart before it makes a cluster, says so and exits 0, so a staging run against it stays green.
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
export XDG_CONFIG_HOME="${work}/config"  # the install's record and model file stay in this run
cleanup() {
  kind delete cluster --name "${cluster}" >/dev/null 2>&1 || true
  rm -rf "${work}"
}
trap cleanup EXIT

step() { printf '\n== %s ==\n' "$*"; }
fail() { echo "e2e FAILED: $*" >&2; exit 1; }
# skip WHY: the end-to-end test needs Kubemoot 0.98 or later; a staging run against an older one stays green.
skip() {
  local msg="$1; the end-to-end test needs Kubemoot 0.98 or later and is skipped"
  echo "::notice::${msg}"
  [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "e2e skipped: ${msg}" >>"${GITHUB_STEP_SUMMARY}"
  echo "e2e skipped: ${msg}"
  exit 0
}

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

context="kind-${cluster}"
after_uninstall="remains after uninstall"

# Moots arrive with Kubemoot 0.98: ask the chart before spending a cluster and a model download on it.
chart_ref="${KUBEMOOT_CHART:-oci://ghcr.io/kubemoot/charts/kubemoot-operator}"
chart_version_args=()
[ -z "${KUBEMOOT_CHART_VERSION:-}" ] || chart_version_args=(--version "${KUBEMOOT_CHART_VERSION}")
[ ! -d "${chart_ref}" ] || helm dependency build "${chart_ref}" >/dev/null
# Captured first: a helm failure (network, a bad reference, auth) stops the run here and is not read as "no Moot CRD".
chart_crds="$(helm show crds "${chart_ref}" "${chart_version_args[@]}")"
if ! grep -q 'moots\.kubemoot\.ai' <<<"${chart_crds}"; then
  skip "the chart ${chart_ref} ${KUBEMOOT_CHART_VERSION:-} has no Moot CRD"
fi

# The readiness timeout is a safety net for the model download, which is slow on a slow link.
install_args=(--context "${context}" --plain --yes --model-server cpu --readiness-timeout "${INSTALL_TIMEOUT:-30m}")
[ -z "${KUBEMOOT_CHART:-}" ] || install_args+=(--chart "${KUBEMOOT_CHART}")
[ -z "${KUBEMOOT_CHART_VERSION:-}" ] || install_args+=(--version "${KUBEMOOT_CHART_VERSION}")
read -r -a extra_args <<<"${KMCTL_INSTALL_ARGS:-}"
install_args+=("${extra_args[@]}")

step "kind cluster ${cluster}"
kind create cluster --name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait 120s --image "${KIND_NODE_IMAGE}"
[ "$(kubectl config current-context)" = "${context}" ] || fail "the context is not ${context}"

step "kmctl install ${install_args[*]}"
km install "${install_args[@]}"

# Moots arrive with Kubemoot 0.98: an older release cannot run the walk.
kubectl get crd moots.kubemoot.ai >/dev/null 2>&1 || skip "the installed Kubemoot has no Moot CRD"

moot=e2e
dir="${work}/crews"
mkdir -p "${dir}"  # crew init writes into an existing directory

step "moot create ${moot}"
km moot create "${moot}"
wait_for "the Moot's namespace" kubectl get namespace "${moot}"
km moot get "${moot}" | grep -q "${moot}" || fail "moot get does not show ${moot}"
km moot list | grep -q "${moot}" || fail "moot list does not show ${moot}"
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
km delete -f "${dir}/demo" --yes --ignore-not-found >/dev/null   # idempotent: nothing left to delete
km moot delete "${moot}" --yes
wait_for "the namespace to go" bash -c "! kubectl get namespace ${moot}"

step "nothing is left"
# The install's own hello Moot and crew stay until the uninstall below; this walk's must be gone.
left="$(kubectl get moots,crews --all-namespaces --no-headers 2>/dev/null | grep -E "(^|[ /])(${moot}|demo)( |$)" || true)"
[ -z "${left}" ] || fail "kubectl still shows: ${left}"

step "kmctl uninstall, and the cluster is clean"
km uninstall --plain --yes --include-others --context "${context}"
crds="$(kubectl get crd -o name | grep -E '\.(kubemoot\.ai|cnpg\.io)$' || true)"
[ -z "${crds}" ] || fail "CRDs ${after_uninstall}: ${crds}"
releases="$(helm list -A -q)"
[ -z "${releases}" ] || fail "Helm releases ${after_uninstall}: ${releases}"
for ns in kubemoot nats cnpg-system hello; do
  ! kubectl get namespace "${ns}" >/dev/null 2>&1 || fail "namespace ${ns} ${after_uninstall}"
done
echo "e2e passed"
