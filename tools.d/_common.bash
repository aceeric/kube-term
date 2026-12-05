# Shared helpers for tools.d installers. Sourced, never run directly.
# The Dockerfile runs every tools.d/[0-9]*.sh in order; files starting with
# "_" are skipped, so this one is only loaded via `source`.
#
# To add a tool: copy an existing NN-name.sh, change the repo/URLs, and pick a
# number for its position in the order. Nothing else needs to change.

set -euo pipefail

# Where installers put binaries. The final image copies this directory.
TOOLS_BIN="${TOOLS_BIN:-/opt/tools/bin}"
mkdir -p "$TOOLS_BIN"

log() { echo "[${TOOL:-tools}] $*"; }

# Upstreams name architectures two ways: Go style (amd64) and kernel style (x86_64).
case "$(uname -m)" in
  x86_64)        ARCH=amd64; UARCH=x86_64 ;;
  aarch64|arm64) ARCH=arm64; UARCH=aarch64 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
export ARCH UARCH

# resolve_tag <owner/repo> <requested version> <tag prefix>
#   requested ""            -> newest stable X.Y.Z tag
#   requested "1.35"/"v1.35" -> newest patch release of that minor
#   requested "1.35.2"      -> used as given
# Version lookups use `git ls-remote` against github.com rather than the GitHub
# REST API, so they are not subject to the API's anonymous rate limit.
resolve_tag() {
  local repo=$1 req=${2#v} prefix=$3 pattern tag
  if [[ -z $req ]]; then
    pattern="^${prefix}[0-9]+\.[0-9]+\.[0-9]+$"
  elif [[ $req =~ ^[0-9]+\.[0-9]+$ ]]; then
    pattern="^${prefix}${req//./\\.}\.[0-9]+$"
  else
    echo "${prefix}${req}"
    return 0
  fi
  tag=$(git ls-remote --tags --refs "https://github.com/${repo}.git" \
        | awk -F/ '{print $NF}' | grep -E "$pattern" | sort -V | tail -n1 || true)
  if [[ -z $tag ]]; then
    echo "no tag matching ${pattern} in ${repo}" >&2
    return 1
  fi
  echo "$tag"
}

# fetch <url> <destination file>
fetch() { curl -fsSL --retry 3 --retry-delay 2 -o "$2" "$1"; }

# verify_sha256 <file> <expected sha256>
verify_sha256() {
  if ! echo "$2  $1" | sha256sum -c - >/dev/null 2>&1; then
    echo "checksum mismatch for $1" >&2
    exit 1
  fi
  log "sha256 verified"
}
