# kube-term: increment 1

A browser terminal running in a pod, with `kubectl`, `helm`, `k9s`, `curl` and `openssl`, for app teams
to support their applications. One pod, reached through the cluster's Gateway
at `/terminal/` (or with `kubectl port-forward`). Users log in with OIDC (or,
optionally, basic auth); every user gets the single **app-dev** role.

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
                                                                      (kube-term ServiceAccount = app-dev role)
```

## The app-dev role

| | |
|---|---|
| **Full control** | Everything inside `appdev1` and `appdev2`, including creating and deleting those namespaces. |
| **Read** | Everything in every namespace, **except Secrets**, plus cluster-scoped objects (nodes, CRDs, storage classes, …). No exec, attach, port-forward or proxy outside `appdev1`/`appdev2`. |
| **Nothing else** | No cluster-scoped writes: no CRDs, ClusterRoles, webhooks, other namespaces. DevOps installs and runs anything cluster-level (cert-manager, metrics-server, …) with its own kubectl. |

How it's built (`deploy/base/10-rbac.yaml`):

- **Read** is the built-in `view` ClusterRole, bound cluster-wide, plus
  `kube-term-cluster-read`, which lists cluster-scoped kinds **by name**.
  Neither uses `*`: a wildcard read would also grant `get` on `pods/exec`
  (exec over WebSockets needs only `get`), `nodes/proxy` (runs commands through
  the kubelet) and Secrets everywhere. Each of those is a way to become someone
  more powerful.
- **Full control** of a namespace is a RoleBinding to `cluster-admin` *inside
  that namespace*, which grants nothing outside it.
- **Creating the namespaces.** RBAC can't say "may create only these names", and
  a namespace's RoleBindings disappear when it's deleted. So app-dev may create
  namespaces and RoleBindings, and may bind `cluster-admin`, and a
  set of ValidatingAdmissionPolicies (`deploy/base/40-admission-policy.yaml`, one
  per kind) limits those to
  `appdev1`/`appdev2`. Namespaces must also carry
  `pod-security.kubernetes.io/enforce: baseline` (or `restricted`), which blocks
  privileged and host-mounting pods. `appns create` does all of it in one step.

The admission policies apply **only** to requests from kube-term's
ServiceAccount. No controller, add-on or DevOps request is ever evaluated by
them. They also deny `spec.externalIPs` on Services (CVE-2020-8554).

**The RoleBinding policy is load-bearing.** Without
`kube-term-app-dev-rolebindings`, app-dev's right to bind
`cluster-admin` would work in any namespace, kube-system included. app-dev can't
modify admission policies, but anyone with cluster-admin can, so alert on
changes to it (audit log) and run `task verify-role` after cluster changes.

The two namespace names are hard-coded in three places; keep them in sync:
`deploy/base/10-rbac.yaml`, `deploy/base/40-admission-policy.yaml`,
`deploy/base/20-deployment.yaml` (`KUBE_TERM_NAMESPACES`).

### Prerequisites (DevOps, outside this repo)

- **Kubernetes 1.30+** (ValidatingAdmissionPolicy v1).
- **IMDSv2 with a hop limit of 1 on every node.** Otherwise any pod, the
  terminal included, can get the node's IAM credentials and act as the node.
  On EKS with the VPC CNI and network policy enforcement, also enable the
  optional `components/eks-no-imds` in your overlay, which blocks
  the metadata address for the kube-term pod. Leave it off on Cilium with
  default settings: there, `ipBlock` doesn't match pod or node addresses, so
  the policy blocks DNS and a node-hosted API server.
- **No cluster-scoped permissions for ServiceAccounts in `appdev1`/`appdev2`.**
  app-dev can run pods as any ServiceAccount in its namespaces, so it inherits
  whatever those ServiceAccounts can do, IAM roles (Pod Identity/IRSA) included.
- **CRD-based resources** are visible to app-dev only if their ClusterRoles carry
  the `rbac.authorization.k8s.io/aggregate-to-view` label. Many charts ship
  that; for one that doesn't, add a small aggregating ClusterRole.

## Login

The **front** container (`kube-term-front`, Go, in `front/`) authenticates every
request and proxies authenticated ones to ttyd. ttyd listens on the pod's
loopback interface only, so nothing outside the pod can reach it, and it accepts
a request only if it carries the `X-Kube-Term-User` header (ttyd
`--auth-header`). The front sets that header after authenticating the user and
removes any copy a client sends. Login secrets are given to the front container
only; terminal users can't read them.

**OIDC** (the `oidc-*` overlays, via `deploy/components/oidc-mock-http` or `-https`): the authorization code
flow with PKCE, `state` and `nonce`. The front verifies the ID token itself:
signature (RS256/384/512 or ES256/384 from the issuer's JWKS; `none` and HMAC
are refused), `iss`, `aud`/`azp`, `exp`/`iat`/`nbf` and `nonce`. It then
requires membership in one of the groups in `OIDC_ALLOWED_GROUPS`. On success it sets an HttpOnly,
SameSite=Lax session cookie signed with a per-process key, valid for
`KUBE_TERM_SESSION_MAX`. **Open terminals are closed when the session ends**,
and restarting the pod ends all sessions. The front also refuses WebSocket
handshakes from other origins.

**Single-pod mode: OIDC decides who may open a terminal, not what they can
do.** Everyone still acts as kube-term's ServiceAccount (the app-dev role).
The front logs who logged in and who opened which terminal, which gives partial
attribution. In per-session mode, each session acts as its role's group,
impersonated by the front, with the person's name in the Kubernetes audit
log (see "Per-session mode").

**Basic auth** (the `basic-*` overlays): `KUBE_TERM_AUTH=basic`, with
the `user:password` from Secret `kube-term-auth` (`task admin-creds`). Useful
with port-forward when there's no IdP.

### Front configuration (environment of the `front` container)

| Variable | Default | |
|---|---|---|
| `KUBE_TERM_AUTH` | `oidc` (Deployment sets `basic`; the `oidc-mock-*` components set `oidc`) | `oidc` or `basic` |
| `KUBE_TERM_BASE_PATH` | `/terminal` | Must match the HTTPRoute path and ttyd's `TTYD_BASE_PATH` |
| `KUBE_TERM_UPSTREAM` | `http://127.0.0.1:7681` | ttyd |
| `KUBE_TERM_SESSION_MAX` | `8h` | Session length; terminals close when it ends |
| `KUBE_TERM_COOKIE_SECURE` | `true` if the redirect URL is https | |
| `KUBE_TERM_BASIC_CREDENTIAL` | | basic mode: `user:password` |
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
| `OIDC_CA_FILE` | | PEM file of extra CAs to trust, on top of the system's, when calling the issuer (a private CA). Read at startup |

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
| `terminal_session` | A terminal closed: `user`, `started`, `duration` (per-session mode: also `role`, `pod`) |
| `terminal_refused` | A WebSocket refused: `cross_origin` or upstream error |
| `logout` | `user` |
| `session_pod_created`, `session_pod_ready`, `session_pod_deleted` | Per-session mode: `user`, `role`, `pod`; ready adds `startup`, deleted adds `lifetime` |
| `role_denied` | Per-session OIDC mode: a URL named a role that isn't one of the user's (`user`, `role`, `roles`, `path`, `client`) |
| `role_unusable` | Per-session OIDC mode: an allowed group of the user's can't be a URL path segment (e.g. contains a space), so it's not offered |
| `session_error` | Per-session mode: a session pod couldn't be created or didn't start (`reason`) |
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
cookie key is per process), and the next `task kustomize-deploy` sets the level
back to the manifests' default. `set env ... KUBE_TERM_LOG_LEVEL-` removes it.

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

