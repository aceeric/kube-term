# What was tested

Before each delivery, in the development sandbox (no cluster: the front's Go tests, schema validation, an emulated kustomize, stub commands), and then on desktop-kubernetes by the user where noted.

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

Then run on dtk by the user: two tabs in one role kept separate namespaces
through `kubectl config set-context --current --namespace` (kubectl writes
the tab's file), and helm and k9s followed each tab's namespace.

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

**Per-session mode, step 5 (hardening):**

- The front's new tests (`front/idle_test.go`):
  - the WebSocket input parser: typing (text and binary frames, masked or
    not, 7- and 16-bit lengths) counts; resizes, ttyd's auth message, pings,
    pongs, empty frames and a 64-bit-length frame not starting with input
    don't; the same over a stream of all of them fed whole and in 1-, 3- and
    7-byte pieces;
  - per-session: a terminal typed into every 100ms stays open past the
    400ms timeout; with only resizes and pongs it closes 300-400ms after the
    last keystroke, logs `"ended":"idle"`, and its pod is deleted;
  - single-pod mode closes an idle terminal too; an ordinary close logs
    `"ended":"closed"`;
  - caps: a person's second role past a per-person cap of 1 gets 429 "Too
    many terminals", a third person past a total of 2 gets 503 "kube-term is
    full", both logged as `session_refused`, no pod made; configuration
    defaults and refused values.
  - All the front's tests under the race detector.
- Mutation checks: counting every frame as input, or not applying the
  timeout, makes tests fail.
- The new NetworkPolicy, ResourceQuota and the changed `eks-no-imds` policy
  against the Kubernetes 1.34 schema; all twelve overlays (emulated
  kustomize) with the idle timeout set, and per-session ones with the front
  policy selecting the front on ports 8080 and 6443 only, and the quota above
  the cap plus two.

Not yet run on the cluster.

**The Helm chart:**

- No `helm` binary in the sandbox: the chart was rendered with a stand-in
  (Go's text/template with sprig, Helm's `include`/`tpl`/`required`/
  `toYaml`/`fromJson`, `missingkey=zero`), built from sprig's and
  sigs.k8s.io/yaml's sources. `task chart-test` runs the same checks with
  real `helm template`; `task chart-lint` runs `helm lint`. Neither has been
  run with real helm yet.
- `test/chart/test_chart.py`, seven cases (OIDC and basic, per-session and
  single pod, devops and external single-pod roles, no admission policies,
  and one with the extras: release name, namespace, base path, hostname,
  existing client secret, CA path with an extra volume, sidecar, init
  container, image without registry, metadata blocking, quota off, client
  options):
  - the values against `values.schema.json`; every object against the
    Kubernetes 1.34 schema; the Deployment and the front's session pod
    against Pod Security `restricted`;
  - per case: the impersonation list (exactly the roles' groups and
    `kube-term:session`), who each binding names, per-role delete rights
    with names, no binding for external roles, Services and policies
    selecting the front and not session pods (with the session pod's labels
    from the front itself), the route, the quota, NOTES;
  - the admission policies' CEL evaluated (celpy): a role creates and binds
    in its own namespaces only, needs the Pod Security label, and the
    policies don't apply to devops or anyone else;
  - the front container's rendered environment and files fed to the
    front's own loader (`TestChartConfig`): it accepts them, its roles and
    groups equal the impersonation list, each role's namespaces, users and
    their roles, API URL, and the session pod it would build (scheduling,
    resources, pull secrets, image).
- 34 refused values, each with the expected message: the chart's own
  checks (auth methods, issuer, external URL, groups, roles, namespaces,
  CA, secrets, route, theme, title, quota, single-pod role, users) and the
  schema's (unknown or removed keys, enums, durations, namespace names,
  conditional requirements).
- Mutation checks: dropping `allowPrivilegeEscalation`, building the
  impersonation list from something else, or a namespace policy that allows
  everything: each makes cases fail.
- Front: tests for the users file (single-pod and per-session: each user's
  own password, role, group and namespaces), the roles file and the session
  pod options (refused content, kube-term's labels winning), all with the
  rest of the front's tests and under the race detector.
- The profile's single-pod banner for appDev, devops (red, cluster-admin)
  and external, with a stub kubectl.
- The dtk example values render and pass the schema.

Not yet run on a cluster, nor with real helm.

**Close-out layout:**

- The front's tests from `image/cmd` (module
  `github.com/aceeric/kube-term/image/cmd`), with the race detector; the
  chart tests with the driver pointing at `image/cmd`: seven cases and 36
  refusals, including a CA that isn't PEM (chart and schema) and the
  removed `caPath` (schema).
- The dtk OIDC example renders without `caPath`; `mkdocs build --strict`
  succeeds.
- Not run: `docker build` of `image/` (no Docker daemon in the sandbox); the
  paths the Dockerfile copies were checked against the tree.

**appDev read catalog:**

- Chart tests (stand-in renderer with the schema applied first, as helm
  does): eight cases and 46 refusals.
  - Per-session: the static catalog role and its binding to the appDev group
    only; 13 rules, every one read verbs only, no `*` group, no core-group
    `*`, Secrets or subresources; Argo Rollouts active, Argo CD and Flux
    commented out; no extra role when `extraReadRules` is empty.
  - Single pod: the ServiceAccount as the subject; the catalog turned off;
    extra rules (with `resourceNames`) and their binding.
  - No appDev role (devops, external): no read roles at all.
  - Refused: verbs, a `*` group, core-group `*`, Secrets, `pods/exec`,
    `nodes/proxy`, empty resources, `nonResourceURLs`, a non-boolean
    `readCatalog`.
  - Mutation checks: loosening the core-group check, or a write verb in the
    static catalog, makes tests fail.
- Kyverno's API groups checked against its documentation; the other
  entries' groups and kinds are from the operators' APIs as known,
  unverified on a cluster (a wrong name is inert).
- The front's tests and the chart tests were run with Go 1.24 (the
  sandbox's toolchain; `go.mod` says 1.27): the front uses nothing newer.

Not yet run on a cluster.

**helm-unittest chart tests:**

- helm-unittest and kubeconform couldn't be run in the sandbox (no Docker,
  and Docker Hub, ghcr.io and helm.sh are unreachable). The suites were
  written to helm-unittest 1.2.0's documented syntax; every expected value
  is the stand-in renderer's output for the test's values, with the chart's
  version pinned to 9.9.9 as the suites pin it.
- The 30 refusals in `validate_test.yaml` were checked against the stand-in
  renderer (the chart's message) and `jsonschema` (where the schema refuses
  first, its path is in the pattern).
- Kubernetes 1.34.0 schemas and the CRDs-catalog's `httproute_v1.json`
  checked to exist.
- The front's tests still pass without `TestChartConfig` (Go 1.24, as
  before).

Not yet run: `task chart-test` and `task chart-kubeconform`.
