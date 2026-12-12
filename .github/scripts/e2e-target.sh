#!/usr/bin/env bash
# Decides which Kubemoot the Staging end-to-end test runs against, from the workflow inputs.
#
# Staging tests the NEXT release, so the default is the newest Kubemoot release candidate
# (the newest operator-chart-vX.Y.Z-rc.N tag on main, picked by the candidate job with the
# release-actions helpers), not the last final.
#
# Usage: e2e-target.sh VERSION CHART
#   VERSION  empty: the newest release candidate
#            X.Y.Z-rc.N: that candidate
#            X.Y.Z: that published final
#            final: the newest published final
#   CHART    a chart reference (optionally "REF VERSION") that overrides VERSION; empty otherwise
# Output, one key=value line each:
#   mode     candidate (exported from Harbor), published (the GHCR chart) or custom (CHART as given)
#   rc_tag   for a candidate: "latest" or the operator-chart-vX.Y.Z-rc.N tag
#   version  for published: X.Y.Z, or empty for the newest final
# Exit 64 on a VERSION that is none of the above. Tested by test-e2e-target.sh.
set -euo pipefail

version="${1:-}"
chart="${2:-}"
rc_re='^[0-9]+\.[0-9]+\.[0-9]+-rc\.[0-9]+$'
final_re='^[0-9]+\.[0-9]+\.[0-9]+$'

candidate=candidate
emit() { printf 'mode=%s\nrc_tag=%s\nversion=%s\n' "$1" "$2" "$3"; }

if [ -n "${chart}" ]; then
  emit custom "" ""
elif [ -z "${version}" ]; then
  emit "${candidate}" latest ""
elif [[ "${version}" =~ ${rc_re} ]]; then
  emit "${candidate}" "operator-chart-v${version}" ""
elif [ "${version}" = final ]; then
  emit published "" ""
elif [[ "${version}" =~ ${final_re} ]]; then
  emit published "" "${version}"
else
  echo "usage: e2e-target.sh VERSION CHART (VERSION: empty, final, X.Y.Z or X.Y.Z-rc.N, got '${version}')" >&2
  exit 64
fi
