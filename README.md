# kube-term: increment 1

A browser terminal running in a pod, with `kubectl` and `helm`, for app teams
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

How it's built (`deploy/10-rbac.yaml`):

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
  set of ValidatingAdmissionPolicies (`deploy/40-admission-policy.yaml`, one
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
`deploy/10-rbac.yaml`, `deploy/40-admission-policy.yaml`,
`deploy/20-deployment.yaml` (`KUBE_TERM_NAMESPACES`).

### Prerequisites (DevOps, outside this repo)

- **Kubernetes 1.30+** (ValidatingAdmissionPolicy v1).
- **IMDSv2 with a hop limit of 1 on every node.** Otherwise any pod, the
  terminal included, can get the node's IAM credentials and act as the node.
  On EKS with the VPC CNI and network policy enforcement, also enable the
  optional `components/eks-no-imds` in `deploy/kustomization.yaml`, which blocks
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

**OIDC** (default, via `deploy/components/oidc-mock`): the authorization code
flow with PKCE, `state` and `nonce`. The front verifies the ID token itself:
signature (RS256/384/512 or ES256/384 from the issuer's JWKS; `none` and HMAC
are refused), `iss`, `aud`/`azp`, `exp`/`iat`/`nbf` and `nonce`. It then
requires membership in `OIDC_REQUIRED_GROUP`. On success it sets an HttpOnly,
SameSite=Lax session cookie signed with a per-process key, valid for
`KUBE_TERM_SESSION_MAX`. **Open terminals are closed when the session ends**,
and restarting the pod ends all sessions. The front also refuses WebSocket
handshakes from other origins.

**Single-pod mode: OIDC decides who may open a terminal, not what they can
do.** Everyone still acts as kube-term's ServiceAccount (the app-dev role).
The front logs who logged in and who opened which terminal, which gives partial
attribution; per-user impersonation comes with the per-session mode (see "Design
goal" below).

**Basic auth** (without the `oidc-mock` component): `KUBE_TERM_AUTH=basic`, with
the `user:password` from Secret `kube-term-auth` (`task admin-creds`). Useful
with port-forward when there's no IdP.

### Front configuration (environment of the `front` container)

| Variable | Default | |
|---|---|---|
| `KUBE_TERM_AUTH` | `oidc` (Deployment sets `basic`; `oidc-mock` sets `oidc`) | `oidc` or `basic` |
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
| `OIDC_REQUIRED_GROUP` | | Required. A leading `/` (Keycloak's full group path) is ignored |
| `OIDC_CA_FILE` | | PEM file of extra CAs to trust, on top of the system's, when calling the issuer (a private CA). Read at startup |

Endpoints: `<base>/oauth2/login`, `<base>/oauth2/callback`,
`<base>/oauth2/logout` (ends the kube-term session; terminals already open stay
open until the session's end), and `/healthz` (probes; not routed by the
Gateway).

### Audit log

The front logs JSON lines to stdout (`kubectl -n kube-term logs deploy/kube-term -c front`):

| `event` | When |
|---|---|
| `login` | Successful login: `user`, `groups`, `session_expires` |
| `login_denied` | `reason`: `not_in_group`, `invalid_id_token`, `state_mismatch`, `token_exchange`, `idp_error` |
| `terminal_session` | A terminal closed: `user`, `started`, `duration` |
| `terminal_refused` | A WebSocket refused: `cross_origin` or upstream error |
| `logout` | `user` |

## Layout

```
Taskfile.yml                    build, export, deploy, credential and verify tasks (`task` lists them)
Dockerfile                      two stages: download tools, then a small Alpine runtime
tools.d/
  _common.bash                  helpers: arch detection, version lookup, sha256 check
  10-kubectl.sh                 one script per tool, run in number order
  20-helm.sh
  30-ttyd.sh
front/                          kube-term-front (Go, standard library only) and its tests
entrypoint.sh                   starts ttyd (loopback only, --auth-header)
bin/appns                       create/delete the app namespaces
rootfs/etc/profile.d/kube-term.sh   kubeconfig, completion, `k`/`kns`, prompt, banner
deploy/                         kustomize directory
  kustomization.yaml            resource list + image name/tag
  00-namespace.yaml             kube-term namespace (Pod Security: restricted)
  10-rbac.yaml                  ServiceAccount + the app-dev role
  20-deployment.yaml
  30-service.yaml
  40-admission-policy.yaml      constraints on the app-dev role only
  components/dtk-gateway/       HTTPRoute on desktop-kubernetes' Gateway (on by default)
  components/oidc-mock/         OIDC login via the mock-oauth2-server add-on (on by default)
  components/eks-no-imds/       optional (EKS): no instance metadata from the terminal
test/verify-role.sh             checks every expected allow/deny (task verify-role)
```

### How tools are installed

Like `devbox-alma10/tools.d`, each tool is a self-contained numbered script, and
adding a tool means adding a script. Two differences, both to keep the image small:

- **Versions are looked up with `git ls-remote --tags`**, as in the devbox, so
  there are no GitHub API calls and no API rate limit.
- **Official release binaries are downloaded and sha256-verified** instead of
  built from source. kubectl comes from `dl.k8s.io`, helm from `get.helm.sh`,
  and ttyd from its GitHub release (a plain download URL, not the API).

Everything happens in the first build stage, so `git`, `curl` and the downloads
never reach the final image.

Version build args (empty = newest stable):

| Arg | Example | Meaning |
|---|---|---|
| `KUBECTL_VERSION` | `1.35` | newest 1.35.x |
| `HELM_VERSION` | `4.3.2` | exactly that version |
| `TTYD_VERSION` | `1.7.7` | (ttyd tags have no `v`) |
| `ALPINE_VERSION` | `3.24` | base image tag |

**Pin `KUBECTL_VERSION` to your cluster's minor version.** kubectl is supported
within one minor version of the API server. Docker caches the tools layer, so
with nothing pinned a rebuild won't pick up new releases until you change an
arg or build with `--no-cache`.

Alpine is the smallest base with a package manager; `jq`, `yq`, an editor and
the like are each one `apk add` away. For a RHEL-family base, swap both `FROM`
lines for `ubi9/ubi-minimal` or `almalinux:10-minimal` and use `microdnf install`.

## Build

```sh
task                              # list tasks
task vartest                      # show the image tag and tool versions it will use
task image KUBECTL_VERSION=1.35   # build ghcr.io/aceeric/kube-term:latest (not pushed)
task image-export                 # save it into /var/lib/ociregistry/preload/ (sudo)
```

If you change `REGISTRY`, `ORG` or `TAG`, change `images:` in
`deploy/kustomization.yaml` to match.

## Development loop

```sh
task unzip-increment -- kube-term-increment-1.tar.gz   # unpack a new increment over this directory
task image KUBECTL_VERSION=1.35
task image-export
task kustomize-deploy                                   # apply deploy/, then trust-ca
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
doesn't delete objects that disappeared from `deploy/`, so remove it once:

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

```sh
task kustomize-deploy             # = kubectl kustomize deploy | kubectl apply -f -
kubectl -n kube-term rollout status deploy/kube-term
task verify-role                  # with your admin kubeconfig
```

With the `oidc-mock` component (the default), log in through
mock-oauth2-server; see "Test". In basic mode, `task admin-creds` creates Secret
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

**Through the Gateway.** The `dtk-gateway` component attaches an HTTPRoute to
desktop-kubernetes' Gateway from the istio add-on (`istio-ingress/dtk-gateway`,
listener `https`), for path `/terminal` on any host name. The gateway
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

Still on the nginx-gateway-fabric add-on? Change `namespace` in
`deploy/components/dtk-gateway/httproute.yaml` to `nginx-gateway`.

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

For another cluster, copy `deploy/components/dtk-gateway`, point `parentRefs`
at that cluster's Gateway, and add `hostnames`.

**About the shared listener.** `dtk-gateway`'s listeners accept routes
from every namespace, including `appdev1`/`appdev2`. app-dev could attach its
own HTTPRoute with a more specific path (e.g. `/terminal/ws`) or an exact host
name, which would take precedence and receive kube-term's traffic: the OIDC callback
(with its one-time code) and session cookies. With per-user logins this now
matters, and TLS doesn't change it: the gateway decrypts before it picks a
route. The fix is a dedicated listener with its own host name (e.g.
`kube-term.dtk.io`, already covered by the certificate) whose `allowedRoutes`
admits only the kube-term namespace (a Gateway change, owned by DevOps);
planned with the mTLS increment, which needs its own listener anyway.

## Test

Browse to `https://dtk.io/terminal/`. You're sent to mock-oauth2-server's login
page:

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

`kns appdev2` switches the default namespace for kubectl and helm; the prompt
shows the current one. The earlier jailbreak script now fails at its first line
(`create ns jailbreak`).

## What was tested before delivery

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

Choices made in the single-pod increments should keep the per-session mode
possible, so both modes can share the role definitions and the admission
policies. One change is known to be needed for that: today the app-dev role's
bindings and the admission policies' match conditions name kube-term's
ServiceAccount. The per-session mode will need both to target a group (e.g.
`kube-term:app-dev`) that sessions impersonate instead.

## Known limitations (on purpose, fixed in later increments)

| Limitation | Why it matters | Fixed by |
|---|---|---|
| Everyone acts as one ServiceAccount | The Kubernetes audit log shows kube-term, not the person (the front's log records who logged in) | Per-session mode: per-user impersonation |
| Shared `$HOME`, lost on restart | Users see each other's files | Per-session pods |
| Shared listener | Other namespaces' routes can take precedence and receive codes and cookies | mTLS increment: dedicated listener |
| Gateway to pod is plain HTTP | Inside the cluster network only; may not meet a re-encryption policy | Later, if required: mesh mTLS or TLS in the front |
| Logout doesn't end the IdP session or close open terminals | With an IdP session, logging in again may be silent | Possible later: IdP logout (`end_session_endpoint`) |
| App namespaces hard-coded | Changing them means editing three files | Chart values |
