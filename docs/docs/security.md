# Security

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Threat model: who the users are, what they may do, what must not happen
- The security model table: single pod vs per-session (authentication, authorization, credentials, attribution, isolation, privileged component, session end, resource exhaustion, containers, instance metadata)
- Trust boundaries to keep
  - Secrets in kube-term's namespace (session credentials)
  - ServiceAccounts in kube-term's namespace
  - The impersonation list; never `system:` groups
  - Group bindings (devops = cluster-admin for a whole group)
- The shared Gateway listener: other namespaces' routes; dedicated listener with `allowedRoutes`
- Gateway to pod is plain HTTP; mesh mTLS option
- Pod Security: restricted for everything the chart and front create; the front's separate UID
- Network policies: what each allows; mesh/CNI caveats
- Instance metadata (EKS)
- Admission policies as guardrails; alerting on changes to them
- Audit: what kube-term logs vs what Kubernetes logs
- Reporting security issues

## Material from the old README

### Security model

What each mode protects, and how. "Enforced" means by Kubernetes or the
front, not by convention.

| Concern | Single pod | Per-session |
|---|---|---|
| Who may open a terminal | OIDC login in an allowed group (or basic auth); the front checks the signed ID token | Same, and the URL's role must be one of the person's groups, as recorded at login |
| What a terminal may do in the cluster | The `singlePod` role, for everyone: RBAC, plus (appDev) the admission policies (no namespaces or RoleBindings beyond its namespaces) | The role's group's RBAC (`kube-term:<role>`), plus the same policies for appDev roles. Sessions can't impersonate anything else |
| Kubernetes credentials in the terminal | The ServiceAccount token, mounted in the shared pod | None of their own: a random per-pod token valid only at the front's API proxy, only while the session lasts |
| Attribution | Kubernetes sees kube-term's ServiceAccount; the front logs who opened which terminal | Kubernetes audit events carry the person (`impersonatedUser.extra["kube-term.io/user"]`) and role (group) |
| Isolation between users | None: one pod, one `$HOME`, one process space | A pod per person and role; NetworkPolicy lets only the front reach a session pod's ttyd, which also needs the front's per-pod credential |
| The privileged component | n/a | The front: it creates pods and Secrets in its namespace, and impersonates only `kube-term:session`, the listed role groups and the user extra. It holds no other rights |
| Session end | Login session length (`KUBE_TERM_SESSION_MAX`), idle timeout, pod restart; logout stops new terminals (open ones last until the session's end) | The same; ending also deletes the pod and invalidates its API token. Pods also carry `activeDeadlineSeconds` and an owner reference to the front's pod |
| Resource exhaustion | One pod's memory limit, shared | Caps on session pods (all, per person) and a ResourceQuota; per-pod CPU and memory limits |
| Container | restricted Pod Security; non-root; no privilege escalation; read-only root filesystem | The same, for every session pod |
| Instance metadata (EKS) | `networkPolicy.blockInstanceMetadata` (optional) | The same, covering session pods and the front |

Trust boundaries to keep:
- **Secrets in the kube-term namespace** hold session credentials (ttyd's,
  and the API token in each kubeconfig). Only cluster administrators should
  read them.
- **ServiceAccounts in the kube-term namespace**: the front can create pods,
  so it could run one as any ServiceAccount there. Keep rights-holding
  ServiceAccounts out, apart from kube-term's own (single-pod mode's).
- **The impersonation list** (`templates/rbac-front.yaml`, generated from the
  values) decides which groups kube-term can act as. Never `system:` groups.
- **Group bindings** decide what each role may do. A `devops` role (bound to
  `cluster-admin`) gives everyone in that OIDC group
  cluster-admin through the browser; the prompt turns red as a reminder.

**About the shared listener.** `dtk-gateway`'s listeners accept routes
from every namespace, including appDev namespaces. appDev could attach its
own HTTPRoute with a more specific path (e.g. `/terminal/ws`) or an exact host
name, which would take precedence and receive kube-term's traffic: the OIDC callback
(with its one-time code) and session cookies. With per-user logins this now
matters, and TLS doesn't change it: the gateway decrypts before it picks a
route. The fix is a dedicated listener with its own host name (e.g.
`kube-term.dtk.io`, already covered by the certificate) whose `allowedRoutes`
admits only the kube-term namespace (a Gateway change, owned by DevOps).
mTLS doesn't change this either: a route in another namespace gets the same
protection.

## Material from the old README

### The appDev role

Each role in the chart's values (`auth.oidc.groups`, `auth.basic.users`, or
`auth.*.singlePod`) is one of three types: **devops** (cluster-admin),
**external** (the chart binds nothing; DevOps binds `kube-term:<role>`), or
**appDev**:

| | |
|---|---|
| **Full control** | Everything inside the role's own `namespaces` (e.g. `appdev1`, `appdev2`), including creating and deleting those namespaces. |
| **Read** | Everything in every namespace, **except Secrets**, plus cluster-scoped objects (nodes, CRDs, storage classes, …). No exec, attach, port-forward or proxy outside its namespaces. |
| **Nothing else** | No cluster-scoped writes: no CRDs, ClusterRoles, webhooks, other namespaces. DevOps installs and runs anything cluster-level (cert-manager, metrics-server, …) with its own kubectl. |

