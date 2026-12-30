# Authentication

All requests come in through the _front_ pod and are authenticated there.
Authenticated requests are proxied to ttyd:

- **Single-pod mode:** ttyd runs in the same pod and listens on the pod's loopback
  interface only, so nothing outside the pod can reach it. It accepts a request
  only if it carries the `X-Kube-Term-User` header (ttyd `--auth-header`). The
  front sets that header after authenticating the user and removes any copy a
  client sends.
- **Per-session mode:** ttyd runs in the user's session pod and listens on the pod
  network. It requires a random per-pod credential (HTTP basic auth) that only the
  front holds, and a NetworkPolicy admits only the front's pod to its port.

Login secrets are given to the front container only; terminal users can't read
them.

Kube-term supports two authentication methods:

## OIDC

Kube-term implements the OIDC authorization code flow with PKCE, `state`, &
`nonce`. It performs ID token verification, checking signature algorithms, `iss`,
`aud` / `azp`, time claims & `nonce`.

The claims used are: username claim (fallback to `sub`), and groups claim (list or
string). The helm values list the allowed groups, and must find one of the groups
claims. A single leading slash is ignored on either side (`/team-a` matches
`team-a`); otherwise names must match exactly, including case. Incoming groups are
mapped to a Kube-term _role_ which is a collection of Kubernetes RBAC. Session is
managed with a session cookie: HttpOnly, SameSite=Lax, Secure with https, signed
per process, lasting `sessionMax` in values.

Logging out ends the kube-term login only. Open terminals stay until the session's
end.

If the IdP's certificate isn't issued by a CA the image already trusts, give
kube-term that CA in `auth.oidc.tls.ca` for 1-way TLS from the front (inside the
cluster) to the IdP. It's optional: the CAs are trusted in addition to the image's
system CAs. The client secret can be inline in values or in an `existingSecret`.

## Basic auth

Basic auth is intended to help users evaluate Kube-term with a simpler install
footprint, or in a port-forward. Users and passwords are in values, so it's best
to generate those with install tooling like Ansible or Terraform. Each user's role
is directly specified in the values. Changing a password requires changing values,
then helm upgrade, restarting the front.

Basic auth has no login session and no logout: the browser sends the password with
every request until it's closed. So `sessionMax` doesn't close basic-auth
terminals. Only the idle timeout does, and in per-session mode Kubernetes stops
each session pod `sessionMax` plus a minute after it starts
(`activeDeadlineSeconds`).

## TLS

TLS (1-way or mTLS) is implemented at the Gateway and is invisible to kube-term.

## Single Pod Mode

The login (OIDC or basic auth) decides who may open a terminal, not what they can
do. Everyone acts as kube-term's ServiceAccount, with the one role in
`auth.oidc.singlePod` (or `auth.basic.singlePod`). The front logs who opened which
terminal (and, with OIDC, who logged in), which gives partial attribution.

## Per-Session Mode

In per-session mode, each session acts as its role's group, impersonated by the
front, with the person's name in the Kubernetes audit log (see [Impersonation]).

[Impersonation]: security.md#impersonation
