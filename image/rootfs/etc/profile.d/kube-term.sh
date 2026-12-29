# Sourced by every `bash --login` that ttyd starts (via /etc/profile): one
# per browser tab.
[ -n "${BASH_VERSION:-}" ] || return 0

_kt_sa=/var/run/secrets/kubernetes.io/serviceaccount

# ---- kubeconfig -------------------------------------------------------------
#
# Two files, merged by kubectl, helm and k9s (KUBECONFIG=<tab>:<shared>):
#
#   $HOME/.kube/config         shared by the pod's terminals: the cluster and
#                              the credentials. Written once, atomically.
#   /tmp/kube-term-tabs/<pid>  this terminal's own: one context, pointing at
#                              the shared cluster and user, with its own
#                              namespace. No credentials.
#
# So `kns` (or `kubectl config set-context --current --namespace`) changes the
# namespace of this tab only: kubectl writes a context back to the file that
# defines it.
#
# The shared file:
#   - Session pod (per-session mode): a copy of the kubeconfig the front made
#     for this pod: the front's API proxy, with this pod's token. No
#     ServiceAccount token is mounted.
#   - Single-pod mode: the pod's ServiceAccount. tokenFile is re-read on every
#     request, so the kubelet's token rotation keeps working.
_kt_shared="${HOME}/.kube/config"
if [ ! -s "$_kt_shared" ] && [ -n "${KUBE_TERM_KUBECONFIG:-}" ] && [ -r "$KUBE_TERM_KUBECONFIG" ]; then
  mkdir -p "${HOME}/.kube"
  _kt_tmp=$(mktemp "${HOME}/.kube/config.XXXXXX")
  cat "$KUBE_TERM_KUBECONFIG" > "$_kt_tmp"
  chmod 600 "$_kt_tmp"
  mv -f "$_kt_tmp" "$_kt_shared"
elif [ ! -s "$_kt_shared" ] && [ -r "${_kt_sa}/token" ]; then
  mkdir -p "${HOME}/.kube"
  _kt_tmp=$(mktemp "${HOME}/.kube/config.XXXXXX")
  cat > "$_kt_tmp" <<KUBECONFIG
apiVersion: v1
kind: Config
clusters:
  - name: kube-term
    cluster:
      server: https://kubernetes.default.svc
      certificate-authority: ${_kt_sa}/ca.crt
users:
  - name: kube-term
    user:
      tokenFile: ${_kt_sa}/token
contexts:
  - name: kube-term
    context:
      cluster: kube-term
      user: kube-term
      namespace: ${KUBE_TERM_DEFAULT_NAMESPACE:-default}
current-context: kube-term
KUBECONFIG
  chmod 600 "$_kt_tmp"
  mv -f "$_kt_tmp" "$_kt_shared"
fi

# The context name: the role in a session pod (so `kubectl config
# get-contexts` says which), else "tab". Both files' cluster and user are
# named kube-term.
_kt_ctx="${KUBE_TERM_ROLE:-tab}"
_kt_tabs=/tmp/kube-term-tabs
_kt_tab="${_kt_tabs}/$$.yaml"
if [ -s "$_kt_shared" ]; then
  mkdir -p "$_kt_tabs"
  chmod 700 "$_kt_tabs"
  # Tabs whose shell is gone (closed without running the exit trap).
  for _kt_f in "$_kt_tabs"/*.yaml; do
    [ -e "$_kt_f" ] || continue
    _kt_pid=${_kt_f##*/}; _kt_pid=${_kt_pid%.yaml}
    kill -0 "$_kt_pid" 2>/dev/null || rm -f "$_kt_f"
  done
  cat > "$_kt_tab" <<KUBECONFIG
apiVersion: v1
kind: Config
contexts:
  - name: ${_kt_ctx}
    context:
      cluster: kube-term
      user: kube-term
      namespace: ${KUBE_TERM_DEFAULT_NAMESPACE:-default}
