A kubeconfig has a cert
  The cert has O= and CN= e.g.: Subject: O = system:masters, CN = admin
  The O is a group so:
    k get clusterrolebinding cluster-admin -oyaml - binds to cluster role "cluster-admin"
    k get clusterrole cluster-admin -oyaml - Has "*" for everything

system:serviceaccounts


GROUP=system:serviceaccounts
k get clusterrolebinding -oyaml -oname --no-headers |\
 while read crb; do kubectl get $crb -oyaml | grep -F -q $GROUP && echo $crb; done

clusterrolebinding.rbac.authorization.k8s.io/system:cluster-trust-bundle-discovery
clusterrolebinding.rbac.authorization.k8s.io/system:service-account-issuer-discovery

GROUP=system:authenticated
k get clusterrolebinding -oyaml -oname --no-headers |\
 while read crb; do kubectl get $crb -oyaml | grep -F -q $GROUP && echo $crb; done

clusterrolebinding.rbac.authorization.k8s.io/system:basic-user
clusterrolebinding.rbac.authorization.k8s.io/system:discovery
clusterrolebinding.rbac.authorization.k8s.io/system:public-info-viewer


GROUP=system:serviceaccounts:kube-term
k get clusterrolebinding -oyaml -oname --no-headers |\
 while read crb; do kubectl get $crb -oyaml | grep -F -q $GROUP && echo $crb; done

Default service account

kubectl auth whoami
ATTRIBUTE                                           VALUE
Username                                            system:serviceaccount:kube-term:kube-term
UID                                                 149cc30d-98d4-4014-9949-92becb117269
Groups                                              [system:serviceaccounts system:serviceaccounts:kube-term system:authenticated]
Extra: authentication.kubernetes.io/credential-id   [JTI=70fc6909-6840-41bf-a701-fb2c8ba1ad40]
Extra: authentication.kubernetes.io/node-name       [hyperion]
Extra: authentication.kubernetes.io/node-uid        [f9ddb212-afb1-48d3-a191-74ded99ae584]
Extra: authentication.kubernetes.io/pod-name        [kube-term-6bc68f844b-lzfvf]
Extra: authentication.kubernetes.io/pod-uid         [6d18655f-67e8-461d-b528-458032abcdf4]

Claude created RBAC to bind kube-term svc account to edit in the namespace

Otherwise by default system:serviceaccounts and system:authenticated grant:

  - API Discovery (system:discovery & system:public-info-viewer). Allows the
    account to query non-resource API endpoints (such as /api, /apis, /version,
    and /healthz) so clients can discover which API versions exist and check
    cluster health.
  - Self-Subject Access Reviews (system:basic-user). Allows the account to
    create SelfSubjectAccessReview and SelfSubjectRulesReview requests, meaning
    it can ask the API server what permissions it currently holds.
  - OIDC Token Discovery (system:service-account-issuer-discovery). Allows the
    account to read /.well-known/openid-configuration and /openid/v1/jwks so
    workloads can verify service account tokens.



hard limits for dev user
1. No impersonation
2. Cannot create, update, or delete MutatingAdmissionWebhooks

Type



kubectl create ns jailbreak
kubectl -n jailbreak create sa jailbreak
kubectl create deployment jailbreak --image=busybox --dry-run=client -o yaml -- sleep 24h  |\
  kubectl set serviceaccount --local -f - jailbreak -o yaml | kubectl -n jailbreak apply -f -
kubectl create clusterrole jailbreak --verb=get,list,watch,create,update,patch,delete --resource='*.*'
kubectl create clusterrolebinding jailbreak --clusterrole=jailbreak --serviceaccount=jailbreak:jailbreak
kubectl -n jailbreak cp $(which kubectl) $(kubectl -n jailbreak get po -lapp=jailbreak -o jsonpath='{.items[*].metadata.name}'):/tmp
kubectl -n jailbreak exec -it $(kubectl -n jailbreak get po -lapp=jailbreak -o jsonpath='{.items[*].metadata.name}') -- sh



Very simple web UI with title "kube-term launcher" and one button: "Log in with basic auth"
Initially - basic auth against list of user/pass mounted from a secret with rows like user/pass/role
Later - supports OIDC for single click login using PKI cert in the browser
After login one new button "Launch a kube-term"
Launches kube-term pod with the user's identity
Launcher auto logs out after 5 minutes of inactivity

k get mutatingadmissionpolicies,mutatingadmissionpolicybindings,mutatingwebhookconfigurations,validatingadmissionpolicies,validatingadmissionpolicybindings,validatingwebhookconfigurations

CREATEING THE DEPLOYMENT WARNS

kubectl create ns appdev1
kubectl -n appdev1 create sa jailbreak
kubectl create deployment jailbreak --image=busybox --dry-run=client -o yaml -- sleep 24h  |\
  kubectl set serviceaccount --local -f - jailbreak -o yaml | kubectl -n appdev1 apply -f -
FAILS HERE:
kubectl create clusterrole jailbreak --verb=get,list,watch,create,update,patch,delete --resource='*.*'
kubectl create clusterrolebinding jailbreak --clusterrole=jailbreak --serviceaccount=jailbreak:jailbreak
kubectl -n appdev1 cp $(which kubectl) $(kubectl -n appdev1 get po -lapp=jailbreak -o jsonpath='{.items[*].metadata.name}'):/tmp
kubectl -n appdev1 exec -it $(kubectl -n appdev1 get po -lapp=jailbreak -o jsonpath='{.items[*].metadata.name}') -- sh


kubectl -n appdev1 create rolebinding jailbreak --clusterrole=cluster-admin --serviceaccount=jailbreak:jailbreak
