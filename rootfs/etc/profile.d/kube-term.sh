# Sourced by every `bash --login` that ttyd starts (via /etc/profile).
[ -n "${BASH_VERSION:-}" ] || return 0

_kt_sa=/var/run/secrets/kubernetes.io/serviceaccount

# kubeconfig: the pod's ServiceAccount, with a default namespace of the first
# app namespace. A kubeconfig file (rather than kubectl's in-cluster fallback)
# is what lets `kns` switch namespaces. tokenFile is re-read on every request,
# so the kubelet's token rotation keeps working. $HOME is shared by all
# sessions, so it's written once (atomically) and then reused.
export KUBECONFIG="${HOME}/.kube/config"
if [ -r "${_kt_sa}/token" ] && [ ! -s "$KUBECONFIG" ]; then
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

if [ -n "${KUBE_TERM_SESSION:-}" ]; then
  _kt_where="(role: app-dev; your own session pod: files last until your last terminal closes)"
else
  _kt_where="(role: app-dev, shared by all kube-term users)"
fi
if [ -r "${_kt_sa}/token" ]; then
  cat <<EOF
kube-term: logged in as ${KUBE_TERM_USER:-${TTYD_USER:-?}} ${_kt_where}
  Full control:  ${KUBE_TERM_NAMESPACES:-?}   (create with: appns create <name>)
  Read-only:     everything else (no Secrets; no exec outside your namespaces)
  Default namespace: $(_kt_ns)   (change with: kns <name>)
  Tools: kubectl (k), helm, k9s, curl, openssl
EOF
else
  echo "No ServiceAccount token mounted: kubectl has no cluster to talk to."
fi
unset _kt_sa _kt_where
