# Kube-term

![logo]

## What is _Kube-term_?

Kube-term is a kubernetes app that provides users with a browser-based terminal
**_running inside a Pod_** with [kubectl], [helm], and [k9s]. It also includes
other useful tools like `curl`, `yq`, `jq`, and `openssl`. (Other tools can be
added either by apk add, or adding an install script into `image/tools.d` and
re-generating the image.)

This gives application developers and infrastructure maintainers a ready-made
environment to troubleshoot and maintain running clusters.

Kube-term supports both OIDC auth, and basic auth. Helm values map each user to
one of three kube-term _roles_: AppDev, DevOps, or External. A Kube-term _role_ is
a set of RBAC assigned to the user when they access the terminal:

* **AppDev:** This role has read access to most of the cluster and namespace admin
  for namespaces the chart installer specifies in Helm values. Permissions are
  limited to prevent this role from performing privilege escalation. The intent is
  a serviceable role for app devs to troubleshoot their Production clusters safely
  (safely, that is, from the perspective of DevOps.)
* **DevOps:** The DevOps role is cluster admin: has full access to the cluster.
* **External:** The chart grants this role nothing. You bind your own RBAC to the
  role's group after install, for cases the other two roles don't fit (see
  [Roles and RBAC]).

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
  and its Kubernetes identity. Each tab or browser instance does have its own
  kubeconfig context file (`/tmp/kube-term-tabs/<pid>.yaml`), so changing
  namespace context in one tab affects only that tab.

## Goals of the project

The project goals are to provide a managed environment for teams to interact with
their Kubernetes clusters from a terminal running inside the cluster without
having to worry about tool installs and configuration / authentication details:

1. Gives app teams cluster access for supporting their applications without
   kubeconfigs, credentials or tools on their machines.
2. Enables least privilege by default: The AppDev role has read everywhere except
   Secrets, write only in their team's own namespaces, enforced by RBAC and
   admission policies.
3. When Kubernetes auditing is enabled, kube-term attributes every action to a
   person in per-session mode while RBAC stays group-based.
4. In per-session mode, there are no standing credentials in terminals: session
   pods get a token valid only through kube-term and scoped to the configurable
   login session (`sessionMax` in values.yaml, 8 hours by default). With basic
   auth, which has no login session, the token lasts as long as the session pod,
   which Kubernetes stops `sessionMax` plus a minute after it starts.
5. Integrates with enterprise capabilities: OIDC (e.g. Keycloak), Gateway API, TLS
   at the gateway, private CAs, and mirrored images installed from corp OCI
   mirrors.
6. Is simple to install and manage: one image, one chart, no state to back up,
   e.g. installable with Argo CD or OpenTofu/Terraform, customizable through Helm
   values.

[kubectl]: https://kubernetes.io/docs/reference/kubectl/kubectl/
[helm]: https://github.com/helm/helm
[k9s]: https://k9scli.io/
[logo]: assets/kube-term-logo.svg
[Roles and RBAC]: rbac.md#external
