# Security

Kube-term's raison d'être is to give Kubernetes cluster maintainers and app
maintainers a `kubectl`, `helm`, and `k9s` terminal in the cluster to troubleshoot
and maintain the cluster, and the applications that dev teams have deployed to the
cluster.

There are three topline considerations framing the security approach:

1. Environments: Production & Non-production
2. Roles: DevOps, AppDev & External
3. Processes: Front & Terminal(s)

## Environments: Production & Non-production

The first distinction is that kube-term expects to run in prod and non-prod
environments. Whether application devs do (or should) have cluster admin rights in
a production cluster is a matter of policy. Kube-term needs to support either
policy decision.

## Roles: DevOps, AppDev & External

Kube-term has three built-in roles: DevOps, AppDev, and External. Kube-term
designates DevOps as _cluster admin_ and AppDev as _namespace admin_ (for their
project namespaces.) The chart grants the External role nothing: you bind your own
RBAC to its group, for cases the other two roles don't fit (see [External role]).

Kube-term expects to be installed by DevOps. DevOps therefore is the gatekeeper of
the authenticated principals that will be granted a terminal and with what
entitlements. For example, if DevOps installs the chart with an AppDev group (e.g.
from the IdP) mapped to the DevOps role then those app devs will be cluster admin.

A fair bit of complexity is associated with ensuring that the AppDev role cannot
perform privilege escalation from within Terminal pods. That is the primary design
goal of the security constraints for AppDev. At a high level, AppDev has:

|What|Of|
|-|-|
| Full control | Everything inside the role's own `namespaces` as configured in Helm values, including creating and deleting those namespaces. |
| Read | Everything the built-in `view` role covers in every namespace (**not Secrets**), plus cluster-scoped objects (nodes, CRDs, storage classes, …) and RBAC objects. Custom resources only if they're in the chart's catalog, in `appdev.extraReadRules`, or aggregated into `view` by their operator. No exec, attach, port-forward or proxy outside its namespaces. |
| Nothing else | No cluster-scoped writes: no CRDs, ClusterRoles, webhooks, other namespaces. DevOps installs and runs anything cluster-level (cert-manager, metrics-server, …), with its own kubectl or with Argo CD/Flux (installed by DevOps). |

## Processes: Front & Terminals

At runtime, kube-term consists of the _front_ and the terminal(s): in single-pod
mode two containers in one pod, in per-session mode the front's pod plus a session
pod per person and role. Each has different entitlements. The front's entitlement
is least privilege - only what it needs to do to spin up and proxy terminals. The
terminal container is least privilege for AppDev (cluster admin for DevOps.)

Via `templates/rbac-front.yaml`, the front has create, get, list and delete pods,
and create, list and delete Secrets in its namespace; and impersonating the
session identity. The same template file also constrains the front's impersonation
rights.

The front's code never reads a Secret, but `list` returns the Secrets' contents.
So the front's ServiceAccount (`kube-term-front`) can read every Secret in the
kube-term namespace, including each session's API token and the login secrets.
Treat that ServiceAccount's token as sensitive as the Secrets themselves.

## Secrets

Kube-term's secrets, all in its namespace (names assume release `kube-term`) are
listed in the table below:

|Secret|Purpose|
|-|-|
|`kube-term-auth`| The basic-auth users and passwords (`users.json`), or the OIDC client secret (`client-secret`) when it's given inline in values. Not created for OIDC with `existingSecret`. Mounted into the front container only. |
|`auth.oidc.existingSecret`| Yours: the OIDC client secret, key `auth.oidc.existingSecretKey`. |
|`kube-term-session-<hash>-<suffix>`| One per session pod (per-session mode): its ttyd credential, its API token and its kubeconfig. Created and deleted by the front. |
|`sh.helm.release.v1.kube-term.v<N>`| Helm's release records: they hold the values, so basic-auth passwords and an inline client secret are in them too. |

## Other considerations

### Shared Gateway

