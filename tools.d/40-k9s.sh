#!/usr/bin/env bash
# k9s: official release tarball from GitHub, checked against the release's
# checksums.sha256. Also installs k9s's bundled skins (color schemes) from the
# same tag, which the login profile copies into each user's k9s config.
# Pin with the K9S_VERSION build arg, e.g. "0.60" or "0.60.0".
TOOL=k9s
source "$(dirname "$0")/_common.bash"

version=$(resolve_tag derailed/k9s "${K9S_VERSION:-}" v)
log "installing ${version} (${ARCH})"

tmp=$(mktemp -d)
file="k9s_Linux_${ARCH}.tar.gz"
base="https://github.com/derailed/k9s/releases/download/${version}"
fetch "${base}/${file}"           "${tmp}/${file}"
fetch "${base}/checksums.sha256"  "${tmp}/checksums.sha256"
expected=$(awk -v f="$file" '$2 == f {print $1}' "${tmp}/checksums.sha256")
[[ -n $expected ]] || { echo "no checksum for ${file} in checksums.sha256" >&2; exit 1; }
verify_sha256 "${tmp}/${file}" "$expected"

tar -xzf "${tmp}/${file}" -C "$tmp" k9s
install -m 0755 "${tmp}/k9s" "${TOOLS_BIN}/k9s"

# Skins: only the skins/ directory of the tag (git verifies the content).
skins_dir="${TOOLS_SHARE:-/opt/tools/share}/k9s/skins"
git clone --quiet --depth 1 --branch "$version" --filter=blob:none --sparse \
  https://github.com/derailed/k9s.git "${tmp}/src"
git -C "${tmp}/src" sparse-checkout set skins
mkdir -p "$skins_dir"
install -m 0644 "${tmp}/src/skins/"*.yaml "$skins_dir/"
install -m 0644 "${tmp}/src/LICENSE" "${skins_dir}/../LICENSE"
log "installed $(ls "$skins_dir" | wc -l) skins in ${skins_dir}"

rm -rf "$tmp"
log "installed: $("${TOOLS_BIN}/k9s" version --short | tr '\n' ' ')"
