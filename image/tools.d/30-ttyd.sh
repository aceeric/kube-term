#!/usr/bin/env bash
# ttyd: static binary from the project's GitHub release, checked against SHA256SUMS.
# Release downloads are plain github.com URLs, not GitHub API calls.
# Pin with the TTYD_VERSION build arg, e.g. "1.7.7". (ttyd tags have no "v".)
TOOL=ttyd
source "$(dirname "$0")/_common.bash"

version=$(resolve_tag tsl0922/ttyd "${TTYD_VERSION:-}" "")
log "installing ${version} (${UARCH})"

tmp=$(mktemp -d)
base="https://github.com/tsl0922/ttyd/releases/download/${version}"
fetch "${base}/ttyd.${UARCH}" "${tmp}/ttyd"
fetch "${base}/SHA256SUMS"    "${tmp}/SHA256SUMS"
expected=$(awk -v f="ttyd.${UARCH}" '$2 == f {print $1}' "${tmp}/SHA256SUMS")
[[ -n $expected ]] || { echo "ttyd.${UARCH} not listed in SHA256SUMS" >&2; exit 1; }
verify_sha256 "${tmp}/ttyd" "$expected"

install -m 0755 "${tmp}/ttyd" "${TOOLS_BIN}/ttyd"
rm -rf "$tmp"
log "installed: $("${TOOLS_BIN}/ttyd" --version)"
