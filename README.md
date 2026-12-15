# kube-term

A browser terminal in Kubernetes, with `kubectl`, `helm`, `k9s`, `curl` and
`openssl`, reached through the cluster's Gateway at `/terminal/` (or with
`kubectl port-forward`). Users log in with OIDC (or, optionally, basic auth).
Two install modes, one image:

| | Single pod | Per-session |
|---|---|---|
| Terminals run in | one shared pod | a pod per person and role, started on demand, deleted when the last terminal closes |
| Kubernetes identity | kube-term's ServiceAccount, with one role (`auth.*.singlePod`) for everyone | the role picked in the URL (`/terminal/<role>/`), one of the person's OIDC groups, impersonated by the front, with the person's name in the audit log |
| `$HOME` | shared by everyone | the person's, per role |
| Install | the Helm chart (`charts/kube-term`) with `mode: singlePod` | the same with `mode: perSessionPods` (the default) |

Contents: [The appDev role](#the-appdev-role) ·
[Login](#login) · [Per-session mode](#per-session-mode) ·
[Security model](#security-model) · [Sizing](#sizing) ·
[Terminal appearance](#terminal-appearance) · [k9s](#k9s) ·
[Layout](#layout) · [Build](#build) · [Install](#install) · [Access](#access) ·
[Test](#test) · [The Helm chart](#the-helm-chart) ·
[Known limitations](#known-limitations).
Elsewhere: [docs/docs/UPGRADING.md](docs/docs/UPGRADING.md) (each version's changes),
[docs/docs/TESTED.md](docs/docs/TESTED.md) (what was tested), and the chart's
own notes in `charts/kube-term/README.md.gotmpl`.

Single-pod mode:

```
browser ──https://dtk.io/terminal/──▶ Gateway: TLS ends here, HTTPRoute
                                        │ http
                                        ▼
                                      Service :8080 ──▶ Pod
                                                         ├─ front: kube-term-front  :8080
                                                         │    OIDC login (or basic auth), session cookie,
                                                         │    then proxies /terminal/... with X-Kube-Term-User
                                                         │                      │ (pod loopback only)
                                                         └─ terminal: ttyd  127.0.0.1:7681  (--auth-header)
                                                              └─ bash --login  (one per browser tab)
                                                                   └─ kubectl / helm ──▶ API server
                                                                      (kube-term ServiceAccount = the singlePod role)
```

## The appDev role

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

### Prerequisites (DevOps, outside this repo)

- **Kubernetes 1.30+** (ValidatingAdmissionPolicy v1).
- **IMDSv2 with a hop limit of 1 on every node.** Otherwise any pod, the
  terminal included, can get the node's IAM credentials and act as the node.
  On EKS with the VPC CNI and network policy enforcement, also set the
  chart's `networkPolicy.blockInstanceMetadata`, which blocks
  the metadata address for kube-term's pods. Leave it off on Cilium with
  default settings: there, `ipBlock` doesn't match pod or node addresses, so
  the policy blocks DNS and a node-hosted API server.
- **No cluster-scoped permissions for ServiceAccounts in appDev namespaces.**
  appDev can run pods as any ServiceAccount in its namespaces, so it inherits
  whatever those ServiceAccounts can do, IAM roles (Pod Identity/IRSA) included.
- **CRD-based resources** are visible to appDev only if their ClusterRoles carry
  the `rbac.authorization.k8s.io/aggregate-to-view` label. Many charts ship
  that; for one that doesn't, add a small aggregating ClusterRole.

## Login

The **front** container (`kube-term-front`, Go, in `image/cmd/`) authenticates every
request and proxies authenticated ones to ttyd. ttyd listens on the pod's
loopback interface only, so nothing outside the pod can reach it, and it accepts
a request only if it carries the `X-Kube-Term-User` header (ttyd
`--auth-header`). The front sets that header after authenticating the user and
removes any copy a client sends. Login secrets are given to the front container
only; terminal users can't read them.

**OIDC** (`auth.oidc` in the chart): the authorization code
flow with PKCE, `state` and `nonce`. The front verifies the ID token itself:
signature (RS256/384/512 or ES256/384 from the issuer's JWKS; `none` and HMAC
are refused), `iss`, `aud`/`azp`, `exp`/`iat`/`nbf` and `nonce`. It then
requires membership in one of the groups in `OIDC_ALLOWED_GROUPS`. On success it sets an HttpOnly,
SameSite=Lax session cookie signed with a per-process key, valid for
`KUBE_TERM_SESSION_MAX`. **Open terminals are closed when the session ends**,
and restarting the pod ends all sessions. The front also refuses WebSocket
handshakes from other origins.

**Single-pod mode: OIDC decides who may open a terminal, not what they can
do.** Everyone acts as kube-term's ServiceAccount, with the one role in
`auth.oidc.singlePod`.
The front logs who logged in and who opened which terminal, which gives partial
attribution. In per-session mode, each session acts as its role's group,
impersonated by the front, with the person's name in the Kubernetes audit
log (see "Per-session mode").

**Basic auth** (`auth.basic` in the chart): `KUBE_TERM_AUTH=basic`, one
password per user from the values, which the chart stores in Secret
`kube-term-auth` (`task admin-creds` prints them). Useful with port-forward
when there's no IdP.

### Front configuration (environment of the `front` container)

| Variable | Default | |
|---|---|---|
| `KUBE_TERM_AUTH` | `oidc` | `oidc` or `basic` (the chart: whichever of `auth.oidc`, `auth.basic` is enabled) |
| `KUBE_TERM_BASE_PATH` | `/terminal` | Must match the HTTPRoute path and ttyd's `TTYD_BASE_PATH` |
| `KUBE_TERM_UPSTREAM` | `http://127.0.0.1:7681` | ttyd |
| `KUBE_TERM_SESSION_MAX` | `8h` | Session length; terminals close when it ends |
| `KUBE_TERM_IDLE_TIMEOUT` | `0s` (never; the chart's `idleTimeout` is `30m`) | A terminal without keyboard input for this long is closed (output alone, e.g. `kubectl logs -f`, doesn't count; neither do resizes). ttyd's page offers to reconnect: a new shell, in the same pod if it's still there |
| `KUBE_TERM_COOKIE_SECURE` | `true` if the redirect URL is https | |
| `KUBE_TERM_BASIC_CREDENTIAL` | | basic mode: `user:password` (one user; not used by the chart) |
| `KUBE_TERM_BASIC_USERS_FILE` | | basic mode, instead: a JSON list of `{"username", "password", "role"}` (the chart's). `role`, per-session: the user's role (else `KUBE_TERM_BASIC_ROLE`) |
| `KUBE_TERM_ROLES_FILE` | | per-session: JSON `{"<role>": {"namespaces": [...]}}`, each role's app namespaces (the first is its default); roles not listed get `KUBE_TERM_NAMESPACES` |
| `KUBE_TERM_SESSION_POD_FILE` | | per-session: JSON with session pods' `resources`, `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `imagePullSecrets` (names), `labels`, `annotations` (kube-term's own keys win), `homeSizeLimit` |
| `OIDC_ISSUER_URL` | | Must be **identical** to the issuer the IdP reports |
| `OIDC_CLIENT_ID` | | Also the required ID token audience |
| `OIDC_CLIENT_SECRET` | | Empty means a public client |
| `OIDC_REDIRECT_URL` | | `<gateway URL><base path>/oauth2/callback` |
| `OIDC_SCOPES` | `openid profile` | `openid` is always included |
| `OIDC_USERNAME_CLAIM` | `preferred_username` | Falls back to `sub` |
| `OIDC_GROUPS_CLAIM` | `groups` | A list or a single string; missing means no groups |
| `OIDC_ALLOWED_GROUPS` | | Required. Comma-separated; membership in any one admits the user. Spaces around names and a leading `/` (Keycloak's full group path) are ignored; case counts. Replaces `OIDC_REQUIRED_GROUP`, which is now refused at startup. In the chart: a list in values.yaml, joined with commas |
| `KUBE_TERM_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`; see "Debug logging" |
| `KUBE_TERM_MODE` | `single` | `single` or `per-session`; see "Per-session mode" for its settings |
| `OIDC_CA_FILE` | | PEM file of extra CAs to trust, on top of the system's, when calling the issuer (a private CA). Read at startup. The chart sets it when `auth.oidc.tls.ca` is set |

Endpoints: `<base>/oauth2/login`, `<base>/oauth2/callback`,
`<base>/oauth2/logout` (ends the kube-term session; terminals already open stay
open until the session's end), and `/healthz` (probes; not routed by the
Gateway).

### Audit log

The front logs JSON lines to stdout (`kubectl -n kube-term logs deploy/kube-term -c front`):

| `event` | When |
|---|---|
| `login` | Successful login: `user`, `groups`, `allowed_by` (the allowed group that admitted the user), `session_expires` |
| `login_denied` | `reason`: `not_in_group`, `invalid_id_token`, `state_mismatch`, `token_exchange`, `idp_error` |
| `terminal_session` | A terminal closed: `user`, `started`, `duration`, `ended` (`closed` by the browser, `idle`, or `session_expired`); per-session mode: also `role`, `pod` |
| `terminal_refused` | A WebSocket refused: `cross_origin` or upstream error |
| `logout` | `user` |
| `session_pod_created`, `session_pod_ready`, `session_pod_deleted` | Per-session mode: `user`, `role`, `pod`; ready adds `startup`, deleted adds `lifetime` |
| `role_denied` | Per-session OIDC mode: a URL named a role that isn't one of the user's (`user`, `role`, `roles`, `path`, `client`) |
| `role_unusable` | Per-session OIDC mode: an allowed group of the user's can't be a URL path segment (e.g. contains a space), so it's not offered |
| `session_error` | Per-session mode: a session pod couldn't be created or didn't start (`reason`) |
| `session_refused` | Per-session mode: a new session pod would pass a cap. `reason`: `capacity` (all pods) or `user_capacity` (this person's), with `pods` and `max` |
| `session_sweep` | Per-session mode: leftover session objects deleted at startup or shutdown (`count`) |
| `api_denied` | Per-session mode: the API proxy refused a request. `reason`: `invalid_token` (none, wrong, or an ended session's), `impersonation` (`kubectl --as`/`--as-group` from a session; with `user`, `role`, `header`) |
| `api_proxy_error` | Per-session mode: the API server couldn't be reached |
| `impersonation_check` | Per-session mode, at startup: whether the front may impersonate the session user, every role's group and the user extra; `missing` lists what RBAC lacks (warning) |
| `api_request` (debug) | Per-session mode: each API request a session makes: `user`, `role`, `method`, `path`, `query` |

### Debug logging

`KUBE_TERM_LOG_LEVEL` (`debug`, `info`, `warn`, `error`; default `info`) sets
the front's minimum level. To turn on debug logging on a running deployment:

```sh
kubectl -n kube-term set env deploy/kube-term -c front KUBE_TERM_LOG_LEVEL=debug
kubectl -n kube-term logs deploy/kube-term -c front -f
```

Changing the environment restarts the pod, which ends everyone's sessions (the
cookie key is per process), and the next `helm upgrade` sets the level back to
the chart's `logLevel`. To keep it, set `logLevel: debug` in the values
instead.

At `debug` the front adds:

| `event` | What |
|---|---|
| `http_request` | Every request when it ends: `method`, `path` (never the query), `status` (101 for terminals), `duration_ms`, `websocket`, `client`. Not `/healthz`. |
| `no_session` | Why a request had no session: no cookie, invalid cookie (e.g. signed before the front restarted), expired |
| `login_start` | The redirect to the IdP: authorization endpoint, `client_id`, `redirect_uri`, `scopes` |
| `oidc_discovery` | The issuer's endpoints, when the discovery document is fetched |
| `oidc_jwks` | Signing keys fetched: count, and whether it was a refresh for an unknown key |
| `oidc_token` | The code was exchanged; token endpoint and client authentication method |
| `oidc_claims` | Before any checks: the ID token's claim names, `iss`, `sub`, `aud`, `azp`, `exp`, and the username and groups claims as received. Shows at once a missing `groups` claim or a wrong audience. |

Never logged at any level: the authorization code, `state`, `nonce`, tokens,
cookies and the client secret.

## Per-session mode

The chart's default (`mode: perSessionPods`). Instead of a terminal container shared by everyone, each user gets a
**session pod** of their own for each role they use, started when they open
the terminal and deleted when they close it.

```
browser ──▶ Gateway ──▶ front (Deployment, 1 replica, SA kube-term-front)
                          │ creates/deletes, proxies with a per-pod credential
                          ▼
                        session pod per user and role (SA kube-term-session: no token)
                          └─ ttyd :7681 ── bash ── kubectl / helm / k9s
                                                     │ kubeconfig: per-pod token
                                                     ▼
                        front's API proxy (Service kube-term-api :6443, TLS)
                          │ the front's token + Impersonate-User/Group/Extra
                          ▼
                        Kubernetes API server: RBAC of group kube-term:<role>
```

**Roles in the URL** (OIDC login). A role is one of the user's groups that
is also in `OIDC_ALLOWED_GROUPS`, as recorded in the signed session cookie at
login. Each browser tab picks one in its URL:
- **`/terminal/<role>/`** opens a terminal in that role, e.g.
  `/terminal/devops/` and `/terminal/team-a-dev/` side by side in two tabs.
  Bookmarkable.
- **`/terminal/`** sends a user with one role straight to it, and shows a
  page of links (in `OIDC_ALLOWED_GROUPS` order) to a user with several.
- **A role the user doesn't have** (another allowed group, any other group, a
  made-up name) gets 403, a page linking back to the choice, and a
  `role_denied` warning in the log. The check uses only the cookie, so a
  user's roles change at their next login. No pod is created for a refused
  role.
- `/terminal/<role>` gets a trailing slash; a Keycloak full path
  (`/team-a-dev`) is the role `team-a-dev`. A group that can't be a path
  segment (spaces, slashes, `oauth2`) isn't offered (`role_unusable` in the log).
- **The front strips the role before proxying**, so the session pod's ttyd
  still serves `/terminal/`; the browser's relative URLs (`token`, `ws`) keep
  the role.
- **Basic-auth users have one role each** (their own group,
  `kube-term:user-<username>`): `/terminal/` is the terminal, one pod per
  user.


**Lifecycle**
- **Opening `/terminal/<role>/`** creates the user's session pod for that role
  if there's none, and shows "Starting your <role> terminal…" (reloading
  itself every second) until it's ready. A few seconds, more on the first pull
  of the image.
- **Every tab in the same role is a terminal in the same pod**: its own shell,
  shared files (`$HOME`). Tabs in different roles are in different pods and
  share nothing.
- **A role's pod is deleted when its last terminal has been closed for
  `KUBE_TERM_SESSION_GRACE`** (15s): long enough that reloading the page
  reconnects to the same pod. Files in `$HOME` go with it.
- **A pod no terminal connects to** (the tab was closed while it started) is
  deleted after `KUBE_TERM_SESSION_START_TIMEOUT` plus the grace period.
- **The login session's end** (`KUBE_TERM_SESSION_MAX`) closes the user's
  terminals, so their pod goes too.
- **A pod that can't start** (e.g. the image can't be pulled) is deleted, and
  the page says why; reloading tries again.

**The front manages everything; session pods know nothing about logins.**
- The front counts open terminals per pod in memory, so it runs as **one
  replica**; the chart's rollout strategy stops the old front before the new
  one starts.
- **Backstops when the front can't clean up:** session pods and their Secrets
  are owned by the front's pod (Kubernetes deletes them with it); each session
  pod has `activeDeadlineSeconds` at its login session's end plus a minute; and
  the front deletes leftover session objects (label
  `app.kubernetes.io/name=kube-term-session`) when it starts and stops. Session
  cookies don't survive a front restart anyway (the signing key is per
  process).

**Protection of session pods.** Their ttyd listens on the pod network:
- It requires a **per-pod credential** (random, HTTP basic auth) that the front
  creates and passes to the pod in a Secret, never in the pod spec (which
  everyone with read access can see). The browser of the pod's own user gets
  it from ttyd's token endpoint, as ttyd's login works; that gives them nothing
  they don't already have.
- A **NetworkPolicy** admits only the front's pods to port 7681, and
  another admits only session pods to the front's API proxy port (6443); the
  front's browser port (8080) stays open to the Gateway.
- Session pods are labeled `kube-term-session`, never `kube-term`: the front
  Deployment's ReplicaSet would otherwise adopt and delete them, and the
  Service would route to them.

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

**The shell.** Each tab:
- **Title:** the browser tab is titled `kube-term: <role>`.
- **Prompt:** `<role>:<namespace> <dir> $`, the role in red when the role is
  cluster-admin (asked once per tab: `kubectl auth can-i '*' '*' -A`), else
  cyan. Single-pod mode keeps `k8s:<namespace>`.
- **Banner:** who and which role, a cluster-admin warning or where the
  rights come from, the app namespaces only if the role can create
  namespaces.
- **Its own namespace:** `kns <name>` (with tab completion of namespace
  names) changes the namespace of this tab only, for kubectl, helm and k9s.
  How: `KUBECONFIG=/tmp/kube-term-tabs/<pid>.yaml:$HOME/.kube/config`. The
  shared file holds the cluster and credentials; the tab's file holds one
  context (named after the role) with its namespace, and kubectl writes
  namespace changes back to that file. The tab's file goes when its shell
  exits (or at the next tab's start, if the shell was killed). The prompt
  reads it without running kubectl. `k9s` starts in the tab's namespace.
- Same in single-pod mode, where it also means one user's `kns` no longer
  changes everyone's namespace.

Inside a session: `kubectl auth whoami` shows the session identity, and
`kubectl auth can-i --list -n <namespace>` its rights in a namespace (plain
`can-i` answers for the current namespace: see "Test per-session mode"). Each session pod also carries
`KUBE_TERM_USER`, `KUBE_TERM_ROLE`, `KUBE_TERM_GROUP` and the annotations
`kube-term.io/user` and `kube-term.io/role`. `appns create` binds the role's
group (RoleBinding `kube-term-full-control-<role>`) rather than a
ServiceAccount.

**Front settings in per-session mode** (the chart sets them):

| Variable | Default | |
|---|---|---|
| `KUBE_TERM_POD_NAMESPACE`, `KUBE_TERM_POD_NAME`, `KUBE_TERM_POD_UID` | | Required, from the Downward API: session pods run in the front's namespace and are owned by its pod |
| `KUBE_TERM_SESSION_IMAGE` | | Required. The chart sets it to the front's image |
| `KUBE_TERM_SESSION_IMAGE_PULL_POLICY` | `IfNotPresent` | The chart: `image.pullPolicy` |
| `KUBE_TERM_SESSION_SERVICEACCOUNT` | `kube-term-session` | Session pods' ServiceAccount. No token is mounted, whichever it is |
| `KUBE_TERM_SESSION_USER` | `kube-term:session` | The impersonated user. Not a `system:` name |
| `KUBE_TERM_GROUP_PREFIX` | `kube-term:` | Role → impersonated group. Not `system:` |
| `KUBE_TERM_BASIC_ROLE` | | With basic auth: the role of users without one of their own (the chart gives every user a role) |
| `KUBE_TERM_API_LISTEN` | `:6443` | The API proxy (TLS) |
| `KUBE_TERM_API_URL` | `https://kube-term-api.<namespace>.svc:6443` | The API proxy as session pods reach it; its host is in the proxy's certificate |
| `KUBE_TERM_SESSION_GRACE` | `15s` | `0s` deletes the pod as soon as its last terminal closes |
| `KUBE_TERM_SESSION_START_TIMEOUT` | `90s` | |
| `KUBE_TERM_SESSION_PORT` | `7681` | ttyd in the session pod |
| `KUBE_TERM_MAX_SESSION_PODS` | `50` | Session pods in all. Past it: "kube-term is full" (503), `session_refused` |
| `KUBE_TERM_MAX_SESSION_PODS_PER_USER` | `3` | One person's session pods, i.e. roles open at once. Past it: "Too many terminals" (429) |
| `KUBE_TERM_NAMESPACES`, `KUBE_TERM_DEFAULT_NAMESPACE` | | Passed on to session pods of roles not in `KUBE_TERM_ROLES_FILE` |
| `KUBE_TERM_TERMINAL_OPTIONS_FILE` | | Fonts and colors, copied into each session pod's Secret |

Session pods: requests 50m CPU and 128Mi, limit 1Gi (enough for k9s); `$HOME`
up to 1Gi (`sessionPod.*` in the chart); restricted Pod Security;
`restartPolicy: Never`.

**The front's own permissions** (`templates/rbac-front.yaml`): create,
get, list and delete pods, and create, list and delete Secrets (never read),
in its namespace; and impersonating the session identity, as above. (A pod
creator can run pods as any ServiceAccount of its namespace: keep
ServiceAccounts with rights out of the kube-term namespace, apart from
kube-term's own, which single-pod mode uses.)

## Security model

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

## Sizing

Per-session mode, per session pod: requests 50m CPU and 128Mi memory, limit
1Gi (k9s on a busy cluster takes 100-300Mi; shells and kubectl little).
`$HOME` up to 1Gi and `/tmp` up to 256Mi, on the node's disk (emptyDir). A pod
starts in a few seconds once the image is on the node; the first pull of the
image on a node (k9s alone is about 140MB of it) takes longer, so pre-pull it
on large clusters.

- **Capacity:** `perSession.maxPods` × the requests must fit the
  nodes the pods may land on: 50 pods request 2.5 CPU and 6.4Gi. The
  ResourceQuota (`perSession.quota.pods`) must stay above the cap plus the
  front (the chart checks).
- **The front:** one replica (sessions are in its memory), requests 10m and
  32Mi, limit 128Mi; it proxies bytes and holds no terminal state, so 50
  sessions don't need more. A restart ends every session.
- **API traffic:** every kubectl call from a session goes through the front
  to the API server, as the front's ServiceAccount (API Priority and
  Fairness counts it as one client). k9s polls: many open k9s windows are a
  steady load; watch the API server's metrics for `kube-term-front` if
  sessions grow.

Single-pod mode: one pod, terminal container limit 2Gi shared by everyone
(`terminal.resources`; raise it for many concurrent k9s users; exceeding it
ends every session).

## Terminal appearance

The chart's `clientOptions` set the browser terminal's fonts and colors: ttyd
client options, which ttyd passes to xterm.js. The default is black text on a
white background, with ttyd's other defaults kept. The keys are `fontSize`,
`fontFamily`, `theme`, `fontWeight`, `fontWeightBold`, `lineHeight`,
`letterSpacing`, `cursorStyle`, `cursorBlink`, `scrollback`,
`disableLeaveAlert` and `rendererType` (values.yaml documents each one), plus
`extra` for any other ttyd client option.

- **How it gets to ttyd.** The chart renders them into its ConfigMap (key
  `client-options`, one `key=value` per line). In single-pod mode it's mounted
  in the terminal container; in per-session mode the front copies it into each
  session pod's Secret. `image/entrypoint.sh` turns each line into
  `--client-option key=value`.
- **Changing it.** Change the values and `helm upgrade`. The front restarts
  (the ConfigMap's checksum is on its pod), which ends open sessions. No image
  rebuild needed.
- **Mistakes** are refused when rendering: the schema checks types and
  enums, and the chart refuses a `theme` that isn't JSON. `entrypoint.sh` still
  stops the terminal with a message in its log for anything that gets past
  (an unknown key, an `=` inside a value, which ttyd would cut off).
- **Value types.** ttyd reads a value as JSON when it can (numbers,
  `true`/`false`, the `theme` object), otherwise as a string. A string that
  starts like a number needs JSON quotes: `fontFamily: '"0xProto,monospace"'`.
- **Fonts** must be installed on each user's machine: the browser draws the
  text.
- **The theme** sets the cursor, the selection color (xterm's default is
  invisible on white) and all 16 ANSI colors, because ttyd's palette is meant
  for a dark background. Every text color has at least 4.5:1 contrast on white.
- **Per user**, URL query parameters override the values for that browser, e.g.
  `https://dtk.io/terminal/?fontSize=18` or
  `?theme={"background":"#000000","foreground":"#ffffff"}`. Logging in drops
  the query string, so such a bookmark takes effect once you have a session.

## k9s

k9s (`k9s` in any terminal) is installed from its GitHub release, with the
skins (color schemes) from the same tag in `/usr/local/share/k9s/skins`. It
uses the same kubeconfig as kubectl, so it can see and do exactly what the
terminal's role allows; nothing more.

- **Config.** At the first login after the pod starts, the profile copies
  `k9s-config.yaml` to `~/.config/k9s/config.yaml` and the skins to
  `~/.config/k9s/skins/` (k9s reads skins only from there). The config picks
  the `one-light` skin, to match the white terminal, and turns off k9s's check
  for a newer version (a call to api.github.com). Like everything in `$HOME`,
  it's shared by all sessions and lost when the pod restarts.
- **Another skin** for one run: `K9S_SKIN=dracula k9s` (any file name in
  `~/.config/k9s/skins`, without `.yaml`). The profile sets
  `COLORTERM=truecolor` so skins show their exact colors.
- **Browser shortcuts.** Some k9s keys are also browser shortcuts. **Ctrl+W**
  toggles wide columns in k9s but closes the browser tab; the "leave site?"
  prompt (`disableLeaveAlert=false`, the default) catches it, so keep that
  setting if users run k9s.
- **Features the role blocks.** k9s's node shell (a privileged pod on a node)
  is off by default in k9s, and RBAC and Pod Security would refuse the pod
  anyway. Port-forwards listen inside the kube-term pod, so browsers can't
  reach them.
- **Memory.** Each running k9s keeps watches and caches, typically 100-300Mi
  on a busy cluster. In single-pod mode all sessions share the terminal
  container (`terminal.resources`, limit 2Gi): if it's exceeded the container
  is killed and every session ends. In per-session mode each pod has its own
  limit (`sessionPod.resources`, 1Gi).
- **Image size.** The k9s binary is about 140MB, more than kubectl and helm
  together; the image roughly doubles.

### Installation considerations

- k9s adds about 140MB to the image: a one-time pull per node.
- Memory: size `terminal.resources` (single pod) for the number of concurrent
  k9s users (100-300Mi each on a busy cluster, plus the shells), or
  `sessionPod.resources` per session.
- Light terminal theme: k9s's default skin assumes a dark terminal; the image
  defaults to `one-light`. If the chart's terminal theme is changed to dark,
  change the k9s skin too.
- Keep `disableLeaveAlert=false` so Ctrl+W in k9s doesn't silently close the
  tab.
- k9s's update check is off, so air-gapped sites see no delays or errors from
  it.
- k9s's privileged features (node shell) stay blocked by appDev RBAC and
  Pod Security; port-forwards stay inside the pod.
- License: Apache 2.0 (the binary and the skins; `LICENSE` is installed next
  to the skins).

## Layout

```
Taskfile.yml                    build, export, chart install/test/lint/docs, credential tasks (`task` lists them)
image/                          everything the image is built from (the build context)
  Dockerfile                    stages: download tools, build the front, a small Alpine runtime
  tools.d/
    _common.bash                helpers: arch detection, version lookup, sha256 check
    10-kubectl.sh               one script per tool, run in number order
    20-helm.sh
    30-ttyd.sh
    40-k9s.sh                   k9s, plus its bundled skins
  cmd/                          kube-term-front (Go module, standard library only) and its tests
    options.go                  the chart's files: basic users, roles, session pod options
  entrypoint.sh                 starts ttyd: loopback + --auth-header beside the front, or pod network + credential in a session pod
  bin/appns                     create/delete the app namespaces
  rootfs/etc/profile.d/kube-term.sh   kubeconfig (shared + per tab), completion, `k`/`kns`, prompt, banner, k9s config
  rootfs/usr/local/share/kube-term/k9s-config.yaml   the k9s config each pod starts with
charts/kube-term/               the Helm chart (values.yaml, values.schema.json, README.md.gotmpl for helm-docs)
test/chart/test_chart.py        renders and checks the chart (task chart-test)
test/chart/dtk-*.yaml           values for desktop-kubernetes; lint-values.yaml for task chart-lint
docs/mkdocs.yml                 the documentation site (mkdocs, Material)
docs/docs/UPGRADING.md          each version's changes and how to move to it
docs/docs/TESTED.md             what was tested before each delivery
```

### How tools are installed

Like `devbox-alma10/tools.d`, each tool in `image/tools.d` is a self-contained numbered script, and
adding a tool means adding a script. Two differences, both to keep the image small:

- **Versions are looked up with `git ls-remote --tags`**, as in the devbox, so
  there are no GitHub API calls and no API rate limit.
- **Official release binaries are downloaded and sha256-verified** instead of
  built from source. kubectl comes from `dl.k8s.io`, helm from `get.helm.sh`,
  ttyd and k9s from their GitHub releases (plain download URLs, not the API).

Everything happens in the first build stage, so `git`, `curl` and the downloads
never reach the final image.

Version build args (empty = newest stable):

| Arg | Example | Meaning |
|---|---|---|
| `KUBECTL_VERSION` | `1.35` | newest 1.35.x |
| `HELM_VERSION` | `4.3.2` | exactly that version |
| `TTYD_VERSION` | `1.7.7` | (ttyd tags have no `v`) |
| `K9S_VERSION` | `0.60` | newest 0.60.x |
| `ALPINE_VERSION` | `3.24` | base image tag |

**Pin `KUBECTL_VERSION` to your cluster's minor version.** kubectl is supported
within one minor version of the API server. Docker caches the tools layer, so
with nothing pinned a rebuild won't pick up new releases until you change an
arg or build with `--no-cache`.

`curl` and `openssl` come from Alpine's packages (the `apk add` line in the
Dockerfile's last stage), not `tools.d`: they're ordinary distribution tools
with no version to pin. Alpine is the smallest base with a package manager;
`jq`, `yq`, an editor and the like are each one `apk add` away too. For a RHEL-family base, swap both `FROM`
lines for `ubi9/ubi-minimal` or `almalinux:10-minimal` and use `microdnf install`.

## Build

```sh
task                              # list tasks
task vartest                      # show the image tag and tool versions it will use
task image KUBECTL_VERSION=1.35   # build ghcr.io/aceeric/kube-term:latest (not pushed)
task image-export                 # save it into /var/lib/ociregistry/preload/ (sudo)
```

If you change `REGISTRY`, `ORG` or `TAG`, set the chart's `image.registry`,
`image.repository` and `image.tag` to match.

## Development loop

```sh
task unzip-increment -- kube-term-increment-1.tar.gz   # unpack a new increment over this directory
task image KUBECTL_VERSION=1.35
task image-export
task chart-install VALUES=test/chart/dtk-oidc-session.yaml CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt
task admin-creds                                        # basic auth only: print the users and passwords
kubectl -n kube-term rollout restart deploy/kube-term   # pick up a rebuilt :latest image
task test-front                                         # front's tests (needs Go; the image build runs them too)
task chart-test                                         # render and check the chart (needs helm, go, python3)
task chart-lint
```

`unzip-increment` overwrites files that are in the archive and never deletes.

If kubectl in the terminal hangs (`lookup kubernetes.default.svc: i/o timeout`,
or a dial timeout to the API server), check for a NetworkPolicy in the
kube-term namespace: `kubectl -n kube-term get networkpolicy`.
`networkPolicy.blockInstanceMetadata` is only for EKS with the VPC CNI.

See [docs/docs/UPGRADING.md](docs/docs/UPGRADING.md) for what each version changed and how to move to it.

## Install

With the Helm chart (`charts/kube-term`): its values pick the mode, the login,
the roles and the route. On desktop-kubernetes, the examples in `test/chart/`:

```sh
# OIDC (mock-oauth2-server), per-session, one-way TLS at the gateway; the
# gateway's CA lets the front call the IdP over https
task chart-install VALUES=test/chart/dtk-oidc-session.yaml CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt
# basic auth, per-session, through port-forward
task chart-install VALUES=test/chart/dtk-basic-session.yaml
kubectl -n kube-term rollout status deploy/kube-term
```

`chart-install` runs `helm upgrade --install kube-term charts/kube-term -n
kube-term --create-namespace -f <VALUES>`, adding
`--set-file auth.oidc.tls.ca=<CA_FILE>` when `CA_FILE` is set.

What the istio add-on's `tls` setting changes in the values:

| | `none` | `1way` | `mtls` |
|---|---|---|---|
| `httpRoute.parentRef.sectionName` | `http` | `https` | `https` |
| `externalUrl` (the browser URL) | `http://dtk.io` | `https://dtk.io` | same, and Firefox asks for your client certificate |
| `auth.oidc.issuerUrl` | `http://dtk.io/mock-oauth2-server/kube-term` | `https://dtk.io:8443/mock-oauth2-server/kube-term` | same as `1way` |
| `auth.oidc.tls.ca` | none | the gateway CA (`CA_FILE`) | same as `1way` |
| Cookies | not `Secure` | `Secure` | `Secure` |

`mtls` and `1way` are the same for kube-term: the gateway checks the client
certificate before any request reaches a route, and nothing is passed to
kube-term about it. The issuer is on port 8443 in both because the gateway
exempts that port from client certificates: kube-term's front has none, and
calls the issuer from inside the cluster. On the site, the IdP is behind a
different entry point, so the issuer URL there is simply Keycloak's.

The chart makes one route; redirecting `http://` to `https://` is the
Gateway's business.

With OIDC, log in through mock-oauth2-server; see "Test". With basic auth,
`task admin-creds` prints the users and passwords from the chart's Secret;
to change one, change the values and `helm upgrade` (the front restarts).

## Access

**Through the Gateway.** The chart attaches an HTTPRoute to the Gateway in
`httpRoute.parentRef`; on desktop-kubernetes, the istio add-on's
`istio-ingress/dtk-gateway`, for path `/terminal` on any host name (unless
`httpRoute.hostname` is set): on listener `http` with `tls: none` (browse to
`http://dtk.io/terminal/`), and on listener `https` with `1way` and `mtls`.
The gateway terminates TLS with a certificate from the add-on's private CA
(for `dtk.io` and `*.dtk.io`) and forwards plain HTTP to the kube-term
Service. The gateway proxy binds ports 80 and 443 on the controller node, so
browse to the controller (`dtk.io` if `/etc/hosts` maps it), after importing
the CA into your browser:

```sh
kubectl -n kube-term get httproute kube-term \
  -o jsonpath='{.status.parents[0].conditions[?(@.type=="Accepted")].status}{"\n"}'   # True
# then browse to https://dtk.io/terminal/
```

With `tls: mtls`, import your client certificate into Firefox first
(`generated/dtk-ca/client/dtk-user.p12`, password `dtk`; steps in the istio
add-on's README). Without it, the page fails with a TLS error before
kube-term is reached.

Both the front and ttyd serve under `/terminal`, so the route needs no path
rewrite. `/terminal` without the slash redirects to `/terminal/`.

**Through port-forward** (still works, same path):

```sh
kubectl -n kube-term port-forward svc/kube-term 8080:8080
# browse to http://localhost:8080/terminal/
```

With OIDC, port-forward is of limited use: the IdP sends the browser back to
`OIDC_REDIRECT_URL` (`https://dtk.io/...`), so the session cookie lands on
`dtk.io`, not `localhost`; it's also `Secure` with an https `externalUrl`, so
a browser won't send it over `http://localhost`. Use basic auth for
port-forward (`test/chart/dtk-basic-session.yaml`).

For another cluster, set `httpRoute.parentRef` to that cluster's Gateway and
`httpRoute.hostname` if it needs one.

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

## Test

With `test/chart/dtk-oidc-session.yaml` installed, browse to
`https://dtk.io/terminal/` (`http://` with `tls: none`; with `mtls`, pick your
client certificate when Firefox asks). You're sent to mock-oauth2-server's
login page, on port 8443:

| Field | Value |
|---|---|
| Username | `alice` |
| Claims | `{"preferred_username": "alice", "groups": ["kube-term-app-dev"]}` |

You land in the terminal (role kube-term-app-dev, an appDev role with
`appdev1` and `appdev2`); the banner names alice and the role. Log in shapes
like Keycloak's to keep testing realistic (`preferred_username`; groups may
also be written `/kube-term-app-dev`). Check the rejections too (log out first
at `https://dtk.io/terminal/oauth2/logout`):

| Claims | Result |
|---|---|
| `{"groups": ["someone-else"]}` | "Not authorized" (403), `login_denied` / `not_in_group` |
| `{}` | same: no groups |
| `{"groups": ["kube-term-app-dev"], "aud": "x"}` | "Login failed", `invalid_id_token` (audience) |
| `{"groups": ["kube-term-app-dev"], "exp": 1}` | "Login failed", `invalid_id_token` (expired) |

and watch `kubectl -n kube-term logs deploy/kube-term -c front -f`. Then, in the
terminal:

```sh
appns list                                   # appdev1/appdev2 don't exist yet
appns create appdev1                         # namespace + full-control RoleBinding
kubectl auth can-i create deployments        # yes (default namespace is appdev1)

# heredoc + helm
helm create demo
cat <<EOF > demo-values.yaml
replicaCount: 1
service:
  type: ClusterIP
EOF
helm install demo ./demo --values demo-values.yaml
kubectl get pods
helm uninstall demo

# read everywhere, but no Secrets or exec outside the role's namespaces
kubectl get pods -n kube-system               # works
kubectl get secrets -n kube-system            # Forbidden
kubectl exec -n kube-system <a-pod> -- ls     # Forbidden
kubectl get nodes                             # works

# what the policy stops
kubectl create namespace jailbreak            # denied by kube-term-appdev-namespaces
kubectl create namespace appdev2              # denied: no Pod Security label (use appns)
kubectl create rolebinding x --clusterrole=cluster-admin \
  --group=kube-term:kube-term-app-dev -n kube-system   # denied by kube-term-appdev-rolebindings

# a privileged pod is refused by Pod Security
kubectl run priv --image=busybox --privileged -- sleep 1h   # Forbidden (baseline)

# instance metadata is unreachable (should time out)
curl -m 3 -s -X PUT http://169.254.169.254/latest/api/token \
  -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' || echo "blocked"

appns delete appdev1                         # namespace and everything in it
```

`kns appdev2` switches the default namespace for kubectl, helm and k9s in
**this terminal only** (each tab has its own); the prompt shows it, and `kns`
alone prints it. The earlier jailbreak script now fails at its first line
(`create ns jailbreak`).

## Test per-session mode

On dtk, with the mock IdP:

1. `task image image-export && task chart-install VALUES=test/chart/dtk-oidc-session.yaml CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt`
2. In one shell: `kubectl -n kube-term get pods -w`
3. Log in at `/terminal/` with the mock's default claims (one group,
   `kube-term-app-dev`): redirected to `/terminal/kube-term-app-dev/`,
   "Starting your kube-term-app-dev terminal…", then the terminal. A pod
   `kube-term-session-<hash>-<suffix>` appears (annotations `kube-term.io/user`,
   `kube-term.io/role`; `echo $KUBE_TERM_ROLE` in the terminal).
4. Open a second tab at the same URL: same pod. Close one tab: the pod stays.
   Close the other: the pod and its Secret go about 15 seconds later.
5. Reload the page: same pod (`touch ~/x` survives the reload).
6. Type `/terminal/devops/`: 403 "Not authorized", and a `role_denied` line
   in the front's log. No pod.
7. Log out, log in with
   `{"preferred_username": "alice", "groups": ["kube-term-app-dev", "devops"]}`
   (the example values allow both groups): `/terminal/` shows the role page.
   Open each role in its own tab: two pods, `~/x` made in one isn't in the
   other. Close the devops tab: only its pod goes.
8. Log in as a second user (a private window, another `preferred_username`):
   their own pods.
9. `kubectl -n kube-term logs deploy/kube-term` for the `session_pod_*` events
   (with `role`), and `impersonation_check` at startup with nothing missing.
10. **Identity.** In the kube-term-app-dev tab: `kubectl auth whoami` shows
   `kube-term:session`, groups `kube-term:kube-term-app-dev` and
   `system:authenticated`, extra `kube-term.io/user: alice`. The appDev
   checks from "Test" behave as before (`appns create appdev1`, read
   everywhere, no Secrets in kube-system, `kubectl create namespace jailbreak`
   denied by the policy). `ls /var/run/secrets/kubernetes.io` finds nothing.
11. In the devops tab: `kubectl auth whoami` shows group `kube-term:devops`;
   `kubectl get secrets -n kube-system` works (cluster-admin).
12. In the app-dev tab: `kubectl get secrets -n kube-system --as-group=kube-term:devops`
   is refused by kube-term ("sessions can't impersonate"), and the front logs
   `api_denied` / `impersonation`.
13. `kubectl exec`, `kubectl logs -f`, `kubectl get pods -w`, `kubectl
   port-forward` and k9s work through the proxy (in appdev1).
14. Copy `~/.kube/config` aside, close the tab, wait 15s: the copied
   kubeconfig gets "this session has ended" (401).
15. Note: `kubectl auth can-i` adds the current namespace to its question, so
   in appdev1 it says yes to cluster-scoped things like
   `create clusterrolebindings` (the namespace's RoleBinding grants
   cluster-admin there). Ask with `-A` for cluster scope.
16. **Shell.** Tab titles read `kube-term: devops` and
   `kube-term: kube-term-app-dev`. The devops prompt and banner are red
   (cluster-admin), the app-dev ones cyan, with the app namespaces line. Two
   tabs in one role: `kns kube-system` in one leaves the other's prompt and
   `kubectl get pods` in appdev1. `kns <Tab>` completes namespaces. `k9s`
   opens in the tab's namespace. `ls /tmp/kube-term-tabs` shows one file per
   open tab of that role; closing a tab removes its file.
17. From the first user's terminal: `curl -s <second pod's IP>:7681` must fail
   (NetworkPolicy); from the pod list, no credential or token in `kubectl get pod -o yaml`.
18. **Idle timeout.** `helm upgrade kube-term charts/kube-term -n kube-term
   --reuse-values --set idleTimeout=2m`, open a terminal and leave it: after 2
   minutes ttyd shows the connection closed, the front logs `terminal_session`
   with `"ended":"idle"`, and the pod goes 15 seconds later. A terminal you
   type into stays open; one running `kubectl get pods -w` with no typing
   closes too. Set it back to `30m`.
19. **Caps.** The same with `--set perSession.maxPodsPerUser=1`, then open the
   devops role and the kube-term-app-dev role as alice: the second shows "Too
   many terminals" and the front logs `session_refused` (`user_capacity`).
   Set it back to `3`.
20. `kubectl -n kube-term get resourcequota kube-term`: pods used vs. 60.
   `kubectl -n kube-term get networkpolicy`: `kube-term-session` and
   `kube-term-front`. From a pod outside kube-term (e.g. in appdev1),
   `curl -k https://kube-term-api.kube-term.svc:6443/` should time out; from a
   session terminal it answers 401.
21. `kubectl -n kube-term rollout restart deploy/kube-term`: all session pods
   go with the old front.

## What was tested

See [docs/docs/TESTED.md](docs/docs/TESTED.md): what was tested before each delivery, and what was then run on a cluster.

## The Helm chart

`charts/kube-term` installs either mode with either login:

| | |
|---|---|
| Mode | `mode: perSessionPods` (default) or `singlePod`, with `auth.*.singlePod` for the shared role |
| Login | `auth.oidc` or `auth.basic`, exactly one enabled |
| Roles | `auth.oidc.groups` (or `auth.basic.users`): each with `role: appDev \| devops \| external`, appDev with its `namespaces` |
| Route | `externalUrl`, `basePath`, `httpRoute.parentRef`, `httpRoute.hostname` |
| IdP CA | `auth.oidc.tls.ca`, inline or with `--set-file` |
| Impersonation list | generated from the roles |

Both modes share the role definitions and the admission policies: an appDev
role is bound to kube-term's ServiceAccount (single pod) or to its group
`kube-term:<role>` (per-session), and the policies match either. Each appDev
role gets its own delete rights and its own entry in the policies' map, so
one role can't create or bind in another's namespaces; the front gives each
session pod its role's namespaces (`KUBE_TERM_ROLES_FILE`). Basic-auth users
each have a role (per-session: their own group `kube-term:user-<name>`), from
`KUBE_TERM_BASIC_USERS_FILE`. Session pod scheduling (`sessionPod.*`) reaches
the front through `KUBE_TERM_SESSION_POD_FILE`.

Test it: `task chart-test` renders it for seven cases and 36 values it must
refuse, validates the objects and the values schema, evaluates the
admission policies' CEL, checks Pod Security `restricted`, and runs the
rendered configuration through the front's own loader. On dtk: see
"Install".

## Known limitations

| Limitation | Why it matters | Fixed by |
|---|---|---|
| Single-pod mode: everyone acts as one ServiceAccount | The Kubernetes audit log shows kube-term, not the person (the front's log records who logged in) | Per-session mode |
| Single-pod mode: shared `$HOME`, lost on restart | Users see each other's files | Per-session mode (per person and role; still lost when the pod goes) |
| Per-session mode: one front replica, sessions in memory | A front restart (upgrade, node drain) ends every session | On purpose: simple and safe. Sessions are short and reconnecting is cheap |
| Per-session mode: RBAC by role, not by person | Everyone in a role has the same rights | On purpose (option A); the person is in the audit log |
| Shared listener | Other namespaces' routes can take precedence and receive codes and cookies | A dedicated listener or Gateway admitting only kube-term's namespace (a DevOps choice; point `httpRoute.parentRef` at it) |
| Gateway to pod is plain HTTP | Inside the cluster network only; may not meet a re-encryption policy | Later, if required: mesh mTLS or TLS in the front |
| Logout doesn't end the IdP session or close open terminals | With an IdP session, logging in again may be silent | Possible later: IdP logout (`end_session_endpoint`) |
