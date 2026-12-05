#!/usr/bin/env bash
# helm: official release tarball from get.helm.sh, checked against its published sha256.
# Pin with the HELM_VERSION build arg, e.g. "3.19" or "4.3.2".
TOOL=helm
source "$(dirname "$0")/_common.bash"

version=$(resolve_tag helm/helm "${HELM_VERSION:-}" v)
log "installing ${version} (${ARCH})"

tmp=$(mktemp -d)
file="helm-${version}-linux-${ARCH}.tar.gz"
fetch "https://get.helm.sh/${file}"           "${tmp}/${file}"
fetch "https://get.helm.sh/${file}.sha256sum" "${tmp}/${file}.sha256sum"
verify_sha256 "${tmp}/${file}" "$(awk '{print $1}' "${tmp}/${file}.sha256sum")"

tar -xzf "${tmp}/${file}" -C "$tmp"
install -m 0755 "${tmp}/linux-${ARCH}/helm" "${TOOLS_BIN}/helm"
rm -rf "$tmp"
log "installed: $("${TOOLS_BIN}/helm" version --short)"
