![logo]

![Version] [![Unit tests]][unit-test.yml] [![Go Vuln Check]][vulncheck.yml]
[![Artifact HUB]][artifacthub] ![coverage]

# Kube-term

Kube-term is a kubernetes app that provides users with a browser-based terminal
**_in cluster_** running [kubectl], [helm], and [k9s] in a Pod. It also includes
other useful tools like `curl`, `yq`, `jq`, and `openssl`. (Other tools can be
added either by apk add, or adding an install script into `image/tools.d` and
re-generating the image.)

Kube-term supports both OIDC auth, and basic auth. Helm values map each user to
one of three kube-term roles: AppDev, DevOps, or External. A _role_ is a set of
RBAC assigned to the user when they access the terminal:

* **AppDev:** This role has read access to most of the cluster and namespace admin
  for namespaces the chart installer specifies in Helm values. Permissions are
  limited to prevent this role from performing privilege escalation. The intent is
  a serviceable role for app devs to troubleshoot their Production clusters safely
  (safely, that is, from the perspective of DevOps.)
* **DevOps:** The DevOps role is cluster admin: has full access to the cluster.
* **External:** The chart grants this role nothing. You bind your own RBAC to the
  role's group after install, for cases the other two roles don't fit.

Kube-term is exposed to external users using an `HTTPRoute` that the chart
creates - and can support HTTP and HTTPS with 1-way TLS and mTLS since these
concerns are all delegated to the Gateway API in Kubernetes.

## Two modes

Kube-term can run in two modes:

* **Per-Session:** In per-session mode (the default), each user/role gets their
  own pod.
* **Single Pod:** In single pod mode, there is one shared terminal and one role
  for all users. This is a good way to quickly evaluate the functionality of
  kube-term. Everyone shares the terminal container: its `$HOME`, its processes
  and its Kubernetes identity. Each tab does have its own kubeconfig context file
  (`/tmp/kube-term-tabs/<pid>.yaml`), so `kns` changes one tab's namespace only.

## Goals of the project

The project goals are to provide a managed environment for teams to interact with
their Kubernetes clusters from a terminal running inside the cluster without
having to worry about tool installs and configuration / authentication details.

1. Gives app teams cluster access for supporting their applications without
   kubeconfigs, credentials or tools on their machines.
2. Enables least privilege by default: The AppDev role has read everywhere except
   Secrets, write only in their team's own namespaces, enforced by RBAC and
   admission policies.
3. When Kubernetes auditing is enabled, kube-term attributes every action to a
   person in per-session mode while RBAC stays group-based.
4. In per-session mode, there are no standing credentials in terminals: session
   pods get a token valid only through kube-term and scoped to the configurable
   login session (`sessionMax`, 8 hours by default). With basic auth, which has no
   login session, the token lasts as long as the session pod, which Kubernetes
   stops `sessionMax` plus a minute after it starts.
5. Integrates with enterprise capabilities: OIDC (e.g. Keycloak), Gateway API, TLS
   at the gateway, private CAs, and mirrored images installed from corp OCI
   mirrors.
6. Is simple to install and manage: one image, one chart, no state to back up,
   e.g. installable with Argo CD or OpenTofu/Terraform, customizable through Helm
   values.

## Quick start

Kube-term has been tested in the following environment:

- Kubernetes 1.30+
- Gateway API and a pre-existing cluster `Gateway`
- An optional OIDC IdP (basic auth otherwise)

Install Steps:

To quickly assess kube-term, install in basic auth. Later, configure OIDC
integration and PKI if available:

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
   CHARTVER=N.N.N &&\
   helm upgrade --install kube-term oci://ghcr.io/aceeric/charts/kube-term\
     --version $CHARTVER\
     --namespace kube-term\
     --create-namespace\
     --values kube-term-values.yaml
   ```
4. Browse to `https://devcluster.myco.org/terminal` and log in as `sally`.
5. Try:
   - `k auth whoami`
   - `k auth can-i --list`
   - `k get po -A -owide`
   - `k9s`
   - `appns create appdev-1` (then `kns appdev-1`)
   - etc.

The full documentation is at [aceeric.github.io/kube-term].

[kubectl]: https://kubernetes.io/docs/reference/kubectl/kubectl/
[helm]: https://github.com/helm/helm
[k9s]: https://k9scli.io/
[aceeric.github.io/kube-term]: https://aceeric.github.io/kube-term
[logo]: resources/kube-term-logo.svg
[Version]: https://img.shields.io/github/v/tag/aceeric/kube-term?label=Version&style=rounded-square
[coverage]: https://raw.githubusercontent.com/aceeric/kube-term/badges/.badges/main/coverage.svg
[Unit tests]: https://github.com/aceeric/kube-term/actions/workflows/unit-test.yml/badge.svg
[unit-test.yml]: https://github.com/aceeric/kube-term/actions/workflows/unit-test.yml
[Go Vuln Check]: https://github.com/aceeric/kube-term/actions/workflows/vulncheck.yml/badge.svg
[vulncheck.yml]: https://github.com/aceeric/kube-term/actions/workflows/vulncheck.yml
[Artifact HUB]: https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/kube-term
[artifacthub]: https://artifacthub.io/packages/search?repo=kube-term
