# Sourced by every `bash --login` that ttyd starts (via /etc/profile).
[ -n "${BASH_VERSION:-}" ] || return 0

# Tab completion. kubectl's and helm's completion scripts need bash-completion.
if ! declare -F _init_completion >/dev/null && [ -r /usr/share/bash-completion/bash_completion ]; then
  . /usr/share/bash-completion/bash_completion
fi
source <(kubectl completion bash)
source <(helm completion bash)
alias k=kubectl
complete -o default -F __start_kubectl k

# Show the namespace kubectl defaults to (the pod's own, via in-cluster config).
_sa_dir=/var/run/secrets/kubernetes.io/serviceaccount
_ns=$(cat "$_sa_dir/namespace" 2>/dev/null || echo "no-cluster")
PS1="\[\e[36m\]k8s\[\e[0m\]:${_ns} \w \$ "

if [ -r "$_sa_dir/token" ]; then
  echo "kubectl and helm act as this pod's ServiceAccount (namespace: ${_ns})."
  echo "Try: kubectl auth whoami"
else
  echo "No ServiceAccount token mounted: kubectl has no cluster to talk to."
fi
unset _sa_dir _ns
