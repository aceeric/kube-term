# Sourced by every `bash --login` that ttyd starts (via /etc/profile).
[ -n "${BASH_VERSION:-}" ] || return 0

_kt_sa=/var/run/secrets/kubernetes.io/serviceaccount

# kubeconfig, in $HOME so that `kns` can switch namespaces. $HOME is shared
# by the pod's terminals, so it's written once (atomically) and then reused.
#   - Session pod (per-session mode): a copy of the kubeconfig the front made
#     for this pod: the front's API proxy, with this pod's token. No
#     ServiceAccount token is mounted.
#   - Single-pod mode: the pod's ServiceAccount, with a default namespace of
#     the first app namespace. tokenFile is re-read on every request, so the
#     kubelet's token rotation keeps working.
export KUBECONFIG="${HOME}/.kube/config"
if [ ! -s "$KUBECONFIG" ] && [ -n "${KUBE_TERM_KUBECONFIG:-}" ] && [ -r "$KUBE_TERM_KUBECONFIG" ]; then
  mkdir -p "${HOME}/.kube"
  _kt_tmp=$(mktemp "${HOME}/.kube/config.XXXXXX")
  cat "$KUBE_TERM_KUBECONFIG" > "$_kt_tmp"
  chmod 600 "$_kt_tmp"
  mv -f "$_kt_tmp" "$KUBECONFIG"
  unset _kt_tmp
elif [ -r "${_kt_sa}/token" ] && [ ! -s "$KUBECONFIG" ]; then
  mkdir -p "${HOME}/.kube"
  _kt_tmp=$(mktemp "${HOME}/.kube/config.XXXXXX")
  cat > "$_kt_tmp" <<EOF
apiVersion: v1
kind: Config
clusters:
  - name: in-cluster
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
      cluster: in-cluster
      user: kube-term
      namespace: ${KUBE_TERM_DEFAULT_NAMESPACE:-default}
current-context: kube-term
EOF
  chmod 600 "$_kt_tmp"
  mv -f "$_kt_tmp" "$KUBECONFIG"
  unset _kt_tmp
fi

# Tab completion. kubectl's and helm's completion scripts need bash-completion.
if ! declare -F _init_completion >/dev/null && [ -r /usr/share/bash-completion/bash_completion ]; then
  . /usr/share/bash-completion/bash_completion
fi
source <(kubectl completion bash)
source <(helm completion bash)
alias k=kubectl
complete -o default -F __start_kubectl k

# k9s: a starting config (light skin, no update check) and k9s's bundled
# skins, copied once per pod into $HOME (shared by all sessions). k9s reads
# skins only from its own config directory.
if command -v k9s >/dev/null; then
  _kt_k9s="${XDG_CONFIG_HOME:-$HOME/.config}/k9s"
  if [ ! -e "${_kt_k9s}/config.yaml" ]; then
    mkdir -p "${_kt_k9s}/skins"
    cp -n /usr/local/share/k9s/skins/*.yaml "${_kt_k9s}/skins/" 2>/dev/null || true
    cp -n /usr/local/share/kube-term/k9s-config.yaml "${_kt_k9s}/config.yaml" 2>/dev/null || true
  fi
  unset _kt_k9s
fi
# xterm.js renders 24-bit color; tools like k9s use it when told so.
export COLORTERM=truecolor

# kns <namespace>: change the default namespace for kubectl and helm.
kns() {
  if [ -z "${1:-}" ]; then
    kubectl config view --minify -o jsonpath='{..namespace}'; echo
  else
    kubectl config set-context --current --namespace "$1" >/dev/null && echo "default namespace: $1"
  fi
}

# Prompt shows the current default namespace.
_kt_ns() { kubectl config view --minify -o jsonpath='{..namespace}' 2>/dev/null; }
PS1='\[\e[36m\]k8s\[\e[0m\]:$(_kt_ns) \w \$ '

if [ ! -s "$KUBECONFIG" ]; then
  echo "No kubeconfig: kubectl has no cluster to talk to."
elif [ -n "${KUBE_TERM_SESSION:-}" ]; then
  cat <<EOF
kube-term: logged in as ${KUBE_TERM_USER:-?}, role ${KUBE_TERM_ROLE:-?}
  Kubernetes sees you as group ${KUBE_TERM_GROUP:-?}   (kubectl auth whoami)
  Rights: whatever that group is bound to   (kubectl auth can-i --list)
  App namespaces: ${KUBE_TERM_NAMESPACES:-none}   (create with: appns create <name>, if your role may)
  Default namespace: $(_kt_ns)   (change with: kns <name>)
  This role's own pod: files last until its last terminal closes.
  Tools: kubectl (k), helm, k9s, curl, openssl
EOF
else
  cat <<EOF
kube-term: logged in as ${TTYD_USER:-?} (role: app-dev, shared by all kube-term users)
  Full control:  ${KUBE_TERM_NAMESPACES:-?}   (create with: appns create <name>)
  Read-only:     everything else (no Secrets; no exec outside your namespaces)
  Default namespace: $(_kt_ns)   (change with: kns <name>)
  Tools: kubectl (k), helm, k9s, curl, openssl
EOF
fi
unset _kt_sa