Kube-term does not create a `Gateway` resource. The `HTTPRoute` is expected to be
linked to a pre-existing parent Gateway. If the cluster gateway's listeners accept
routes from every namespace, including AppDev namespaces, then AppDev could attach
its own HTTPRoute with a more specific path (e.g. `/terminal/ws`) or an exact host
name, which would take precedence and receive kube-term's traffic: the OIDC
callback (with its one-time code) and session cookies.

If this is a concern, consider a dedicated listener with its own host name whose
`allowedRoutes` admits only the kube-term namespace (a Gateway change, owned by
DevOps).

### Network Policy

In per-session mode, the chart deploys NetworkPolicy resources
(`networkPolicy.enabled`) that restrict incoming traffic:

- Session pods' ttyd port (7681) admits only the front's pod.
- The front's API proxy port (6443) admits only session pods.
- The front's browser port (8080) is open to every source, not just the Gateway.
  Every request on it is authenticated by the front.

The policies restrict incoming traffic only. Session pods' outgoing traffic is not
restricted: they can connect to other in-cluster Services and to the API server
directly, but they hold no Kubernetes credentials of their own (see
[Enforcement]). Add your own egress policies if that matters at your site.
Single-pod mode gets no NetworkPolicy except the optional
`networkPolicy.blockInstanceMetadata` below.

### Admission Policy

The chart deploys admission policies (`admissionPolicies.enabled`) that enforce
the AppDev role's namespace isolation.

### EC2 Instance Metadata

With `networkPolicy.blockInstanceMetadata: true`, the chart deploys a
NetworkPolicy that blocks kube-term's pods (the front, the single-pod terminal and
session pods) from reaching the EC2 instance metadata endpoint (169.254.169.254).
All other outgoing traffic stays allowed. Recommended for EKS.

### Containers added to the front's pod

`front.initContainers` and `front.extraContainers` run in the front's pod, so they
get what the pod has:

- **The pod's ServiceAccount token**, mounted into every container. In per-session
  mode that's `kube-term-front`: it can impersonate every role (DevOps included)
  and read every Secret in the namespace. In single-pod mode it's the shared
  terminal's ServiceAccount, with the `singlePod` role.
- **The pod's loopback** (single-pod mode). ttyd listens on `127.0.0.1:7681` and
  accepts any request that carries an `X-Kube-Term-User` header. The front adds
  that header only after a login, but a container in the same pod can connect to
  ttyd directly and open a terminal with no login. Init containers finish before
  ttyd starts, except sidecar-style ones (`restartPolicy: Always`).

Only add containers you'd trust with those rights.

### In-cluster HTTPS

Network traffic from the cluster Gateway to kube-term pods is plain HTTP. Consider
deploying a mesh (e.g. istio-cni with ztunnel) to implement in-flight encryption.

### Security model

This table describes for each mode (single-pod vs per-session) what each mode
protects, and how. Everything in it is enforced by Kubernetes or the front, not by
convention.