Set by the `*-session` overlays (`task kustomize-deploy MODE=per-session`).
Instead of a terminal container shared by everyone, each user gets a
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
- **Basic-auth login has no roles:** `/terminal/` is the terminal, one pod
  per user, as in step 1.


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
  replica**; the overlay's rollout strategy stops the old front before the new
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
- A **NetworkPolicy** admits only the front's pods to port 7681.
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
only. On dtk: `kube-term:kube-term-app-dev` holds the app-dev role
(`base/10-rbac.yaml`, beside kube-term's ServiceAccount; the admission policies
match both), and `kube-term:devops` is bound to `cluster-admin`
(`components/dtk-roles`, OIDC overlays only). Basic-auth users all get
`KUBE_TERM_BASIC_ROLE` (`kube-term-app-dev`).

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
- **The front can impersonate only that.** `components/per-session/rbac.yaml`
  (ClusterRole `kube-term-front-impersonate`): user `kube-term:session`, the
  listed groups, the user extra `kube-term.io/user`. Not other users, not
  `system:` groups, not ServiceAccounts. **Keep the group list in step with
  `OIDC_ALLOWED_GROUPS`** (and `KUBE_TERM_BASIC_ROLE`): at startup the front
  checks each one (SelfSubjectAccessReview) and logs `impersonation_check`
  with what's missing; a role missing there opens a terminal whose kubectl
  gets "forbidden". The Helm chart will generate the list from one value.
- **TLS:** the proxy's certificate is made by the front at startup, for the
  host of `KUBE_TERM_API_URL`; each session's kubeconfig trusts exactly that
  certificate. A restarted front makes a new one (and all sessions end
  anyway).
- **Who can read the session Secrets can act as those sessions** (the
  kubeconfig token): anyone with `get` on Secrets in the kube-term namespace.
  The app-dev role can't; `cluster-admin` can, and could do anything anyway.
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

**Front settings in per-session mode** (the overlay sets them):

| Variable | Default | |
|---|---|---|
| `KUBE_TERM_POD_NAMESPACE`, `KUBE_TERM_POD_NAME`, `KUBE_TERM_POD_UID` | | Required, from the Downward API: session pods run in the front's namespace and are owned by its pod |
| `KUBE_TERM_SESSION_IMAGE` | | Required. The overlay sets it to the same image as the front (kustomize's `images:` doesn't rewrite env values; keep them in step) |
| `KUBE_TERM_SESSION_IMAGE_PULL_POLICY` | `IfNotPresent` | The overlay uses `Always`, like the Deployment, while images are tagged `latest` |
| `KUBE_TERM_SESSION_SERVICEACCOUNT` | `kube-term-session` | Session pods' ServiceAccount. No token is mounted, whichever it is |
| `KUBE_TERM_SESSION_USER` | `kube-term:session` | The impersonated user. Not a `system:` name |
| `KUBE_TERM_GROUP_PREFIX` | `kube-term:` | Role → impersonated group. Not `system:` |
| `KUBE_TERM_BASIC_ROLE` | | Required with basic auth: every basic-auth user's role (the overlay: `kube-term-app-dev`) |
| `KUBE_TERM_API_LISTEN` | `:6443` | The API proxy (TLS) |
| `KUBE_TERM_API_URL` | `https://kube-term-api.<namespace>.svc:6443` | The API proxy as session pods reach it; its host is in the proxy's certificate |
| `KUBE_TERM_SESSION_GRACE` | `15s` | `0s` deletes the pod as soon as its last terminal closes |
| `KUBE_TERM_SESSION_START_TIMEOUT` | `90s` | |
| `KUBE_TERM_SESSION_PORT` | `7681` | ttyd in the session pod |
| `KUBE_TERM_NAMESPACES`, `KUBE_TERM_DEFAULT_NAMESPACE` | | Passed on to session pods |
| `KUBE_TERM_TERMINAL_OPTIONS_FILE` | | Fonts and colors, copied into each session pod's Secret |

Session pods: requests 50m CPU and 128Mi, limit 1Gi (enough for k9s); `$HOME`
up to 1Gi; restricted Pod Security; `restartPolicy: Never`.

