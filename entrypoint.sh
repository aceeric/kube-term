#!/usr/bin/env bash
# Starts ttyd. Every browser connection gets its own `bash --login`.
set -euo pipefail

: "${TTYD_CREDENTIAL:?set TTYD_CREDENTIAL to user:password (the kube-term-auth Secret)}"
credential=$TTYD_CREDENTIAL
# Keep the credential out of the environment of the shells ttyd starts.
# (It is still visible to terminal users on ttyd's command line; see README.)
unset TTYD_CREDENTIAL

exec ttyd \
  --port "${TTYD_PORT:-7681}" \
  --credential "$credential" \
  --writable \
  --check-origin \
  --client-option titleFixed=kube-term \
  bash --login
