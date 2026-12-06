#!/usr/bin/env bash
# Starts ttyd in the "terminal" container. Every browser connection gets its
# own `bash --login`.
#
# ttyd does no authentication of its own: it listens on the pod's loopback
# interface only, so it's reachable only from inside the pod, and it accepts a
# request only if it carries the user header that kube-term-front (the
# "front" container) adds after authenticating the user. The front removes any
# copy of that header a client sends.
set -euo pipefail

# TTYD_BASE_PATH: the URL prefix ttyd serves under, e.g. /terminal (the
# HTTPRoute's path). Empty means serve at /.
exec ttyd \
  --port "${TTYD_PORT:-7681}" \
  --interface lo \
  --auth-header "${TTYD_AUTH_HEADER:-X-Kube-Term-User}" \
  ${TTYD_BASE_PATH:+--base-path "$TTYD_BASE_PATH"} \
  --writable \
  --check-origin \
  --client-option titleFixed=kube-term \
  bash --login