**The front's own permissions** (`components/per-session/rbac.yaml`): create,
get, list and delete pods, and create, list and delete Secrets (never read),
in its namespace; and impersonating the session identity, as above. (A pod
creator can run pods as any ServiceAccount of its namespace: keep
ServiceAccounts with rights out of the kube-term namespace, apart from
kube-term's own, which single-pod mode uses.)

**Verify** with an admin kubeconfig: `task verify-role AS=session` checks the
app-dev role as a `kube-term-app-dev` session (the same allows and denies as
single-pod mode), that a session without a role group gets nothing, that
`kube-term-session` gets nothing, and the front's exact impersonation rights
(user and groups listed yes; `admin`, `system:masters`, other groups,
ServiceAccounts, other extras no).

## Terminal appearance

`deploy/base/terminal-options.conf` sets the browser terminal's fonts and
colors: one ttyd client option per line, `key=value`, which ttyd passes to
xterm.js. The default is black text on a white background, with ttyd's other
defaults kept. The allowed keys are `fontSize`, `fontFamily`, `theme`,
`fontWeight`, `fontWeightBold`, `lineHeight`, `letterSpacing`, `cursorStyle`,
`cursorBlink`, `scrollback`, `disableLeaveAlert` and `rendererType`; the file
documents each one.

- **How it gets to ttyd.** Kustomize turns the file into a ConfigMap
  (`kube-term-terminal-options-<hash>`) mounted in the terminal container;
  `entrypoint.sh` turns each line into `--client-option key=value`.
- **Changing it.** Edit the file and `task kustomize-deploy`. The ConfigMap's
  name changes with its content, which rolls the Deployment (and ends open
  sessions). `kubectl apply` leaves the previous ConfigMaps behind; they're
  harmless, or delete them by name. No image rebuild needed.
- **Mistakes stop the terminal container** with a message in its log
  (`kubectl -n kube-term logs deploy/kube-term -c terminal`): an unknown key
  (e.g. `fontsize`), a line without a value, an `=` inside a value (ttyd would
  cut it off), or a `theme` that isn't a one-line JSON object.
- **Value types.** ttyd reads a value as JSON when it can (numbers,
  `true`/`false`, the `theme` object), otherwise as a string. A string that
  starts like a number needs JSON quotes: `fontFamily="0xProto,monospace"`.
- **Fonts** must be installed on each user's machine: the browser draws the
  text.
- **The theme** sets the cursor, the selection color (xterm's default is
  invisible on white) and all 16 ANSI colors, because ttyd's palette is meant
  for a dark background. Every text color has at least 4.5:1 contrast on white.
- **Per user**, URL query parameters override the file for that browser, e.g.
  `https://dtk.io/terminal/?fontSize=18` or
  `?theme={"background":"#000000","foreground":"#ffffff"}`. Logging in drops
  the query string, so such a bookmark takes effect once you have a session.

In the Helm chart, the same settings will be a `terminal.clientOptions` map
in values.yaml, rendered into this file, with a values schema doing the checks
`entrypoint.sh` does now.

## k9s

k9s (`k9s` in any terminal) is installed from its GitHub release, with the
skins (color schemes) from the same tag in `/usr/local/share/k9s/skins`. It
uses the same kubeconfig and ServiceAccount as kubectl, so it can see and do
exactly what the app-dev role allows; nothing more.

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
  on a busy cluster, and all sessions share the terminal container. Its limit
  is now 2Gi (request 128Mi); if it's exceeded the container is killed and
  every session ends. The per-session install mode removes this sharing.
- **Image size.** The k9s binary is about 140MB, more than kubectl and helm
  together; the image roughly doubles.

### Installation considerations (for the Helm docs)

- k9s adds about 140MB to the image: a one-time pull per node.
- Memory: size the terminal container's limit for the number of concurrent k9s
  users (100-300Mi each on a busy cluster, plus the shells); exceeding it ends
  every session. Make it a chart value.
- Light terminal theme: k9s's default skin assumes a dark terminal; the image
  defaults to `one-light`. If the chart's terminal theme is changed to dark,
  change the k9s skin too.
- Keep `disableLeaveAlert=false` so Ctrl+W in k9s doesn't silently close the
  tab.
- k9s's update check is off, so air-gapped sites see no delays or errors from
  it.
- k9s's privileged features (node shell) stay blocked by the app-dev role and
  Pod Security; port-forwards stay inside the pod.
- License: Apache 2.0 (the binary and the skins; `LICENSE` is installed next
  to the skins).

## Layout

```
Taskfile.yml                    build, export, deploy, credential and verify tasks (`task` lists them)
Dockerfile                      two stages: download tools, then a small Alpine runtime
tools.d/
  _common.bash                  helpers: arch detection, version lookup, sha256 check
  10-kubectl.sh                 one script per tool, run in number order
  20-helm.sh
  30-ttyd.sh
  40-k9s.sh                     k9s, plus its bundled skins
front/                          kube-term-front (Go, standard library only) and its tests
entrypoint.sh                   starts ttyd: loopback + --auth-header beside the front, or pod network + credential in a session pod
bin/appns                       create/delete the app namespaces
rootfs/etc/profile.d/kube-term.sh   kubeconfig (shared + per tab), completion, `k`/`kns`, prompt, banner, k9s config
rootfs/usr/local/share/kube-term/k9s-config.yaml   the k9s config each pod starts with
deploy/                         kustomize
  base/                         basic auth, no route
    kustomization.yaml          resource list + image name/tag
    00-namespace.yaml           kube-term namespace (Pod Security: restricted)
    10-rbac.yaml                ServiceAccount + the app-dev role
    20-deployment.yaml
    30-service.yaml
    40-admission-policy.yaml    constraints on the app-dev role only
    terminal-options.conf       the terminal's fonts and colors (ConfigMap via configMapGenerator)
  overlays/<auth>-<tls>/        what you deploy: the base plus components (see "Deploy")
  overlays/<auth>-<tls>-session/  the same in per-session mode
  components/dtk-gateway-http/  HTTPRoute on desktop-kubernetes' Gateway, listener http (tls: none)
  components/dtk-gateway-https/ HTTPRoute on listener https, plus http→https redirect (tls: 1way, mtls)
  components/oidc-mock-http/    OIDC via the mock-oauth2-server add-on, over http (tls: none)
  components/oidc-mock-https/   the same over https on port 8443, trusting the gateway CA (tls: 1way, mtls)
  components/per-session/       per-session mode: front and session ServiceAccounts, front RBAC (sessions, impersonation),
                                NetworkPolicy, API proxy Service, Deployment patch
  components/dtk-roles/         dtk test roles: kube-term:devops → cluster-admin (OIDC per-session overlays)
  components/eks-no-imds/       optional (EKS): no instance metadata from the terminal
test/verify-role.sh             checks every expected allow/deny (task verify-role [AS=session])
```

### How tools are installed

Like `devbox-alma10/tools.d`, each tool is a self-contained numbered script, and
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

If you change `REGISTRY`, `ORG` or `TAG`, change `images:` in
`deploy/base/kustomization.yaml` to match.

## Development loop

```sh
task unzip-increment -- kube-term-increment-1.tar.gz   # unpack a new increment over this directory
task image KUBECTL_VERSION=1.35
task image-export
task kustomize-deploy TLS=1way                          # apply deploy/overlays/oidc-1way (AUTH=oidc default), then trust-ca
task admin-creds                                        # basic mode only: create the login Secret, print the password
kubectl -n kube-term rollout restart deploy/kube-term   # pick up a rebuilt :latest image
task verify-role                                        # check the role (admin kubeconfig)
task test-front                                         # front's tests (needs Go; the image build runs them too)
```

`unzip-increment` overwrites files that are in the archive and never deletes.

If kubectl in the terminal hangs (`lookup kubernetes.default.svc: i/o timeout`,
or a dial timeout to the API server), check for a NetworkPolicy in the
kube-term namespace: `kubectl -n kube-term get networkpolicy`. The optional
`eks-no-imds` component is only for EKS with the VPC CNI.

### Upgrading to the per-session version

- Rebuild the image (`task image image-export`): the front has the new mode,
  and `entrypoint.sh` the session-pod way of starting ttyd.
- Single-pod mode is unchanged: `task kustomize-deploy AUTH=<auth> TLS=<tls>`.
- Per-session: `task kustomize-deploy AUTH=<auth> TLS=<tls> MODE=per-session`.
  Switching between the two with `kubectl apply` works both ways (the terminal
  container, volumes and ServiceAccount change on the Deployment).

### Upgrading to the shell polish version

- Rebuild the image (profile script, `entrypoint.sh`); nothing in the
  manifests changed. Both modes get per-tab namespaces; per-session also the
  role in tab titles, prompts and banners.
- In single-pod mode the generated kubeconfig's cluster is now named
  `kube-term` (was `in-cluster`); it's regenerated in each new pod.

### Upgrading to the impersonation version

- Rebuild the image (front, profile script, `appns`), then redeploy. The
  base changes for both modes: the app-dev bindings gain the group
  `kube-term:kube-term-app-dev`, and the admission policies match it (their
  match condition is renamed `is-app-dev`). Single-pod mode behaves as before.
- Per-session: new objects (ServiceAccount `kube-term-session`, ClusterRole
  and ClusterRoleBinding `kube-term-front-impersonate`, Service
  `kube-term-api`, and on OIDC overlays ClusterRoleBinding `kube-term-devops`).
  Check the front's log for `impersonation_check` without `missing`.
- App namespaces created in single-pod mode (or before this version) bind
  kube-term's ServiceAccount only: run `appns create <ns>` again from a
  kube-term-app-dev session to add the group's binding (the namespace is
  kept).

