# Install

Kube-term is installed with Helm.

## Tested Environment

|Capability|Remark|
|-|-|
|**Kubernetes 1.30+** | Kube-term deploys a `ValidatingAdmissionPolicy` to guard against privilege escalation|
|**Gateway API CRDs** | And an existing Gateway (kube-term does not create one). TLS at the Gateway is recommended; plain HTTP works. `httpRoute.parentRef` in values. The route has no hostname unless `httpRoute.hostname` is set|
|**A CNI** | ...that enforces `NetworkPolicy` (if netpols are enabled in values)|
|**Cluster Admin** | The installer needs cluster-admin: the chart creates `ClusterRoles` and bindings, binds `cluster-admin` (DevOps roles; AppDev's `bind` right), and grants impersonation|
|**If OIDC is enabled** | You'll need: 1) The redirect URI `<externalUrl><basePath>/oauth2/callback`, 2) The groups claim (`groupsClaim`, default `groups`) in the ID token, 3) Client ID & secret, 4) Egress to the IdP, and 5) Optionally, a CA in `auth.oidc.tls.ca` for 1-way TLS from kube-term to the IdP, only if the IdP's certificate isn't trusted by the image's system CAs|
|**A dedicated namespace** | Holds session credentials (Secrets) and session pods. Only cluster admin should read its Secrets. Pod Security `restricted` admits everything the chart and the front create (check your own `front.initContainers`/`extraContainers`)|
|**One install per cluster** | The group prefix `kube-term:` and the session user `kube-term:session` are fixed.|


## Important Values (for the chart installer)

- `mode`, `externalUrl` (required for OIDC: it makes the redirect URL and the
  cookie's Secure flag), `basePath`, `httpRoute.*`.
- `auth.oidc` or `auth.basic`, only one enabled (the chart fails otherwise).
- `auth.oidc.groups`: the groups allowed to log in. Names must work as a URL path
  segment (letters, digits, `.`, `_`, `-`; a leading `/` is ignored). Per-session,
  each needs a `role`; AppDev also `namespaces`.
- `auth.basic.users`: `username` (lower case, digits, `-`), `password` (plain text
  in values; generate it in the tooling that runs the install), per-session `role`
  and `namespaces`. Each user is their own role, group
  `kube-term:user-<username>`.
- `auth.*.singlePod`: required for `mode: singlePod`; then only group names /
  usernames and passwords are used from the lists.
- The chart refuses inconsistent values with a message (both auth methods, AppDev
  without namespaces, duplicate groups, a theme that isn't JSON, a quota below the
  pod cap, ...); `values.schema.json` refuses unknown keys and wrong types.

## Quick Start (Basic Auth)

1. Determine the features of your existing cluster Gateway. (Kube-term doesn't
   create a Gateway.) This example assumes that your gateway terminates TLS, the
   browser has your certs, and the Gateway is `default` in the `istio-ingress`
   namespace and serves over fictional hostname `devcluster.myco.org`. (Of course
   you can always skip all that and port-forward to the kube-term service.)
2. Create a minimal `values.yaml` file that enables basic auth, and maps one
   allowed user to the `appdev` role with namespace owner for `appdev-1` &
   `project-x` namespaces. Same assumptions on pre-existing GWAPI resources in the
   cluster - tune as needed:
   ```sh
   cat <<EOF > kube-term-values.yaml
   httpRoute:
     enabled: true
     parentRef:
       group: gateway.networking.k8s.io
       kind: Gateway
       name: default
       namespace: istio-ingress
   auth:
     basic:
       enabled: true
       users:
         - username: sally
           password: Gw&6Zw#4Mi(7Aq@-
           role: appdev
           namespaces:
             - appdev-1
             - project-x
   EOF
   ```
3. Determine the current latest chart version, and install:
   ```sh
   helm upgrade --install kube-term oci://ghcr.io/aceeric/charts/kube-term\
     --version N.N.N\
     --namespace kube-term\
     --create-namespace\
     --values kube-term-values.yaml
   ```
4. Browse to `https://devcluster.myco.org/terminal` and log in as `sally`.
5. Try:
    * `k auth whoami`
    * `k auth can-i --list`
    * `k get po -A -owide`
    * `k9s`
    * `appns create appdev-1` (then `kns appdev-1`)
    * etc.
6. Change role to `devops` and reinstall to test cluster-admin
