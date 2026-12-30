# Roles and RBAC

Kube-term implements cluster entitlement via _roles_. For basic auth the roles are
linked to users. For OIDC the roles are mapped to groups received in the id token
from the IdP.

## Roles

There are three roles.

!!! Note

    The documentation uses `appdev` and `devops` when referring to the literal
    Helm values and _AppDev_ and _DevOps_ in prose when referring to the roles in
    concept and practice. The Helm values are all lowercase and mixed case won't
    work there.

### `appdev` - (Application Developers)

The AppDev role has read access to most cluster resources: the built-in Kubernetes
`view` ClusterRole for namespaced resources, plus kube-term's own
`kube-term-appdev-cluster-read`, which lists cluster-scoped kinds by name.
Wildcards are avoided because reading Secrets could reveal protected credentials.
The role also gets a list of namespaces in values for which it is _owner_.

It has full control of its namespaces: RoleBinding to `cluster-admin` inside the
namespace. The role can delete its namespaces, and create them when
`admissionPolicies.enabled` is true (the default). Without the admission policies
AppDev gets read access only, and DevOps creates and binds its namespaces.

An admission policy enforces a Pod Security label for the owned namespaces to
prevent the role from accessing the underlying host which in turn provides access
to storage mounted into other pods (which might have credentials, etc.)

#### How it's built

See `charts/kube-term/templates/rbac-roles.yaml`:

- **Read** is the built-in Kubernetes `view` ClusterRole
  (`kubectl get clusterrole view`), bound cluster-wide, plus
  `kube-term-appdev-cluster-read`, which lists cluster-scoped kinds **by name**.
  Neither uses `*` because a wildcard read would also grant `get` on `pods/exec`
  (exec over WebSockets needs only `get`), `nodes/proxy` (runs commands through
  the kubelet) and Secrets everywhere. Each of those would allow privilege
  escalation.
- **Full control** of a namespace is a RoleBinding to `cluster-admin` _inside that
  namespace_.
- **Creating the namespaces.** RBAC can't say "may create only these names", and a
  namespace's RoleBindings disappear when it's deleted. So AppDev may create
  namespaces and RoleBindings, and may bind `cluster-admin`. A set of
  ValidatingAdmissionPolicies (`templates/admission-policies.yaml`, one per kind)
  limits those entitlements to each role's own namespaces, through a map from the
  role's identity to its namespaces. Namespaces must also carry
  `pod-security.kubernetes.io/enforce: baseline` (or `restricted`), which blocks
  privileged and host-mounting pods. The chart installs a helper script `appns` to
  assist devs here. E.g.: `appns create` does all of it in one step.
- **Deleting** is a per-role ClusterRole naming exactly that role's namespaces.