### Upgrading to the roles-in-the-URL version

- Rebuild the image and redeploy with `MODE=per-session`. Bookmarks of
  `/terminal/` still work (the role page or the single role). Everyone logs in
  again anyway (the new front has a new signing key), which records the roles.
- The `oidc-mock-*` components now allow `kube-term-app-dev,devops`, to test
  two roles. In single-pod mode a `devops` login gets the same app-dev rights
  as everyone.
- Single-pod mode and basic login are unchanged.

### Upgrading to the allowed-groups version

- `OIDC_REQUIRED_GROUP` is replaced by `OIDC_ALLOWED_GROUPS`, a comma-separated
  list (e.g. `devops,project-x-dev`). The front refuses to start if the old
  variable is still set, so a stale manifest can't silently admit the wrong
  people. The `oidc-mock-*` components are updated; check any copies.
- Rebuild the image, then `task kustomize-deploy AUTH=oidc TLS=<tls>`.

### Upgrading to the curl and openssl version

- Rebuild the image (`task image image-export`) and restart:
  `kubectl -n kube-term rollout restart deploy/kube-term`.
- Both trust the system CAs only. For `https://dtk.io/...` from the terminal,
  pass the gateway CA: `curl --cacert <file>`, with the file copied in from
  ConfigMap `kube-public/dtk-ca` (readable with the app-dev role:
  `kubectl -n kube-public get cm dtk-ca -o jsonpath='{.data.ca\.crt}' > ~/dtk-ca.crt`).

### Upgrading to the k9s version

- Rebuild the image (`task image image-export`); it now runs `tools.d/40-k9s.sh`.
  Docker's cache keeps the earlier tools layer only if nothing in `tools.d`
  changed, so this build downloads all tools again.
- `task kustomize-deploy AUTH=<auth> TLS=<tls>`: the terminal container's
  memory limit goes from 512Mi to 2Gi.

### Upgrading to the terminal appearance version

- Rebuild the image (`entrypoint.sh` reads the options file), then
  `task kustomize-deploy AUTH=<auth> TLS=<tls>`.
- The terminal turns black on white. To keep ttyd's dark look, empty
  `deploy/base/terminal-options.conf` (or delete its `theme` line).

### Upgrading to the TLS modes version

- The base moved to `deploy/base/` (without route or login); you deploy an
  overlay, `deploy/overlays/<auth>-<tls>`. `task kustomize-deploy`
  takes `AUTH` (`basic`, `oidc`; default `oidc`) and `TLS` (`none`, `1way`,
  `mtls`; default `none`, like the istio add-on). **Match `TLS` to the istio
  add-on's `tls` setting.**
- `unzip-increment` doesn't delete, so remove the moved and replaced files once:
  `rm -r deploy/kustomization.yaml deploy/[0-9]*.yaml deploy/components/dtk-gateway deploy/components/oidc-mock`.
- With TLS, the issuer moved to port 8443: `https://dtk.io:8443/mock-oauth2-server/kube-term`.
  Reinstall the `istio` add-on (new 8443 listener) and the `mock-oauth2-server`
  add-on (comments only), then `task kustomize-deploy TLS=<mode>`.
- In the istio add-on, delete `gateway-template.yaml` (replaced by
  `gateway-class.yaml` and `gateway-<tls>.yaml`) and add `tls: 1way` (or
  `mtls`) to its `config.yaml` entry: the default is `none`, which removes the
  https listeners.
- No image rebuild needed.

### Upgrading to the TLS version

- **Rebuild the image**: the front has the new `OIDC_CA_FILE` option.
- **Reinstall the `istio` add-on** (with the `coredns` add-on's `import`
  change in place). It creates the gateway CA and certificate, ConfigMap
  `kube-public/dtk-ca` and the CoreDNS override; see its README.
- **Reinstall the `mock-oauth2-server` add-on**: its route now attaches to
  both listeners, so it answers on `https://dtk.io/...`.