How it's built (`charts/kube-term/templates/rbac-roles.yaml`):

- **Read** is the built-in `view` ClusterRole, bound cluster-wide, plus
  `kube-term-appdev-cluster-read`, which lists cluster-scoped kinds **by name**.
  Neither uses `*`: a wildcard read would also grant `get` on `pods/exec`
  (exec over WebSockets needs only `get`), `nodes/proxy` (runs commands through
  the kubelet) and Secrets everywhere. Each of those is a way to become someone
  more powerful.
- **Full control** of a namespace is a RoleBinding to `cluster-admin` *inside
  that namespace*, which grants nothing outside it.
- **Creating the namespaces.** RBAC can't say "may create only these names", and
  a namespace's RoleBindings disappear when it's deleted. So appDev may create
  namespaces and RoleBindings, and may bind `cluster-admin`, and a
  set of ValidatingAdmissionPolicies (`templates/admission-policies.yaml`, one
  per kind) limits those to each role's own namespaces, through a map from the
  role's identity to its namespaces. Namespaces must also carry
  `pod-security.kubernetes.io/enforce: baseline` (or `restricted`), which blocks
  privileged and host-mounting pods. `appns create` does all of it in one step.
- **Deleting** is a per-role ClusterRole naming exactly that role's
  namespaces.

The admission policies apply **only** to requests from appDev identities (the
roles' groups, or the single-pod ServiceAccount). No controller, add-on or
DevOps request is ever evaluated by them. They also deny `spec.externalIPs` on
Services (CVE-2020-8554).

**The RoleBinding policy is load-bearing.** Without
`kube-term-appdev-rolebindings`, appDev's right to bind
`cluster-admin` would work in any namespace, kube-system included. That's why
the chart grants the namespace rights only with the policies
(`admissionPolicies.enabled: false` leaves appDev read-only). appDev can't
modify admission policies, but anyone with cluster-admin can, so alert on
changes to them (audit log).

**Identity: impersonation.** A session in role `<role>` acts on the cluster
as:

| | Value | In the API server's audit events |
|---|---|---|
| User | `kube-term:session` (`KUBE_TERM_SESSION_USER`) | `impersonatedUser.username` |
| Group | `kube-term:<role>` (`KUBE_TERM_GROUP_PREFIX` + role), plus `system:authenticated` | `impersonatedUser.groups` |
| User extra | `kube-term.io/user` = the person's login name | `impersonatedUser.extra["kube-term.io/user"]`: filter on this to find a person's actions |
| Real caller | ServiceAccount `kube-term-front` | `user` (`system:serviceaccount:kube-term:kube-term-front`) |

So **RBAC binds groups, never people**: whatever `kube-term:<role>` is bound to
is what everyone in that role may do. The person's name is for the audit log
only. The chart binds each appDev role's group to the appDev rights (and puts
it in the admission policies' map), each devops role's group to
`cluster-admin`, and nothing for external roles.

How it's enforced:
- **Session pods have no Kubernetes credentials.** ServiceAccount
  `kube-term-session`, no token mounted, no bindings. Their kubeconfig
  (`$HOME/.kube/config`, copied from the session Secret) points at the
  front's **API proxy** with a random token for that pod.
- **The front decides the identity.** For a token of a live session it
  forwards the request with its own ServiceAccount token and the
  impersonation headers of that session's user and role. Tokens end with the
  pod (last terminal closed), the login session, or the front.
- **Sessions can't impersonate.** A request with any `Impersonate-*` header
  (`kubectl --as`, `--as-group`) is refused (403, `api_denied`), never
  forwarded. To act in another role, open a terminal in that role.
- **The front can impersonate only that.** `templates/rbac-front.yaml`
  (ClusterRole `kube-term-front-impersonate`): user `kube-term:session`, the
  roles' groups, the user extra `kube-term.io/user`. Not other users, not
  `system:` groups, not ServiceAccounts. The chart generates the group list
  from the same values as `OIDC_ALLOWED_GROUPS` (or the users). At startup the
  front checks each one (SelfSubjectAccessReview) and logs
  `impersonation_check` with anything missing; a role missing there opens a
  terminal whose kubectl gets "forbidden".
- **TLS:** the proxy's certificate is made by the front at startup, for the
  host of `KUBE_TERM_API_URL`; each session's kubeconfig trusts exactly that
  certificate. A restarted front makes a new one (and all sessions end
  anyway).
- **Who can read the session Secrets can act as those sessions** (the
  kubeconfig token): anyone with `get` on Secrets in the kube-term namespace.
  An appDev role can't; `cluster-admin` can, and could do anything anyway.
  Keep Secrets in kube-term's namespace limited to cluster administrators.

**The front's own permissions** (`templates/rbac-front.yaml`): create,
get, list and delete pods, and create, list and delete Secrets (never read),
in its namespace; and impersonating the session identity, as above. (A pod
creator can run pods as any ServiceAccount of its namespace: keep
ServiceAccounts with rights out of the kube-term namespace, apart from
kube-term's own, which single-pod mode uses.)
