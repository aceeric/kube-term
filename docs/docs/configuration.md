# Configuration reference

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Chart values: link to the generated values reference (helm-docs)
- The front's environment variables (what the chart sets, for reference and debugging)
  - Common: auth, base path, session length, idle timeout, log level, cookie
  - OIDC
  - Basic auth: users file (and the single-credential form)
  - Per-session: image, ServiceAccount, identity, API proxy, grace, timeouts, caps
- The files the chart mounts: users file, roles file, session pod options, client options, CA
- Endpoints: login, callback, logout, healthz
- Defaults and refusals at startup

## Material from the old README

#### Front configuration (environment of the `front` container)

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