- **Import the CA into Firefox**: `generated/dtk-ca/ca.crt` in your
  desktop-kubernetes directory (steps in the istio add-on's README, "Trusting
  the CA in Firefox").
- `task kustomize-deploy` now also runs `task trust-ca`, which copies the CA
  into ConfigMap `kube-term/kube-term-ca`. The pod waits in
  `ContainerCreating` until that ConfigMap exists.
- Browse to `https://dtk.io/terminal/`. `http://dtk.io/terminal...`
  redirects there.

### Upgrading to the OIDC version

- **Rebuild the image** (`task image && task image-export`): it now contains
  `kube-term-front`, and the entrypoint changed.
- The Service port changed from 7681 to **8080** (port-forward commands too).
- The Deployment now has two containers, `front` and `terminal`; logs and
  `kubectl exec` need `-c front` or `-c terminal`.
- `kube-term-auth` is now only used in basic mode and may be left in place.
- The `istio` add-on's CoreDNS rewrite must be in place: the front reaches the
  IdP at `dtk.io` from inside the cluster.

### Upgrading from the earlier increment 1

The earlier version bound `edit` in the kube-term namespace. `kubectl apply`
doesn't delete objects that disappeared from the manifests, so remove it once:

```sh
kubectl -n kube-term delete rolebinding kube-term-edit --ignore-not-found
kubectl -n kube-term delete networkpolicy kube-term-no-imds --ignore-not-found   # unless you enabled eks-no-imds
kubectl delete validatingadmissionpolicybinding kube-term-app-dev --ignore-not-found   # replaced by three
kubectl delete validatingadmissionpolicy kube-term-app-dev --ignore-not-found          # kube-term-app-dev-* policies
rm -f deploy/50-networkpolicy.yaml        # moved to deploy/components/eks-no-imds/
```

Also delete anything you installed into the kube-term namespace while testing
(e.g. `helm -n kube-term uninstall demo`): that namespace now enforces the
`restricted` Pod Security level.

## Deploy

Pick the overlay for your login type and the istio add-on's `tls` setting:

| | istio `tls: none` | `tls: 1way` | `tls: mtls` |
|---|---|---|---|
| **basic** | `basic-none` | `basic-1way` | `basic-mtls` |
| **oidc** (mock-oauth2-server) | `oidc-none` | `oidc-1way` | `oidc-mtls` |

```sh
task kustomize-deploy AUTH=oidc TLS=1way   # = kubectl kustomize deploy/overlays/oidc-1way | kubectl apply -f -
                                           #   then task trust-ca (oidc with TLS only)
kubectl -n kube-term rollout status deploy/kube-term
task verify-role                           # with your admin kubeconfig
```

What each `TLS` value changes in kube-term:

| | `none` | `1way` | `mtls` |
|---|---|---|---|
| Route | listener `http` (80) | listener `https` (443), plus a redirect from `http` | same as `1way` |
| Browser URL | `http://dtk.io/terminal/` | `https://dtk.io/terminal/` | same, and Firefox asks for your client certificate |
| Issuer (oidc) | `http://dtk.io/mock-oauth2-server/kube-term` | `https://dtk.io:8443/mock-oauth2-server/kube-term` | same as `1way` |
| CA for the front (oidc) | none | `kube-term-ca` (`task trust-ca`) | same as `1way` |
| Cookies | not `Secure` | `Secure` | `Secure` |

`mtls` and `1way` are the same for kube-term: the gateway checks the client
certificate before any request reaches a route, and nothing is passed to
kube-term about it. The issuer is on port 8443 in both because the gateway
exempts that port from client certificates: kube-term's front has none, and
calls the issuer from inside the cluster. On the site, the IdP is behind a
different entry point, so the issuer URL there is simply Keycloak's.

Switching modes: change the istio add-on's `tls` and rerun its installer,
then `task kustomize-deploy TLS=<mode>`. `kubectl apply` removes what the old
overlay had and the new one doesn't (e.g. the redirect route, the CA volume).

With an `oidc-*` overlay, log in through mock-oauth2-server; see "Test". In basic mode, `task admin-creds` creates Secret
`kube-term-auth` (`admin:<random hex>`) and prints the password; to rotate it,
delete the Secret, run `task admin-creds` again and restart the Deployment.

`task verify-role` impersonates kube-term's ServiceAccount and checks 38
expected allows and denies (50 once `appdev1`/`appdev2` exist), using
`kubectl auth can-i` for RBAC and server-side dry-run for the admission policy,
so nothing is created. Admission checks pass only if the denial comes from the
`kube-term-app-dev-*` policies themselves, so a missing policy is reported even where
RBAC would allow the request. Run it again after `appns create` to also check
access inside the app namespaces.

## Access

**Through the Gateway.** The overlays attach an HTTPRoute to
desktop-kubernetes' Gateway from the istio add-on (`istio-ingress/dtk-gateway`),
for path `/terminal` on any host name: on listener `http` with `tls: none`
(browse to `http://dtk.io/terminal/`), and as described here with `1way` and
`mtls`, on listener `https`. The gateway
terminates TLS with a certificate from the add-on's private CA (for `dtk.io`
and `*.dtk.io`) and forwards plain HTTP to the kube-term Service. A second
route, `kube-term-https-redirect` on the `http` listener, sends
`http://<host>/terminal...` to the same URL over https (302). The gateway proxy
binds ports 80 and 443 on the controller node, so browse to the controller
(`dtk.io` if `/etc/hosts` maps it), after importing the CA into your browser:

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
`dtk.io`, not `localhost`; it's also `Secure` now, so a browser won't send it
over `http://localhost`. Use basic mode for port-forward.

For another cluster, copy `deploy/components/dtk-gateway-https`, point
`parentRefs` at that cluster's Gateway, and add `hostnames`.

**About the shared listener.** `dtk-gateway`'s listeners accept routes
from every namespace, including `appdev1`/`appdev2`. app-dev could attach its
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

Browse to `https://dtk.io/terminal/` (`http://` with `TLS=none`; with `mtls`,
pick your client certificate when Firefox asks). You're sent to
mock-oauth2-server's login page, on port 8443:

| Field | Value |
|---|---|
| Username | `alice` |
| Claims | `{"preferred_username": "alice", "groups": ["kube-term-app-dev"]}` |

You land in the terminal; the banner says `logged in as alice`. Log in shapes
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

# read everywhere, but no Secrets or exec outside the app namespaces
kubectl get pods -n kube-system               # works
kubectl get secrets -n kube-system            # Forbidden
kubectl exec -n kube-system <a-pod> -- ls     # Forbidden
kubectl get nodes                             # works

# what the policy stops
kubectl create namespace jailbreak            # denied by kube-term-app-dev-namespaces
kubectl create namespace appdev2              # denied: no Pod Security label (use appns)
kubectl create rolebinding x --clusterrole=cluster-admin \
  --serviceaccount=kube-term:kube-term -n kube-system   # denied by kube-term-app-dev-rolebindings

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

1. `task image image-export && task kustomize-deploy AUTH=oidc TLS=<tls> MODE=per-session`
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
   (the mock overlays allow both groups): `/terminal/` shows the role page.
   Open each role in its own tab: two pods, `~/x` made in one isn't in the
   other. Close the devops tab: only its pod goes.
8. Log in as a second user (a private window, another `preferred_username`):
   their own pods.
9. `kubectl -n kube-term logs deploy/kube-term` for the `session_pod_*` events
   (with `role`), and `impersonation_check` at startup with nothing missing.
10. **Identity.** In the kube-term-app-dev tab: `kubectl auth whoami` shows
   `kube-term:session`, groups `kube-term:kube-term-app-dev` and
   `system:authenticated`, extra `kube-term.io/user: alice`. The app-dev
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
15. With an admin kubeconfig: `task verify-role AS=session`.
   Note: `kubectl auth can-i` adds the current namespace to its question, so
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
18. `kubectl -n kube-term rollout restart deploy/kube-term`: all session pods
   go with the old front.