current-context: ${_kt_ctx}
KUBECONFIG
  export KUBECONFIG="${_kt_tab}:${_kt_shared}"
  trap 'rm -f "$_kt_tab"' EXIT
else
  export KUBECONFIG="$_kt_shared"
fi
unset _kt_tmp _kt_f _kt_pid

# ---- completion, aliases, tools ---------------------------------------------

# kubectl's and helm's completion scripts need bash-completion.
if ! declare -F _init_completion >/dev/null && [ -r /usr/share/bash-completion/bash_completion ]; then
  . /usr/share/bash-completion/bash_completion
fi
source <(kubectl completion bash)
source <(helm completion bash)
alias k=kubectl
complete -o default -F __start_kubectl k

# k9s: a starting config (the skin, no update check) and k9s's bundled
# skins, copied once per pod into $HOME (shared by all sessions). k9s reads
# skins only from its own config directory. The skin is the chart's
# clientOptions.k9sSkin (KUBE_TERM_K9S_SKIN), if it names a bundled skin;
# else the config's one-light.
if command -v k9s >/dev/null; then
  _kt_k9s="${XDG_CONFIG_HOME:-$HOME/.config}/k9s"
  if [ ! -e "${_kt_k9s}/config.yaml" ]; then
    mkdir -p "${_kt_k9s}/skins"
    cp -n /usr/local/share/k9s/skins/*.yaml "${_kt_k9s}/skins/" 2>/dev/null || true
    cp -n /usr/local/share/kube-term/k9s-config.yaml "${_kt_k9s}/config.yaml" 2>/dev/null || true
    if [ -n "${KUBE_TERM_K9S_SKIN:-}" ]; then
      if [ -f "${_kt_k9s}/skins/${KUBE_TERM_K9S_SKIN}.yaml" ]; then
        sed -i "s/^\(    skin:\).*/\1 ${KUBE_TERM_K9S_SKIN}/" "${_kt_k9s}/config.yaml"
      else
        echo "kube-term: no k9s skin '${KUBE_TERM_K9S_SKIN}' (clientOptions.k9sSkin): k9s uses one-light" >&2
      fi
    fi
  fi
  unset _kt_k9s
fi
# xterm.js renders 24-bit color; tools like k9s use it when told so.
export COLORTERM=truecolor

# ---- namespace ---------------------------------------------------------------

# _kt_ns: this tab's namespace, read from the tab's file without running
# kubectl (the prompt calls it every time).
_kt_ns() {
  local line ns=
  if [ -r "$_kt_tab" ]; then
    while IFS= read -r line; do
      case $line in *namespace:*) ns=${line#*namespace:}; ns=${ns//[[:space:]\"\']/} ;; esac
    done < "$_kt_tab"
    printf '%s' "${ns:-default}"
  else
    kubectl config view --minify -o jsonpath='{..namespace}' 2>/dev/null
  fi
}

# kns [namespace]: show or change this tab's default namespace (kubectl, helm,
# k9s). Other tabs keep theirs.
kns() {
  if [ -z "${1:-}" ]; then
    _kt_ns; echo
  elif [ "$1" = "-h" ] || [ "$1" = "--help" ]; then
    echo "kns [namespace]: show or change this terminal's default namespace"
  else
    kubectl config set-context --current --namespace "$1" >/dev/null && echo "default namespace: $1"
    if ! kubectl get namespace "$1" >/dev/null 2>&1; then
      echo "  (namespace $1 doesn't exist, or you can't see it)" >&2
    fi
  fi
}
_kt_kns_complete() {
  [ "$COMP_CWORD" -eq 1 ] || return 0
  local names
  names=$(kubectl get namespaces -o jsonpath='{.items[*].metadata.name}' 2>/dev/null)
  COMPREPLY=($(compgen -W "$names" -- "${COMP_WORDS[1]}"))
}
complete -F _kt_kns_complete kns

