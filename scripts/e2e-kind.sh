#!/usr/bin/env bash
# Medium-tier end-to-end test: kmoot against a real Kubemoot operator in a throwaway kind cluster.
#
#   scripts/e2e-kind.sh                       # the newest published Kubemoot release
#   KUBEMOOT_CHART=PATH_OR_OCI_REF KUBEMOOT_CHART_VERSION=X.Y.Z scripts/e2e-kind.sh
#
# It creates a kind cluster with its own KUBECONFIG (your ~/.kube is never read or written) and its
# own config directory, installs Kubemoot with the kmoot under test (`kubectl kmoot install`, as a user does:
# NATS and its trust, CloudNativePG, the operator and the starter crew), then walks the life of a crew
# with kmoot:
#   moot create, crew init (one coordinator), apply, agent add, crew list/get/describe, an update with apply, moot get,
#   crew delete, moot delete, and a check with kubectl that nothing is left,
# and ends with `kubectl kmoot uninstall` and a check that the cluster is clean.
# The cluster is deleted on exit, pass or fail.
#
# kubectl kmoot install has no mode without a model, so it runs with --model-server cpu: the install downloads
# the small CPU model the starter crew needs, once per run.
#
# Environment:
#   KUBEMOOT_CHART           the operator chart for --chart, a directory or an oci:// reference
#                            (default: the published chart of the release)
#   KUBEMOOT_CHART_VERSION   the release for --version (default: the newest final)
#   KUBEMOOT_IMAGES_DIR      a release candidate exported from the in-cluster Harbor (images.tsv and the
#                            tarballs it names): each image is loaded into the kind cluster under the
#                            reference the chart uses, so the nodes pull nothing from Harbor
#   E2E_TARGET_FILE          where to write "kubemoot <version>", the chart version this run tested
#   KMOOT_INSTALL_ARGS       extra kubectl kmoot install arguments, split on spaces (for example --manifests DIR
#                            with a local chart)
#   KMOOT_BIN                    the kmoot binary (default: built from this checkout)
#   KIND_NODE_IMAGE          kind node image (default: a Kubernetes 1.35 image pinned by the digest of its multi-arch
#                            index, so each machine pulls its own architecture)
#   E2E_PINNED_TOOLS         1: helm and kind must NOT be on PATH (the check fails if either is); the test then runs
#                            with the copies kmoot pins and fetches itself (scripts/e2etools), which proves it never
#                            used a preinstalled one. Staging sets it on both architectures.
#   INSTALL_TIMEOUT          safety net for each wait of kubectl kmoot install (default 30m; the model download is slow on a slow link)
#   WAIT_SECONDS             safety net for each wait (default 300); every wait polls state
#
# Exit codes:
#   0  the walk ran and every assertion passed
#   1  an assertion or a step failed
#   2  a tool is missing
#   3  SKIPPED: the target cannot be exercised (a chart with no Moot CRD, a Kubemoot older than 0.98).
#      The script prints "SKIP: <reason>" first. A skip is never green: Staging fails the e2e job on it.
#
# Architecture: the script prints `uname -m`, the architecture of the cluster's nodes and the platform of each
# loaded candidate image into the job summary, and fails when the nodes are not the machine's architecture or an
# image is for another one: an arm64 arm that quietly ran amd64 under emulation would prove nothing.
#
# What was tested: the Kubemoot chart version is written as "kubemoot <version>" to E2E_TARGET_FILE (when
# set) and to the GitHub job summary, before anything else can stop the run, so a skip or a failure
# still says what it looked at.
set -euo pipefail
cd "$(dirname "$0")/.."

default_chart=oci://ghcr.io/kubemoot/charts/kubemoot-operator
KUBEMOOT_CHART="${KUBEMOOT_CHART:-${default_chart}}"
KIND_NODE_IMAGE="${KIND_NODE_IMAGE:-kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0}"
WAIT_SECONDS="${WAIT_SECONDS:-300}"
if [ "${E2E_PINNED_TOOLS:-}" = 1 ]; then
  for t in helm kind; do
    ! command -v "${t}" >/dev/null || { echo "e2e: ${t} is on PATH ($(command -v "${t}")); E2E_PINNED_TOOLS=1 needs the test to use the copy kmoot pins" >&2; exit 2; }
  done
  pinned_bin="$(mktemp -d)"
  go run ./scripts/e2etools "${pinned_bin}" >&2 || { echo "e2e: could not fetch the pinned helm and kind" >&2; exit 2; }
  export PATH="${pinned_bin}:${PATH}"
fi
for t in kind kubectl helm docker go; do
  command -v "$t" >/dev/null || { echo "e2e: missing tool: $t" >&2; exit 2; }
done

work="$(mktemp -d)"
cluster="kmoot-e2e-$$"
export KUBECONFIG="${work}/kubeconfig"
export XDG_CONFIG_HOME="${work}/config"  # the install's record and model file stay in this run
cleanup() {
  kind delete cluster --name "${cluster}" >/dev/null 2>&1 || true
  rm -rf "${work}" "${pinned_bin:-}"
}
trap cleanup EXIT

step() { printf '\n== %s ==\n' "$*"; }
fail() { echo "e2e FAILED: $*" >&2; exit 1; }
# summary LINE: append to the GitHub job summary when there is one.
summary() { [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "$1" >>"${GITHUB_STEP_SUMMARY}"; }
# skip WHY: the target cannot be exercised. Exit 3, never 0: a skipped test proved nothing.
skip() {
  local msg="$1; the end-to-end test needs Kubemoot 0.98 or later and did not run"
  echo "::error::SKIP: ${msg}"
  summary "e2e SKIPPED (a failure, not a pass): ${msg}"
  echo "SKIP: ${msg}"
  exit 3
}

# machine_arch: this machine's architecture the way Kubernetes names it (amd64, arm64).
machine_arch() {
  case "$(uname -m)" in
    x86_64 | amd64) echo amd64 ;;
    aarch64 | arm64) echo arm64 ;;
    *) uname -m ;;
  esac
}