## What was tested before delivery

**Per-session mode (increment 2, step 1):**

- The front's new tests, against a fake Kubernetes API (pods and Secrets,
  label selectors, bearer token) and a fake session ttyd that only answers
  requests carrying a credential stored in one of the Secrets:
  - the page shows "Starting your terminal…" until the pod is ready, then the
    pod's page, assets and token; terminals reach the user's own pod;
  - a second tab shares the pod, closing one of two keeps it, closing the last
    deletes the pod and Secret after the grace period;
  - a reload within the grace period keeps the same pod;
  - two users get two pods, each cookie reaching only its owner's pod, and pod
    names don't contain user names;
  - before the pod is ready, assets, the token and the WebSocket get 503;
  - an image pull failure deletes the pod and shows the reason; the next load
    starts a new one;
  - an unused pod is deleted after the start timeout plus grace;
  - the login session's expiry closes the terminal, and the pod goes;
  - the manifests: credential in the Secret only, terminal options copied,
    labels, controller owner reference to the front pod,
    `activeDeadlineSeconds`, restricted security contexts, image and env;
  - the startup sweep deletes session objects in the namespace only;
  - configuration defaults and every invalid value;
  - all of it under the race detector.
- Mutation checks: not sending the credential, or deleting a pod while a
  terminal is still open, each makes a test fail.
- The session Pod and Secret manifests against the Kubernetes 1.34 schema and
  Pod Security "restricted".
- `entrypoint.sh` in both ways of starting ttyd (stub `ttyd`), and a credential
  file without `user:password` refused.
- All twelve overlays (emulated kustomize, now with `$patch: delete`):
  per-session ones have only the front container, the `kube-term-front`
  ServiceAccount and its Role, the mode's env with the session image equal to
  the front's, a NetworkPolicy whose selectors match the session pods' and the
  front's labels, and a Deployment selector and Service selector that **don't**
  match session pods.

Step 1 was then run on dtk by the user (the checklist in "Test per-session
mode"): all as expected.

**Per-session mode, step 2 (roles in the URL):**

- The step-1 tests, moved to `/terminal/<role>/`, with ttyd still seeing
  `/terminal/` paths.
- New tests (`front/roles_test.go`): the role page (only the user's usable
  roles, in configured order, no pod started); a single role redirected to;
  `/terminal/<role>` without a slash redirected; 403 plus `role_denied` and no
  pod for another allowed group, an unknown group, `oauth2`, an encoded space,
  page, token and WebSocket alike; an encoded `/../` in the path refused
  (400); two roles giving two pods, each tab's requests reaching its own
  role's pod (checked by the credential the fake ttyd receives), closing one
  role's last terminal deleting only that pod; no usable role; basic login
  without roles; `userRoles` (order, full paths, duplicates) and
  `validRoleName`; all under the race detector.
- Mutation checks: dropping the membership check, or not stripping the role
  before proxying, each makes tests fail.

Step 2 was then run on dtk by the user: as expected.

**Per-session mode, step 3 (impersonation):**

- The front's new tests (`front/apiproxy_test.go`), with the real API proxy
  over TLS in front of the fake API server, and clients built only from the
  kubeconfig in the session Secret (its server, CA and token), as kubectl
  would:
  - a session's request reaches the API server with the front's token,
    `Impersonate-User: kube-term:session`, the role's group and the user
    extra, nothing else, path and query intact, and the session's token
    nowhere; the extra's header decodes to `kube-term.io/user`;
  - two roles of one user: two tokens, two groups; basic auth: the basic
    role's group;
  - no token, a wrong token, the front's own token, a closed session's token:
    401 with a Kubernetes `Status`, `api_denied`, nothing forwarded;
  - `Impersonate-User`, `-Group` (another role, `system:masters`), `-Extra-*`
    (any case), `-Uid` from a session: 403, nothing forwarded;
  - tokens end with the login session and with a failed pod, and are dropped
    with the pod;
  - watches stream (the first event arrives before the response ends);
    `exec`-style upgrades pass through both ways;
  - the startup check asks exactly the user, each role's group (full paths
    stripped, unusable names skipped) and the extra, and names what's
    missing;
  - the certificate verifies for its host only, and only against its own
    CA;
  - the manifests: no ServiceAccount token, `kube-term-session`, kubeconfig
    in the Secret only (context named after the role, default namespace),
    `KUBE_TERM_GROUP`; configuration defaults and refused values
    (`system:` user or prefix, http or path in the API URL, missing or invalid
    basic role).
  - All of it under the race detector.
- Mutation checks: not refusing impersonation headers, not setting the group,
  accepting unknown tokens, ignoring the login session's end, keeping a
  forgotten pod's token: each makes tests fail.
- The session Pod and Secret against the Kubernetes 1.34 schema.
- The admission policies' new match condition, evaluated with a CEL
  interpreter: true for kube-term's ServiceAccount and for a session in
  kube-term-app-dev, false for a devops session and for others (including a
  request without groups).
- All twelve overlays (emulated kustomize): per-session ones have the API
  Service selecting the front and its `api` port (and the `http` port kept),
  an impersonation ClusterRole whose users are exactly `kube-term:session`,
  whose groups cover every allowed group (OIDC) or the basic role, with no
  `system:` names, bound only to `kube-term-front`; a token-less
  `kube-term-session`; the devops binding only on OIDC overlays. All twelve
  have the group on the three app-dev bindings and in the three policies.
- `verify-role.sh session` and `appns` (both subjects) against a stub
  `kubectl`; the profile script in a session pod's environment (kubeconfig
  copied, mode 600, banner).

