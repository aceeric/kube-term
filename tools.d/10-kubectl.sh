#!/usr/bin/env bash
# kubectl: official static binary from dl.k8s.io, checked against its published sha256.
# Pin with the KUBECTL_VERSION build arg, e.g. "1.35" (latest 1.35.x) or "1.35.4".
# Keep kubectl within one minor version of your cluster.
TOOL=kubectl
source "$(dirname "$0")/_common.bash"

version=$(resolve_tag kubernetes/kubernetes "${KUBECTL_VERSION:-}" v)
log "installing ${version} (${ARCH})"

tmp=$(mktemp -d)
base="https://dl.k8s.io/release/${version}/bin/linux/${ARCH}"
fetch "${base}/kubectl"        "${tmp}/kubectl"
fetch "${base}/kubectl.sha256" "${tmp}/kubectl.sha256"
verify_sha256 "${tmp}/kubectl" "$(tr -d '[:space:]' < "${tmp}/kubectl.sha256")"

install -m 0755 "${tmp}/kubectl" "${TOOLS_BIN}/kubectl"
rm -rf "$tmp"
log "installed: $("${TOOLS_BIN}/kubectl" version --client | head -n1)"