# k9s remembers the last namespace per context in its own (shared) state, so
# start it in this tab's namespace. A -n given here still wins.
if command -v k9s >/dev/null; then
  k9s() { command k9s --namespace "$(_kt_ns)" "$@"; }
fi

# ---- who am I ----------------------------------------------------------------

# Is this terminal cluster-admin (every verb on every resource)? Asked once,
# for the prompt's color and the banner. In a session the role decides; in
# single-pod mode, KUBE_TERM_SHARED_ROLE (the Helm chart's singlePod role;
# unset means appDev).
_kt_admin=
if [ -s "$_kt_shared" ] && { [ -n "${KUBE_TERM_SESSION:-}" ] || [ "${KUBE_TERM_SHARED_ROLE:-appDev}" != appDev ]; } &&
   [ "$(kubectl auth can-i '*' '*' --all-namespaces 2>/dev/null)" = yes ]; then
  _kt_admin=1
fi

# Prompt: role (session pods) or k8s, and this tab's namespace. Red for a
# cluster-admin role, as a reminder.
if [ -n "$_kt_admin" ]; then
  _kt_color='1;31'
else
  _kt_color='36'
fi
PS1='\[\e['"${_kt_color}"'m\]'"${KUBE_TERM_ROLE:-k8s}"'\[\e[0m\]:$(_kt_ns) \w \$ '
unset _kt_color

# ---- banner ------------------------------------------------------------------

if [ ! -s "$_kt_shared" ]; then
  echo "No kubeconfig: kubectl has no cluster to talk to."
elif [ -n "${KUBE_TERM_SESSION:-}" ]; then
  echo "kube-term: ${KUBE_TERM_USER:-?} in role ${KUBE_TERM_ROLE:-?} (Kubernetes group ${KUBE_TERM_GROUP:-?})"
  if [ -n "$_kt_admin" ]; then
    printf '  \e[1;31mThis role is cluster-admin: every action on every resource.\e[0m\n'
  else
    echo "  Rights: what ${KUBE_TERM_GROUP:-the group} is bound to   (kubectl auth can-i --list -n <namespace>)"
    if [ "$(kubectl auth can-i create namespaces 2>/dev/null)" = yes ] && [ -n "${KUBE_TERM_NAMESPACES:-}" ]; then
      echo "  App namespaces: ${KUBE_TERM_NAMESPACES}   (create with: appns create <name>)"
    fi
  fi
  cat <<BANNER
  Namespace: $(_kt_ns), this terminal only   (change with: kns <name>)
  Files: this role's own pod, kept until its last terminal closes
  Tools: kubectl (k), helm, k9s, curl, openssl   (kubectl auth whoami: who Kubernetes sees)
BANNER
elif [ "${KUBE_TERM_SHARED_ROLE:-appDev}" = appDev ]; then
  cat <<BANNER
kube-term: logged in as ${TTYD_USER:-?} (role: app-dev, shared by all kube-term users)
  Full control:  ${KUBE_TERM_NAMESPACES:-?}   (create with: appns create <name>)
  Read-only:     everything else (no Secrets; no exec outside your namespaces)
  Namespace: $(_kt_ns), this terminal only   (change with: kns <name>)
  Tools: kubectl (k), helm, k9s, curl, openssl
BANNER
else
  echo "kube-term: logged in as ${TTYD_USER:-?} (one terminal pod, shared by all kube-term users)"
  if [ -n "$_kt_admin" ]; then
    printf '  \e[1;31mEveryone here is cluster-admin: every action on every resource.\e[0m\n'
  else
    echo "  Rights: what ServiceAccount ${KUBE_TERM_SERVICEACCOUNT:-kube-term} is bound to   (kubectl auth can-i --list -n <namespace>)"
  fi
  cat <<BANNER
  Namespace: $(_kt_ns), this terminal only   (change with: kns <name>)
  Tools: kubectl (k), helm, k9s, curl, openssl
BANNER
fi
unset _kt_sa
