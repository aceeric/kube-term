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

# TTYD_CLIENT_OPTIONS_FILE: the terminal's appearance, one ttyd client option
# per line, "key=value" (blank lines and lines starting with # are ignored).
# Each becomes `--client-option key=value`; ttyd sends them to the browser,
# where they configure xterm.js. ttyd reads a value as JSON when it can
# (numbers, true/false, {...} for theme), otherwise as a string. Mounted from
# ConfigMap kube-term-terminal-options (deploy/base/terminal-options.conf).
# A missing file means ttyd's defaults.
#
# Only these keys are accepted, so a typo stops the container instead of
# being ignored by the browser:
allowed=" fontSize fontFamily theme fontWeight fontWeightBold lineHeight letterSpacing
          cursorStyle cursorBlink scrollback disableLeaveAlert rendererType "
options_file=${TTYD_CLIENT_OPTIONS_FILE:-/etc/kube-term/terminal/client-options}

# The browser tab's title: the role, in a session pod, so that tabs in
# different roles are told apart.
title=kube-term
if [[ -n ${KUBE_TERM_ROLE:-} ]]; then
  title="kube-term: ${KUBE_TERM_ROLE}"
fi
client_options=(--client-option "titleFixed=${title}")
if [[ -f $options_file ]]; then
  n=0
  while IFS= read -r line || [[ -n $line ]]; do
    n=$((n + 1))
    line=${line%$'\r'}
    [[ $line =~ ^[[:space:]]*(#|$) ]] && continue
    key=${line%%=*}
    value=${line#*=}
    fail() { echo "kube-term: $options_file line $n: $1" >&2; exit 1; }
    [[ $line == *=* && -n $key && -n $value ]] || fail "expected key=value, got '$line'"
    [[ $allowed == *[[:space:]]$key[[:space:]]* ]] || fail "unknown option '$key' (allowed:$(tr -s ' \n' ' ' <<<"$allowed"))"
    # ttyd splits at '=' and drops everything after a second one.
    [[ $value != *=* ]] || fail "'$key': the value can't contain '='"
    if [[ $key == theme && ! $value =~ ^\{.*\}$ ]]; then
      fail "'theme' must be a JSON object on one line: {\"background\":\"#ffffff\",...}"
    fi
    client_options+=(--client-option "$key=$value")
  done <"$options_file"
fi

# Two ways to run, depending on where the terminal runs:
#
# - Beside the front, in the same pod (single mode): ttyd listens on the pod's
#   loopback interface only and trusts the user header the front adds.
# - In a session pod (per-session mode, TTYD_CREDENTIAL_FILE set): ttyd
#   listens on the pod network, so it requires the front's per-pod credential
#   (HTTP basic auth) instead, read from the session Secret.
if [[ -n ${TTYD_CREDENTIAL_FILE:-} ]]; then
  credential=$(<"$TTYD_CREDENTIAL_FILE")
  [[ $credential == *:* ]] || { echo "kube-term: no user:password in $TTYD_CREDENTIAL_FILE" >&2; exit 1; }
  access=(--credential "$credential")
else
  access=(--interface lo --auth-header "${TTYD_AUTH_HEADER:-X-Kube-Term-User}")
fi

# TTYD_BASE_PATH: the URL prefix ttyd serves under, e.g. /terminal (the
# HTTPRoute's path). Empty means serve at /.
exec ttyd \
  --port "${TTYD_PORT:-7681}" \
  "${access[@]}" \
  ${TTYD_BASE_PATH:+--base-path "$TTYD_BASE_PATH"} \
  --writable \
  --check-origin \
  "${client_options[@]}" \
  bash --login
