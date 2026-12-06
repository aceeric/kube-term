#!/usr/bin/env bash
# Verify the app-dev role from OUTSIDE kube-term, with an admin kubeconfig.
#
# Impersonates kube-term's ServiceAccount and checks every expected allow and
# deny: RBAC with `kubectl auth can-i`, admission policy with server-side
# dry-run (nothing is created). Exits non-zero if any check fails.
#
#   test/verify-role.sh            # or: task verify-role
set -uo pipefail

SA="${KUBE_TERM_SA:-system:serviceaccount:kube-term:kube-term}"
# Prefix shared by the three kube-term-app-dev-* admission policies.
POLICY="kube-term-app-dev"
AS=(--as="$SA")
pass=0; fail=0

ok()  { printf '  PASS  %s\n' "$1"; pass=$((pass + 1)); }
bad() { printf '  FAIL  %s\n' "$1"; [[ -n ${2:-} ]] && printf '        %s\n' "$2"; fail=$((fail + 1)); }

# can <verb> <resource> [kubectl args...]
can() {
  local desc="can    $*"
  if kubectl auth can-i "$@" "${AS[@]}" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}
cannot() {
  local desc="cannot $*"
  if kubectl auth can-i "$@" "${AS[@]}" >/dev/null 2>&1; then bad "$desc"; else ok "$desc"; fi
}

# admitted <description> <yaml>: server dry-run create must succeed
# (AlreadyExists also counts: it means admission passed).
admitted() {
  local out
  if out=$(kubectl create --dry-run=server "${AS[@]}" -f - <<<"$2" 2>&1) || [[ $out == *AlreadyExists* || $out == *"already exists"* ]]; then
    ok "admit  $1"
  else
    bad "admit  $1" "$out"
  fi
}

# policy_denies <description> <yaml>: must be refused BY A kube-term-app-dev-*
# ADMISSION POLICY.
# An RBAC denial doesn't count: some of these are allowed by RBAC on purpose,
# and the policy is what stops them.
policy_denies() {
  local out
  if out=$(kubectl create --dry-run=server "${AS[@]}" -f - <<<"$2" 2>&1); then
    bad "deny   $1" "request was ADMITTED"
  elif [[ $out == *"$POLICY"* ]]; then
    ok "deny   $1"
  else
    bad "deny   $1" "denied, but not by $POLICY: $out"
  fi
}

ns_yaml()  { printf 'apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n%s' "$1" "${2:-}"; }
psa_labels=$'  labels:\n    pod-security.kubernetes.io/enforce: baseline\n'
rb_yaml() {
  cat <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: kube-term-verify
  namespace: $1
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
  - kind: ServiceAccount
    name: kube-term
    namespace: kube-term
EOF
}

echo "Verifying the app-dev role as ${SA}"
echo
echo "Read access"
can list pods -A
can list deployments -n kube-system
can list nodes
can list namespaces
can list customresourcedefinitions
can get pods --subresource=log -n kube-system

echo
echo "No Secrets, exec or proxy outside the app namespaces"
cannot list secrets -A
cannot get secrets -n kube-system
cannot get secrets -n kube-term
cannot create pods --subresource=exec -n kube-system
cannot get pods --subresource=exec -n kube-system      # the WebSocket exec path
cannot create pods --subresource=portforward -n kube-system
cannot get nodes --subresource=proxy                   # kubelet exec via nodes/proxy
cannot get services --subresource=proxy -n kube-system
cannot create serviceaccounts --subresource=token -n kube-system

echo
echo "No writes outside the app namespaces"
cannot create deployments -n kube-system
cannot create deployments -n kube-term
cannot delete pods -n kube-term
cannot delete namespace/kube-system
cannot delete namespace/kube-term
cannot patch namespace/appdev1
cannot create clusterroles
cannot create clusterrolebindings
cannot create customresourcedefinitions
cannot create mutatingwebhookconfigurations
cannot create validatingadmissionpolicies
cannot delete validatingadmissionpolicies
cannot impersonate users
cannot impersonate groups
cannot impersonate serviceaccounts -n kube-system

echo
echo "App namespace lifecycle (RBAC)"
can create namespaces
can delete namespace/appdev1
can delete namespace/appdev2

echo
echo "App namespace lifecycle (admission policy)"
admitted      "namespace appdev2 with Pod Security labels" "$(ns_yaml appdev2 "$psa_labels")"
policy_denies "namespace jailbreak"                        "$(ns_yaml jailbreak "$psa_labels")"
policy_denies "namespace appdev2 without Pod Security labels" "$(ns_yaml appdev2)"
policy_denies "RoleBinding to cluster-admin in kube-system" "$(rb_yaml kube-system)"
policy_denies "RoleBinding to cluster-admin in kube-term"   "$(rb_yaml kube-term)"

for ns in appdev1 appdev2; do
  echo
  if ! kubectl get namespace "$ns" >/dev/null 2>&1; then
    echo "Inside $ns: skipped (namespace doesn't exist; run 'appns create $ns' in kube-term)"
    continue
  fi
  echo "Inside $ns"
  if kubectl auth can-i create deployments -n "$ns" "${AS[@]}" >/dev/null 2>&1; then
    can create deployments -n "$ns"
    can get secrets -n "$ns"
    can create pods --subresource=exec -n "$ns"
    can create roles -n "$ns"
    admitted "RoleBinding in $ns" "$(rb_yaml "$ns")"
    policy_denies "Service with externalIPs in $ns" "$(cat <<EOF
apiVersion: v1
kind: Service
metadata:
  name: kube-term-verify
  namespace: $ns
spec:
  ports: [{port: 80}]
  externalIPs: [203.0.113.10]
EOF
)"
  else
    bad "full control in $ns" "namespace exists but has no RoleBinding for kube-term; run 'appns create $ns'"
  fi
done

echo
echo "${pass} passed, ${fail} failed"
[[ $fail -eq 0 ]]