| Concern | Single pod | Per-session |
|---|---|---|
| Who may open a terminal | OIDC login in an allowed group (or basic auth); after login the front checks its own signed session cookie | Same; with OIDC, the URL's role must also be one of the person's groups, as recorded at login |
| What a terminal may do in the cluster | The `singlePod` role, for everyone: RBAC, plus (AppDev) the admission policies (no namespaces or RoleBindings beyond its namespaces) | The role's group's RBAC (`kube-term:<role>`), plus the same policies for AppDev roles. Sessions can't impersonate anything else |
| Kubernetes credentials in the terminal | The ServiceAccount token, mounted in the shared pod | None of their own: a random per-pod token valid only at the front's API proxy, only while the session lasts |
| Attribution | Kubernetes sees kube-term's ServiceAccount; the front logs who opened which terminal | Kubernetes audit events carry the person (`impersonatedUser.extra["kube-term.io/user"]`) and role (group) |
| Isolation between users | None: one pod, one `$HOME`, one process space | A pod per person and role; NetworkPolicy lets only the front reach a session pod's ttyd, which also needs the front's per-pod credential |
| The privileged component | n/a | The front: it creates pods and Secrets in its namespace, and impersonates only `kube-term:session`, the listed role groups and the user extra. It holds no other rights |
| Session end | OIDC: login session length (`sessionMax`); logout stops new terminals (open ones last until the session's end). Basic auth: no login session and no logout. Both: idle timeout, pod restart | The same; ending also deletes the pod and invalidates its API token. Pods also carry `activeDeadlineSeconds` (the OIDC login's end, or with basic auth `sessionMax` after the pod starts, plus a minute) and an owner reference to the front's pod |
| Resource exhaustion | One pod's memory limit, shared | Caps on session pods (all, per person) and a ResourceQuota; per-pod CPU and memory limits |
| Container | Meets the `restricted` Pod Security standard (the chart doesn't label the namespace; you can enforce it); non-root; no privilege escalation; read-only root filesystem | The same, for every session pod |
| Instance metadata (EKS) | `networkPolicy.blockInstanceMetadata` (optional) | The same, covering session pods and the front |

## Impersonation

If Kubernetes auditing is enabled then a terminal session in role `<role>` acts on
the cluster as:

| Identifier | Value | In the API server's audit events |
|---|---|---|
| User | `kube-term:session` (fixed) | `impersonatedUser.username` |
| Group | `kube-term:<role>` (fixed prefix `kube-term:` + role), plus `system:authenticated` | `impersonatedUser.groups` |
| User extra | `kube-term.io/user` = the person's login name | `impersonatedUser.extra["kube-term.io/user"]`: filter on this to find a person's actions |
| Real caller | ServiceAccount `kube-term-front` | `user` (`system:serviceaccount:kube-term:kube-term-front`) |

Thus, RBAC binds groups, not people: whatever `kube-term:<role>` is bound to is
what everyone in that role may do. The person's name is for the audit log only.
The chart binds each AppDev role's group to the AppDev rights (and puts it in the
admission policies' map), each DevOps role's group to `cluster-admin`, and nothing
for external roles.

## Enforcement

- **Session pods have no Kubernetes credentials.** ServiceAccount
  `kube-term-session`, no token mounted, no bindings. Their kubeconfig
  (`$HOME/.kube/config`, which is copied from the session Secret) points at the
  front's **API proxy** with a random token for that pod.
- **The front decides the identity.** For a token of a live session it forwards
  the request with its own ServiceAccount token and the impersonation headers of
  that session's user and role. Tokens end with the pod (last terminal closed),
  the login session, or the front.
- **Sessions can't impersonate.** A request with any `Impersonate-*` header
  (`kubectl --as`, `--as-group`) is refused (403, `api_denied`), never forwarded.
  To act in another role, open a terminal in that role.
- **The front can impersonate what is templated.** Per
  `templates/rbac-front.yaml`, ClusterRole `kube-term-front-impersonate`
  specifies: user `kube-term:session`, the roles' groups, the user extra
  `kube-term.io/user`. Excluded are `system:` groups. The chart generates the
  group list from values. At startup the front checks each one
  (SelfSubjectAccessReview) and logs `impersonation_check` with anything missing;
  a role missing there opens a terminal whose kubectl gets "forbidden".
- **TLS:** the proxy's certificate is made by the front at startup, for the host
  of the front's API Service (`<release>-api.<namespace>.svc`); each session's
  kubeconfig trusts exactly that certificate. A restarted front makes a new one
  (and all sessions end anyway).
- **Who can read the session Secrets can act as those sessions.** Session secrets
  have the kubeconfig token: anyone with `get`, `list` or `watch` on Secrets in
  the kube-term namespace can obtain that token. The AppDev role cannot; DevOps
  can, and could do anything anyway.

[Enforcement]: #enforcement
[External role]: rbac.md#external
