# Roles and RBAC

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Roles in the values: appDev, devops, external
- appDev
  - Read: `view` plus a cluster-read ClusterRole listing kinds by name; why no wildcards (exec, nodes/proxy, Secrets)
  - Full control of its namespaces: RoleBinding to cluster-admin inside the namespace
  - Creating and deleting its namespaces: the RBAC rights and the per-role delete rule
  - The admission policies: per-role namespace map, Pod Security label, no RoleBindings elsewhere, no `externalIPs`
  - Why the RoleBinding policy is load-bearing; `admissionPolicies.enabled: false` → read-only
  - What appDev can't do
- devops: cluster-admin; everyone in the group; single-pod caveat
- external: binding `kube-term:<role>` (or the single-pod ServiceAccount) yourself; examples
- Per-session identity (impersonation)
  - User `kube-term:session`, group `kube-term:<role>`, extra `kube-term.io/user`
  - RBAC binds groups, never people
  - How it's enforced: no credentials in session pods, the API proxy, refused `--as`
  - The front's impersonation rights, generated from the roles; the startup check
- Single-pod identity: one ServiceAccount for everyone
- The front's own permissions (pods and Secrets in its namespace; impersonation)
- Reading the Kubernetes audit log: `impersonatedUser` vs `user`
- Custom resources (reading them outside a role's own namespaces)
  - Why it's a problem: the API groups differ from cluster to cluster and change over time; RBAC has no deny, so "read everything except sensitive kinds" can't be written
  - `view` and `aggregate-to-view`: operators that ship such a role are readable as soon as they're installed; many don't
  - The static catalog role (`<release>-appdev-read-catalog`, `templates/rbac-appdev-read-catalog.yaml`): the operators covered, why entries for operators that aren't installed are harmless (they take effect when the operator is), what each leaves out and why, group-wide `*` only for groups without credentials
  - Argo CD and Flux ship commented out (inline Helm values); enabling them, or Flux without HelmReleases
  - Maintaining the catalog: changed with chart releases; the rules for adding an operator (comments at the top of the template); the tests that check it
  - `appDev.readCatalog: false` drops the catalog (copy what you want into `extraReadRules`)
  - `appDev.extraReadRules` (`<release>-appdev-read-extra`): per-site exceptions between releases
  - What the chart refuses in `extraReadRules` (verbs, `*` group, core-group `*`, Secrets, subresources) and why read verbs reach `pods/exec`, `nodes/proxy`
  - The workflow: users ask, DevOps adds a rule; checking with `kubectl auth can-i list <resource> --as=kube-term:session --as-group=kube-term:<role>`
- ServiceAccounts in appDev namespaces (inherited rights, IRSA/Pod Identity)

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
