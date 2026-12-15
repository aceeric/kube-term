# Authentication

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Overview: the front authenticates every request; ttyd is never reachable without it
- OIDC
  - Authorization code flow with PKCE, `state`, `nonce`
  - ID token verification: signature algorithms, `iss`, `aud`/`azp`, time claims, `nonce`
  - Claims used: username claim (fallback to `sub`), groups claim (list or string)
  - Allowed groups: membership in any one admits; leading `/` (Keycloak full paths) ignored; case-sensitive
  - Groups as roles (per-session) vs groups as an allow list (single pod)
  - The session cookie: HttpOnly, SameSite=Lax, Secure with https, signed per process, lasts `sessionMax`
  - Logout: ends the kube-term login only, not the IdP's; open terminals stay until the session's end
  - The IdP's CA (`auth.oidc.tls.ca`); calls go from the front, inside the cluster
  - Client secret: inline or `existingSecret`; public clients
  - Keycloak specifics: groups mapper in the ID token, full group path, `preferred_username`; site notes (client certificate login at Keycloak, not kube-term)
  - Origin check on WebSockets
- Basic auth
  - When to use it (no IdP, port-forward, break-glass)
  - Users and passwords in values; generating them in install tooling; where they're stored
  - Each user's role (per-session: own group `kube-term:user-<name>`)
  - Changing a password (values + upgrade; the front restarts)
  - TLS at the Gateway (passwords on every request)
- What the front logs for logins and refusals (pointer to Logging)

## Material from the old README

### Login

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