Step 3 was then run on dtk by the user: as expected (the `can-i` answer
for cluster-scoped resources, explained under "Test per-session mode", is
kubectl's namespace default, not a gap).

**Per-session mode, step 4 (shell polish):**

- The profile script with a stub `kubectl` (which rewrites the first
  KUBECONFIG file on `set-context`, as kubectl does for a context defined
  there), in a session pod's and a single pod's environment: the tab's file
  and `KUBECONFIG` order, a dead tab's file removed at start and the tab's
  own at exit, `kns` show/change/unknown namespace (warning), the prompt
  reading the tab's file, red prompt and cluster-admin banner for an admin
  role and cyan with the app-namespaces line otherwise, `k9s` started in the
  tab's namespace with a later `-n` kept.
- `entrypoint.sh`: the title with and without a role.

Not yet run on the cluster. Can't be tested here: kubectl's own write-back
to the tab's file (the stub stands in for it), helm and k9s reading the
merged KUBECONFIG.

**Allowed groups:**

- The front's new tests, through the whole login with the fake IdP and
  `OIDC_ALLOWED_GROUPS=" devops , /project-x-dev,,kube-term-app-dev "`:
  admitted by any listed group, with or without full paths on either side and
  with a single-string `groups` claim, and the `login` line names the group
  that admitted the user; refused (403, `login_denied` with the allowed list,
  a page listing the groups) for other groups, a group differing only in case,
  near-misses (`project-x-devs`, `dev`) and no `groups` claim.
- Parsing: spaces, slashes and empty entries dropped, inner spaces kept; an
  empty or separators-only list refused in OIDC mode; not needed in basic
  mode; `OIDC_REQUIRED_GROUP` refused.
- Mutation check: comparing case-insensitively makes a test fail.

**k9s:**

- `tools.d/40-k9s.sh` run here against the real downloads (only its last
  line, which runs `k9s version`, left out; the image build runs it): v0.60.0
  resolved from the tags, the tarball verified against `checksums.sha256`, the
  binary extracted, and the 44 skins plus `LICENSE` installed from the same
  tag. A pinned minor (`0.50`) resolves to `v0.50.18`.
- `k9s-config.yaml` against k9s v0.60.0's own config schema; `one-light`
  exists in the skins.
- The profile's k9s part with a fake `HOME`: the first login copies the config
  and all skins, later logins leave them (and the user's edits) alone.
- How k9s v0.60.0 finds skins (its source): only in its config directory's
  `skins/`, and `K9S_SKIN` takes precedence over the config.
- The overlays (emulated, as before) with the new resource settings.

Not yet run: k9s itself in the terminal.

**Terminal appearance:**

- `entrypoint.sh` against a stub `ttyd` that prints its arguments: the
  default file becomes one `--client-option` per line, with the value intact
  (spaces, commas, the theme JSON); comments, blank lines, CRLF line endings
  and a missing final newline are handled; a missing file gives ttyd's
  defaults. Refused, each with its line number: an unknown key, a misspelled
  key, a line without `=` or without a value, `=` inside a value, a theme that
  isn't a JSON object.
- How ttyd will read each default value, with the same json-c function ttyd
  uses (`json_tokener_parse`): numbers and booleans as JSON, font and style
  names as strings, the theme as an object; a font name starting with a digit
  is misread unless quoted, hence the note in the file.
- The theme's colors: each text color's contrast on white computed (WCAG),
  all at least 4.5:1.
- The overlays, emulated as before plus the ConfigMap generator: one
  ConfigMap in `kube-term`, its hashed name referenced by the Deployment's
  volume, mounted where `entrypoint.sh` reads it; validated against the
  Kubernetes 1.34 schema.

Not yet run: in a browser.

**Debug logging:**

- The front's new tests: at `debug`, a whole login and terminal produce each
  debug event, with the reason for a missing session and the username and
  groups from the token; the log contains none of the code, `state`, `nonce`,
  ID token (whole or any part), login or session cookie, or client secret;
  paths are logged without queries and `/healthz` isn't logged; a WebSocket
  still upgrades and echoes through the request logger and is logged as 101.
  At the default level, no debug lines. Invalid levels are refused at startup.
- Mutation checks: logging the query, or the nonce, each makes a test fail.

**The TLS modes version:**

- All six overlays, rendered by emulating kustomize (resources, components,
  strategic merge patches, image rewrite; I couldn't run kustomize here),
  checked against the Kubernetes 1.34 and Gateway API v1.7.0 schemas. For each:
  every route's `sectionName` exists in the matching `gateway-<tls>.yaml`; with
  TLS, the issuer's port is an HTTPS listener exempt from client certificates,
  and the CA volume and `OIDC_CA_FILE` are present; without TLS, neither is.
- The istio add-on's three Gateways against the Gateway API v1.7.0 schema with
  unknown fields rejected; its `install` against stub `kubectl`/`helm`/`xec`
  in each mode (which objects and files it creates; an invalid `tls` value
  stops it).
- Istio 1.30.9's source: `spec.tls.frontend` with a ConfigMap CA becomes
  `MUTUAL` on the ports it covers, and a `perPort` entry without `validation`
  leaves that port without client certificates.
- `gen-client-cert` against `openssl s_server` requiring client certificates
  from the CA: no certificate, the server certificate used as a client
  certificate, and a certificate from another CA are refused; the PEM files
  and the `.p12` (password `dtk`) are accepted. A second run changes nothing.
- mock-oauth2-server 7.0.2's source: with Host `dtk.io:8443` and
  `X-Forwarded-Proto: https`, the issuer is `https://dtk.io:8443/...`.
- The `kustomize-deploy` task's condition for `trust-ca` (Go template, all six
  combinations).

Not yet run: any of it on the cluster, in particular Istio's handling of
`spec.tls.frontend` and Firefox's client certificate prompt.

**The TLS version:**

- The front's new tests: the whole login against a fake IdP served over HTTPS
  by a private CA, with `OIDC_CA_FILE` naming it; the same issuer refused
  without the CA and with an unrelated CA; a missing or non-PEM CA file
  refused at startup. Mutation checks: skipping certificate verification, or
  not using the CA file, each makes a test fail.
- The istio add-on's `gen-certs`: CA and server certificate extensions
  (CA:TRUE with pathlen 0; leaf CA:FALSE, serverAuth, SANs); `curl` and the
  front's own HTTP client against `openssl s_server` with that certificate
  accept `dtk.io`, `kube-term.dtk.io` and the controller name, and refuse
  another name, no CA, and an old CA; a second run changes nothing; a changed
  SAN list or a new CA reissues the certificate. The add-on's `install`
  against stub `kubectl`/`helm`/`xec`.
- mock-oauth2-server 7.0.2's source: with `X-Forwarded-Proto: https` and a
  Host without a port it advertises `https://dtk.io/...` (port 443).
- The kustomize result (emulated patch) against the Kubernetes 1.34 schema;
  both HTTPRoutes and the mock's route against the Gateway API v1.7.0 schema.

Not yet run: any of it on the cluster (Istio's handling of the certificate
and the redirect, the login over https).

**The OIDC version:**

- `kube-term-front`'s Go tests (`front/front_test.go`), against a fake IdP with
  discovery, JWKS and a token endpoint that checks the code, PKCE verifier,
  redirect URI and client secret:
  - the whole login flow; proxying with the user header; client-supplied user
    header, `Authorization` and `Cookie` not passed to ttyd; Host preserved;
  - 14 rejections: no/other group, wrong `aud`, wrong `azp`, wrong `iss`,
    expired, no `exp`, future `iat`, wrong nonce, `alg: none`, HS256, tampered
    payload, unknown key, username with a newline;
  - 6 acceptances: ES256, Keycloak-style `/group`, group as a string, `sub`
    fallback, `aud` as a list without `azp`, fractional `exp`;
  - key rotation (JWKS refetched); missing login cookie, forged `state`, and an
    IdP error page (not reflected unescaped); forged, foreign-key, expired and
    swapped cookies; WebSocket proxying, and the terminal closed when the
    session ends; cross-origin WebSockets refused; basic mode; configuration
    validation and an issuer mismatch at discovery.
- Mutation checks: disabling the signature check, the nonce, `state` or
  audience checks, setting no user header, forwarding the cookie, not
  preserving Host, or letting terminals outlive the session each makes a test
  fail.
- The built binary in front of the real ttyd 1.7.7 (`--interface lo
  --auth-header`): a WebSocket shell with a heredoc through the front, with
  `TTYD_USER` set from the front's header; ttyd bound to 127.0.0.1 only and
  answering 407 without the header; a foreign Origin refused with 403.
- The kustomize result (emulated: resources, both components, the env patch
  and image rewrite) against the Kubernetes 1.30 schemas; route, Service, port
  and base path consistent; no OIDC settings or secrets in the terminal
  container; both containers meet Pod Security `restricted`.

Not yet run: the image build (Go stage), and the login against the real
mock-oauth2-server on the cluster.

**Earlier:**

I couldn't build the image or reach a cluster here (no Docker daemon; the
sandbox blocks `dl.k8s.io`, `get.helm.sh` and Docker Hub). Checked:

- Every manifest, and the two objects `appns` creates, against the Kubernetes
  1.30 and 1.36 schemas (strict mode).
- The admission policy's CEL expressions, evaluated with a CEL interpreter
  against 14 sample requests: allowed and denied cases for each rule, plus
  requests from other identities, which the policy must ignore.
- `appns`, the shell profile (kubeconfig generation, banner, `kns`) and
  `verify-role.sh` against a stub `kubectl`. `verify-role.sh` passed all 50
  checks against a simulated correct cluster, and reported 29 failures (exit
  code 1) against a simulated cluster with RBAC wide open and no admission
  policy.
- From increment 1 earlier: tool version lookup, the ttyd download and install,
  and ttyd's basic auth, origin check and heredoc over WebSocket.
- The HTTPRoute against the Gateway API v1.7.0 CRD schema (unknown fields
  rejected), and that its path, Service and port match the Deployment.
- ttyd 1.7.7 under `--base-path /terminal`: `/terminal/` serves the page,
  `/terminal` redirects there, `/` is 404, no credentials get 401, and a
  WebSocket shell works with gateway-style Host/Origin headers (host name with
  and without a port) and through port-forward; a foreign Origin is refused.
- In the NGINX Gateway Fabric v2.8.1 source: it forwards the original Host
  header and adds WebSocket upgrade headers on every HTTP route. (The route
  now targets the istio add-on's Gateway; Envoy does both by default.)

Run on desktop-kubernetes since: everything above, including the route
through nginx-gateway-fabric. Not yet run: the route through the istio
add-on's Gateway.

## Design goal: two install modes

When the project is finished, kube-term should install in either of two modes:

| Mode | Shape | Identity |
|---|---|---|
| **Single pod** (this increment's design) | One chart, one pod; all users share the pod and its ServiceAccount | One role for everyone |
| **Per-session** (the Rancher-inspired design) | A front component holds the only privileged credential and starts one pod per login session | Each session impersonates exactly its OIDC user and groups |

Both modes share the role definitions and the admission policies: the
app-dev role is bound to kube-term's ServiceAccount (single-pod) and to the
group `kube-term:kube-term-app-dev` (per-session), and the policies match
either.

Status: per-session mode is being built in steps. Step 1 (session pods, their
lifecycle and the proxying, see "Per-session mode"), step 2 (roles in the
URL), step 3 (impersonation) and step 4 (shell polish) are done; hardening
and docs follow.

### Toward the Helm chart

The kustomize overlays are a stand-in for the chart's values, and keep the
same choices separate so they map one to one:

| Choice | Now (dtk) | Chart value (planned) |
|---|---|---|
| Login | `basic-*` / `oidc-*` overlays | `auth.type: basic \| oidc`, `auth.oidc.*` (issuer, client, claims, `allowedGroups` list → `OIDC_ALLOWED_GROUPS` via `join ","`) |
| Gateway TLS | `*-none` / `*-1way` / `*-mtls` overlays | `gateway.tls: none \| 1way \| mtls`, aligned by DevOps with the Gateway |
| Gateway | `istio-ingress/dtk-gateway`, listeners `http`/`https` | `gateway.parentRef` (name, namespace, sectionName), `gateway.hostnames` |
| Issuer CA | `kube-term-ca` copied by `task trust-ca` | `auth.oidc.caBundle` or an existing ConfigMap name (the corp CA on the site) |
| App namespaces | hard-coded `appdev1`, `appdev2` | `appNamespaces` |
| Install mode | `MODE=single` / `MODE=per-session` | `mode: single \| per-session` |
| Roles' impersonation | group list in `components/per-session/rbac.yaml`, kept in step with `OIDC_ALLOWED_GROUPS` by hand | generated from `auth.oidc.allowedGroups` (and the basic role) |
| Role rights | app-dev in base; `components/dtk-roles` for devops | `roles:` map of role → ClusterRole bindings (optional; DevOps may bind groups themselves) |

On the site, DevOps installs both the Gateway and kube-term, so they set the
gateway TLS mode in both places. kube-term only needs it to pick the listener,
the redirect, and the scheme of its own URLs.

## Known limitations (on purpose, fixed in later increments)

| Limitation | Why it matters | Fixed by |
|---|---|---|
| Everyone acts as one ServiceAccount (single-pod mode) | The Kubernetes audit log shows kube-term, not the person (the front's log records who logged in) | Per-session mode: impersonation, the person in the audit log's user extra |
| Shared `$HOME`, lost on restart | Users see each other's files | Per-session pods |
| Shared listener | Other namespaces' routes can take precedence and receive codes and cookies | A dedicated listener or Gateway admitting only kube-term's namespace (a DevOps choice; the chart's gateway values) |
| Gateway to pod is plain HTTP | Inside the cluster network only; may not meet a re-encryption policy | Later, if required: mesh mTLS or TLS in the front |
| Logout doesn't end the IdP session or close open terminals | With an IdP session, logging in again may be silent | Possible later: IdP logout (`end_session_endpoint`) |
| App namespaces hard-coded | Changing them means editing three files | Chart values |
