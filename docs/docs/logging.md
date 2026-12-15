# Logging and troubleshooting

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- The front's JSON log: where to read it, event list with fields
- Audit use: logins, refusals, terminals, session pods, API proxy refusals
- The Kubernetes audit log for per-session actions (`impersonatedUser.extra["kube-term.io/user"]`)
- Debug logging: turning it on, what it adds, what is never logged
- Troubleshooting
  - Login fails (issuer mismatch, audience, groups claim missing, CA): reading `oidc_claims` and `login_denied`
  - "Not authorized" (groups), role refused, "Too many terminals", "kube-term is full"
  - Session pod doesn't start (image pull, quota, scheduling)
  - kubectl "forbidden" in a session (role bindings, `impersonation_check`)
  - kubectl hangs (NetworkPolicy, DNS)
  - Terminal closes (idle timeout, session end)
  - Front not ready (network policy with a mesh)

## Material from the old README

#### Audit log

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

#### Debug logging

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
