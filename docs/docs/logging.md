# Logging and troubleshooting

The front logs JSON lines to stdout. To view them:

```sh
kubectl -n kube-term logs deploy/kube-term -c front
```

## What is logged

| `event` | When |
|---|---|
| `login` | Successful login: `user`, `groups`, `allowed_by` (the allowed group that admitted the user), `session_expires` |
| `login_denied` | `reason`: `not_in_group`, `invalid_id_token`, `state_mismatch`, `token_exchange`, `idp_error` |
| `terminal_session` | A terminal closed: `user`, `started`, `duration`, `ended` (`closed` by the browser, `idle`, or `session_expired`); per-session mode: also `role`, `pod` |
| `terminal_refused` | A WebSocket refused: `cross_origin` or upstream error |
| `logout` | `user` |
| `idp_error` | OIDC: the IdP's discovery document couldn't be fetched when a login started (`error`); the user sees "Identity provider unavailable" |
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

## Debug logging

The log level is determined by `logLevel` in values (`debug`, `info`, `warn`,
`error`; default `info`) which flows to environment variable `KUBE_TERM_LOG_LEVEL`
in the Front container.

Patching without re-install:

```sh
kubectl -n kube-term set env deploy/kube-term -c front KUBE_TERM_LOG_LEVEL=debug
kubectl -n kube-term logs deploy/kube-term -c front -f
```

Changing the environment restarts the pod, which ends everyone's sessions (the
cookie key is per process), and the next `helm upgrade` sets the level back to the
chart's `logLevel`. To keep it, set `logLevel: debug` in the values instead.

At `debug` the front adds:

| `event` | What |
|---|---|
| `http_request` | Every request when it ends: `method`, `path` (never the query), `status` (101 for terminals), `duration_ms`, `websocket`, `client`. Not `/healthz`. |
| `no_session` | Why a request had no session: no cookie, invalid cookie (e.g. signed before the front restarted), expired |
| `login_start` | The redirect to the IdP: authorization endpoint, `client_id`, `redirect_uri`, `scopes` |
| `oidc_discovery` | The issuer's endpoints, when the discovery document is fetched |
| `oidc_jwks` | Signing keys fetched: count, and whether it was a refresh for an unknown key |
| `oidc_token` | The code was exchanged; token endpoint and client authentication method |
| `no_session_pod` | Per-session mode: a request other than the page itself (ttyd's assets, the WebSocket) came with no ready session pod; answered 503 (`user`, `role`, `path`) |
| `oidc_claims` | Before any checks: the ID token's claim names, `iss`, `sub`, `aud`, `azp`, `exp`, and the username and groups claims as received. Shows at once a missing `groups` claim or a wrong audience. |

At any level, logging always excludes: the authorization code, `state`, `nonce`,
tokens, cookies and the client secret.

## Troubleshooting

Common issues and possible causes:

| Issue | Possible cause(s) |
|-|-|
| 404 from the Gateway (nothing in the front's log, even at `debug`) | The HTTPRoute isn't attached: `httpRoute.parentRef` names the wrong Gateway, namespace or listener (`sectionName`), the listener's `allowedRoutes` doesn't admit the kube-term namespace, or `httpRoute.hostname` doesn't match. Check `kubectl -n kube-term get httproute kube-term -o yaml`: `status.parents[].conditions` says whether the Gateway accepted it |
| OIDC Login fails | IdP issuer mismatch, audience, groups claim missing, CA didn't validate IdP certs |
| Not authorized | Groups incorrectly mapped from the IdP; a URL naming a role that isn't one of the user's (`role_denied`) |
| Too many terminals | A session-pod cap: `perSession.maxPodsPerUser` or `perSession.maxPods` (`session_refused`) |
| Session pod doesn't start | Image pull error, quota, scheduling, available nodes, taints |
| kubectl "forbidden" in a session | Role bindings, attempt to impersonate |
| kubectl just hangs | NetworkPolicy, DNS resolution |
| Terminal closes | Idle timeout; OIDC login session end (`sessionMax`); with basic auth in per-session mode, the session pod's `activeDeadlineSeconds` (`sessionMax` plus a minute after it started) |
| Front not ready | Network policy with a mesh |