# check_architecture: print the machine and every node, and fail when a node is not the machine's architecture.
check_architecture() {
  local want node_archs a
  want="$(machine_arch)"
  node_archs="$(kubectl get nodes -o jsonpath='{range .items[*]}{.status.nodeInfo.architecture}{"\n"}{end}')"
  echo "e2e architecture: uname -m $(uname -m), nodes: $(tr '\n' ' ' <<<"${node_archs}")"
  summary "e2e architecture: \`uname -m\` $(uname -m), cluster nodes: $(tr '\n' ' ' <<<"${node_archs}")"
  [ -n "${node_archs}" ] || fail "no node reports an architecture"
  for a in ${node_archs}; do
    [ "${a}" = "${want}" ] || fail "a node is ${a} on a ${want} machine: the cluster is not native to this runner"
  done
}

# check_image_platform REF: an image loaded for the cluster must be for this machine's platform.
check_image_platform() {
  local got want
  want="linux/$(machine_arch)"
  got="$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$1")"
  echo "e2e image: $1 is ${got}"
  summary "e2e image: \`$1\` ${got}"
  [ "${got}" = "${want}" ] || fail "image $1 is ${got}, this machine is ${want}"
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

if [ -z "${KMOOT_BIN:-}" ]; then
  KMOOT_BIN="${work}/kubectl-kmoot"
  go build -o "${KMOOT_BIN}" .
fi
km() { "${KMOOT_BIN}" "$@"; }

context="kind-${cluster}"
after_uninstall="remains after uninstall"

# Moots arrive with Kubemoot 0.98: ask the chart before spending a cluster and a model download on it.
chart_ref="${KUBEMOOT_CHART}"
chart_version_args=()
[ -z "${KUBEMOOT_CHART_VERSION:-}" ] || chart_version_args=(--version "${KUBEMOOT_CHART_VERSION}")
[ ! -d "${chart_ref}" ] || helm dependency build "${chart_ref}" >/dev/null
# Captured first: a helm failure (network, a bad reference, auth) stops the run here and is not read as "no Moot CRD".
chart_info="$(helm show chart "${chart_ref}" "${chart_version_args[@]}")"
tested="$(sed -n 's/^version: //p' <<<"${chart_info}" | head -n 1)"
[ -n "${tested}" ] || fail "no chart version in ${chart_ref}"
echo "e2e target: kubemoot ${tested}"
[ -z "${E2E_TARGET_FILE:-}" ] || echo "kubemoot ${tested}" >"${E2E_TARGET_FILE}"
summary "e2e target: Kubemoot chart ${tested} (${chart_ref})"
chart_crds="$(helm show crds "${chart_ref}" "${chart_version_args[@]}")"
if ! grep -q 'moots\.kubemoot\.ai' <<<"${chart_crds}"; then
  skip "the chart ${chart_ref} ${tested} has no Moot CRD"
fi

# The readiness timeout is a safety net for the model download, which is slow on a slow link.
install_args=(--context "${context}" --plain --yes --model-server cpu --readiness-timeout "${INSTALL_TIMEOUT:-30m}")
[ "${KUBEMOOT_CHART}" = "${default_chart}" ] || install_args+=(--chart "${KUBEMOOT_CHART}")
[ -z "${KUBEMOOT_CHART_VERSION:-}" ] || install_args+=(--version "${KUBEMOOT_CHART_VERSION}")
read -r -a extra_args <<<"${KMOOT_INSTALL_ARGS:-}"
install_args+=("${extra_args[@]}")

step "kind cluster ${cluster}"
kind create cluster --name "${cluster}" --kubeconfig "${KUBECONFIG}" --wait 120s --image "${KIND_NODE_IMAGE}"
[ "$(kubectl config current-context)" = "${context}" ] || fail "the context is not ${context}"
check_architecture

# A release candidate exported from Harbor: load its images, so the cluster pulls nothing from Harbor.
if [ -n "${KUBEMOOT_IMAGES_DIR:-}" ]; then
  step "load the candidate images into kind"
  while IFS=$'\t' read -r tarball ref; do
    case "${ref}" in
      *@*) kind load image-archive "${KUBEMOOT_IMAGES_DIR}/${tarball}" --name "${cluster}" ;;
      *)
        loaded="$(docker load --input "${KUBEMOOT_IMAGES_DIR}/${tarball}" | sed -n 's/^Loaded image: //p' | head -n 1)"
        docker tag "${loaded}" "${ref}"
        check_image_platform "${ref}"
        kind load docker-image "${ref}" --name "${cluster}" ;;
    esac
  done <"${KUBEMOOT_IMAGES_DIR}/images.tsv"
fi

step "kubectl kmoot install ${install_args[*]}"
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

step "kubectl kmoot uninstall, and the cluster is clean"
km uninstall --plain --yes --include-others --context "${context}"
crds="$(kubectl get crd -o name | grep -E '\.(kubemoot\.ai|cnpg\.io)$' || true)"
[ -z "${crds}" ] || fail "CRDs ${after_uninstall}: ${crds}"
releases="$(helm list -A -q)"
[ -z "${releases}" ] || fail "Helm releases ${after_uninstall}: ${releases}"
for ns in kubemoot nats cnpg-system hello; do
  ! kubectl get namespace "${ns}" >/dev/null 2>&1 || fail "namespace ${ns} ${after_uninstall}"
done
echo "e2e passed"
