# Authentication

All requests come in through the _front_ pod and are authenticated. Authenticated
requests are proxied to ttyd in the same pod. ttyd listens on the pod's loopback
interface only, so nothing outside the pod can reach it, and it accepts a request
only if it carries the `X-Kube-Term-User` header (ttyd `--auth-header`). The front
sets that header after authenticating the user and removes any copy a client
sends. Login secrets are given to the front container only; terminal users can't
read them.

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

Kube-term can use an optional IdP's CA (`auth.oidc.tls.ca`) for 1-way TLS from the
front (inside the cluster) to the IdP. The client secret can be inline in values
or `existingSecret`. This is only needed if the IdP cert is not trusted at the OS
level.

## Basic auth

Basic auth is intended to help users evaluate Kube-term with a simpler install
footprint, or in a port-forward. Users and passwords are in values, so it's best
to generate those with install tooling like Ansible or Terraform. Each user's role
is directly specified in the values. Changing a password requires changing values,
then helm upgrade, restarting the front.

## TLS

TLS (1-way or mTLS) is implemented at the Gateway and is invisible to kube-term.

## Single Pod Mode

OIDC decides who may open a terminal, not what they can do. Everyone acts as
kube-term's ServiceAccount, with the one role in `auth.oidc.singlePod`. The front
logs who logged in and who opened which terminal, which gives partial attribution.

## Per-Session Mode

In per-session mode, each session acts as its role's group, impersonated by the
front, with the person's name in the Kubernetes audit log (see "Per-session
mode").