The admission policies apply **only** to requests from AppDev identities (the
AppDev roles' groups, or the ServiceAccount in single-pod mode). No controller,
add-on or DevOps request is ever evaluated by them. They also deny
`spec.externalIPs` on Services.

### `devops`

The DevOps role has cluster-admin. In single-pod mode, there's only one role which
everyone shares. So - consider that when installing with DevOps role in single-pod
mode.

### `external`

The external role is intended for cases where the chart's pre-defined role
composition doesn't meet requirements. In this case you deploy your own RBAC
externally to the Helm install and bind it to the role. For an external role,
kube-term handles the login, the session pod and the impersonation, but the chart
binds no rights at all. You decide what the role can do, with ordinary RBAC bound
to the role's group. _The admission policies installed by the chart only cover the
AppDev role_, so the binding you create is the whole definition of the role.

For example, say you want an `auditors` group who can read the namespaced
resources that the built-in `view` role covers (not Secrets, not cluster-scoped
kinds, not RBAC objects) and change nothing. In values:

```yaml
auth:
  oidc:
    enabled: true
    # ...issuerUrl, clientId, etc.
    groups:
      - name: /auditors
        role: external
```

In Kubernetes they act as user `kube-term:session` in group `kube-term:auditors`:
the group name with the leading `/` dropped, plus the `kube-term:` prefix. After
install, the chart's NOTES remind you:
`auditors: external (bind group kube-term:auditors yourself)`.

With basic auth, the group is per user, `kube-term:user-<username>`:

```yaml
auth:
  basic:
    enabled: true
    users:
      - username: carol
        password: "..."
        role: external     # group kube-term:user-carol
```

Having established a group identity, bind the group to what the role is allowed to
do. You'll deploy these resources yourself - _externally_ to the chart. Hence the
role name _external_:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: kube-term-auditors-view
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: kube-term:auditors
```

> Always bind the group, never the user `kube-term:session`: every role's
> terminals act as that same user, so binding it would give the rights to
> everyone.

In Single-pod mode, everyone acts as kube-term's ServiceAccount, so with
`auth.oidc.singlePod.role: external` (or `auth.basic.singlePod.role`) you bind
that ServiceAccount instead of a group:

```yaml
subjects:
  - kind: ServiceAccount
    name: kube-term        # <release fullname>; the chart's notes print it
    namespace: kube-term
```

## Identity

### Per-Session

Let's say you install Kube-term with auth-related values:

```yaml
mode: perSessionPods
auth:
  basic:
    enabled: true
    users:
    - password: dtk
      role: devops
      username: admin
```

This runs kube-term in per-session mode, basic auth, with one user `admin`, in the
`devops` kube-term role. Then we would expect `kubectl auth whoami` to show these
outputs:

|Attribute|Value|Meaning|
|-|-|-|
|Username                |`kube-term:session`|All API requests proxied by the front are sent with HTTP Header `Impersonate-User` with this fixed username.|
|Groups                  |`[kube-term:user-admin system:authenticated]`|`system:authenticated` is built-in Kubernetes. See immediately below for detail on `kube-term:user-admin`.|
|Extra: kube-term.io/user|`[admin]`|Flows directly from `auth.basic.users[0].username`. (For OIDC it comes from the ID token claim named by `auth.oidc.usernameClaim`, default `preferred_username`, falling back to `sub`.) |

How the `kube-term:user-admin` group is built:

- The chart builds a group name `kube-term:user-` + `<username>` for each listed
  user. (For OIDC, this is the user's mapped IdP group.)
- The chart writes this to the `kube-term` ConfigMap which is mounted by the front
  container. You can inspect with
  `kubectl -n kube-term get cm kube-term -ojsonpath='{.data.roles\.json}' | jq`.
- The chart deploys ClusterRoleBinding `kube-term-front-impersonate` which is
  bound to ServiceAccount `kube-term-front` in namespace `kube-term`
  (`system:serviceaccount:kube-term:kube-term-front`), and ClusterRole
  `kube-term-front-impersonate`. The ClusterRole allows the front pod to
  impersonate every role's group (including this role.)
- The chart builds ClusterRole and ClusterRoleBinding resources to entitle the
  group. In the case of the DevOps role:
  `kubectl get clusterrolebinding kube-term-devops -oyaml`
- The group is included in all proxied API requests from the front container via
  the `Impersonate-Group` header.

### Single-Pod

In single-pod mode, there is one ServiceAccount for everyone: `kube-term` (the
release's full name) in the release namespace. There's no API proxy and no
impersonation, so `kubectl auth whoami` shows the same for every user:

|Attribute|Value|
|-|-|
|Username|`system:serviceaccount:kube-term:kube-term`|
|Groups|`[system:serviceaccounts system:serviceaccounts:kube-term system:authenticated]`|

There's no `kube-term.io/user` extra, so the Kubernetes audit log can't tell users
apart; the front's log records who opened which terminal (and, with OIDC, who
logged in). The chart binds the `singlePod` role's rights to this ServiceAccount.

## The Front

In per-session mode the front pod has its own RBAC entitlement: create, get, list
and delete on Pods and create, list and delete on Secrets in its namespace, and
impersonation of user `kube-term:session`, each configured role's group
(`kube-term:<role>`) and the user extra `kube-term.io/user`. See [More Detail]
below and [Security].

## RBAC Considerations

In Kubernetes there is no definitive way to say "allow this user to do _these
kinds_ of things." Kubernetes RBAC is an explicit "deny all by default" with
"allow explicit" added. This creates a number of challenges for limiting app devs
in a production environment.

API Groups differ from cluster to cluster and change over time. So even after
kube-term is initially installed, if other api groups are created by another helm
install kube-term has no easy way to discover these.

Kube-term solves the problem by creating a "catalog" of resources (see
`templates/rbac-appdev-read-catalog.yaml`) that app devs can view across the
cluster. Since this is implemented via Helm templating it can be tuned over time.
It lists common api groups. If those particular api groups aren't installed then
the RBAC is ignored by Kubernetes for that api group and related resources.

Argo CD and Flux are listed but commented out. It's the choice of each site
whether app devs should have access to those resources since they will certainly
have secrets and credentials.

This is customizable via Helm values:

- `appdev.readCatalog: false` disables deployment of the catalog. Copy what you
  want into `extraReadRules`.
- `appdev.extraReadRules` (`<release>-appdev-read-extra`) allows chart installers
  to define per-site exceptions and evaluate catalog changes as a pre-cursor to
  updating and re-releasing the Kube-term chart.

## More Detail

This section traces the defined kube-term roles to RBAC resources and Helm
templates. Object names assume release name `kube-term` (the `kube-term.fullname`
prefix), and per-session mode, where each subject is the role's group
`kube-term:<role>`.

**AppDev**

| Object(s) | Grants | Template | Created when |
|---|---|---|---|
| ClusterRoleBinding `kube-term-appdev-view` → ClusterRole `view` (built in) | Read the namespaced resources in every namespace, except Secrets | `rbac-roles.yaml` | always |
| ClusterRole + ClusterRoleBinding `kube-term-appdev-cluster-read` | Read the cluster-scoped resources `view` leaves out (nodes, CRDs, …) | `rbac-roles.yaml` | always |
| ClusterRole + ClusterRoleBinding `kube-term-appdev-read-catalog` | Read the custom resources in the chart's static catalog (Gateway API, cert-manager, Istio, …) | `rbac-appdev-read-catalog.yaml` | `appdev.readCatalog: true` |
| ClusterRole + ClusterRoleBinding `kube-term-appdev-read-extra` | Read whatever `appdev.extraReadRules` lists (the chart adds get/list/watch) | `rbac-appdev-read-extra.yaml` | `extraReadRules` isn't empty |
| ClusterRole + ClusterRoleBinding `kube-term-appdev-namespaces` | Create namespaces, create RoleBindings, and bind `cluster-admin`, for `appns create`. On their own these rights would reach every namespace; the admission policies limit them to the role's own namespaces. | `rbac-roles.yaml` | `admissionPolicies.enabled` |
| ClusterRole + ClusterRoleBinding `kube-term-appdev-<slug>`, one pair per AppDev role (annotation `kube-term.io/subject`) | Delete that role's own namespaces (`resourceNames`) | `rbac-roles.yaml` | always, one per role |
| RoleBinding `kube-term-full-control-<role>` (role lower-cased, `_` → `-`) → ClusterRole `cluster-admin`, in each of the role's namespaces | Full control of that one namespace | Not a chart template. `appns create` creates it at run time (`image/bin/appns`), as the user, using the rights in the `-appdev-namespaces` row. | when the user runs `appns create <ns>` |

**DevOps**

| Object(s) | Grants | Template | Created when |
|---|---|---|---|
| ClusterRoleBinding `kube-term-devops` → ClusterRole `cluster-admin` (built in) | Everything | `rbac-roles.yaml` | always |

**The front, which serves every role.** These aren't the roles' own rights; they
let the front act for them:

| Object(s) | Grants | Template | Bound to |
|---|---|---|---|
| Role + RoleBinding `kube-term-sessions` (namespace `kube-term`) | Create and delete session pods and their Secrets | `rbac-front.yaml` | ServiceAccount `kube-term-front` |
| ClusterRole + ClusterRoleBinding `kube-term-front-impersonate` | Impersonate user `kube-term:session`, each role's group, and the user extra `kube-term.io/user` | `rbac-front.yaml` | ServiceAccount `kube-term-front` |

**Related files that aren't RBAC:**

- **`admission-policies.yaml`** holds the ValidatingAdmissionPolicies and their
  bindings. They narrow AppDev's broad rights: namespaces and RoleBindings only in
  the role's own namespace list, the Pod Security label, and no `externalIPs`.
  Without them (`admissionPolicies.enabled: false`), the chart doesn't create the
  `-appdev-namespaces` pair, so AppDev can read but can't run `appns create`.
- **`_helpers.tpl`** builds the role and group names and each binding's subjects
  (`kube-term.roles`, `kube-term.subjects`, `kube-term.rbacSubjects`,
  `kube-term.subjectSlug`).

**Single-pod mode:** `rbac-front.yaml` creates nothing. The role's bindings in
`rbac-roles.yaml` and the two read files name kube-term's ServiceAccount
(`kube-term`) instead of a group, and `appns` binds that ServiceAccount in its
namespaces with RoleBinding `kube-term-full-control` (no role suffix).

[Security]: security.md#processes-front-terminals
[More Detail]: #more-detail
