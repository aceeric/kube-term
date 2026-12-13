# Notes

You are safe to replace any both "aea" with "therealm" - those were indeed missed. I can confirm:

1. User name (Joseph Smith) and corporate ID (jsmith in `preferred_username`)
   are extracted from the PKI cert presented by the browser to Keycloak
2. The relevant part of the CN is "Smith Joseph jsmith"
3. In the decoded JWT token - this is the actionable group to decision on for
   kube-term:
   ```
   "groups": [
     "devops"
   ]
   ```

# Claude

What it settles for kube-term's settings:

OIDC_ISSUER_URL:
  value: https://keycloak.myco.org/auth/realms/THEREALM
  notes: Must match exactly, including the /auth prefix

OIDC_USERNAME_CLAIM  ::   
  value: preferred_username (the default)
  notes: Gives jsmith, the corp ID from the certificate. That's what the banner and the front's logs will show

OIDC_GROUPS_CLAIM :    
  value: groups (the default)
  notes: 
OIDC_REQUIRED_GROUP:
  value: devops for a first test; the app teams' groups later
  notes: Groups arrive without a leading / (the mapper's "full path" setting is off). kube-term accepts both forms

OIDC_SCOPES:
  value: openid profile (the default)
  notes: Your script asked for a groups scope, but the returned scope is openid profile email. Keycloak ignored
         it, so the groups come from a mapper on the client, not from a scope

PKCE (S256), state, nonce:
  value: Keycloak accepted all three
  notes:kube-term sends all three

Still open:

1. Are the groups in the ID token?

   The script decoded only the access token, but kube-term checks the ID token.
   Keycloak's group mapper has a separate "Add to ID token" switch. If it's off
   for the kube-term client, every login fails with "not in group". To check, add
   this to the script after ACCESS_TOKEN=... and decode it with the same Python
   block:
   ```sh
   ID_TOKEN="$(jq -er '.id_token' "$TOKEN_JSON")"
   ```
   If groups is there, and aud is the client ID, kube-term is fine. With the debug
   logging from earlier, kube-term's oidc_claims line will show this on the first
   real login too.

2. Does the server-to-server call need your certificate?

   The script sent --cert/--key on every call, including discovery and the token
   exchange. kube-term's pod has no client certificate. Run these two checks
   without CURL_CERT_ARGS, ideally from a pod in the cluster:
   ```sh
   curl -fsS https://keycloak.myco.org/auth/realms/THEREALM/.well-known/openid-configuration
   ```

   and the token exchange (this needs a fresh code, so in the script just drop
   "${CURL_CERT_ARGS[@]}" from the token curl). If both work, the back channel
   is fine as designed. If Keycloak's ingress refuses them, the front needs a
   client-certificate option. That's the 8443 discussion from earlier.

3. "Testing the secured application"

    Doesn't prove the token was checked. Argo CD returned its static index.html
    with a 200, and that page loads without authentication. The token worked for
    the exchange; the 200 says nothing about Argo CD accepting it. This doesn't
    affect kube-term.

4. Session lifetime.

   Keycloak's access token lasts 5 minutes and its refresh token 30 minutes,
   which suggests a 30-minute idle timeout for the Keycloak login session.
   kube-term's own session defaults to 8 hours, set by KUBE_TERM_SESSION_MAX,
   and doesn't end when the Keycloak session does. If site policy expects
   terminals to end with the login session, shorten it to the policy value.

5. The kube-term client registration, modeled on the argocd-mycluster client:

   - confidential, with the redirect URI https://<kube-term-host>/terminal/oauth2/callback;
   - the same group mapper, with "Add to ID token" on.

   The Argo CD exchange sent the secret in the form body. kube-term sends it in
   an HTTP Basic header. Keycloak's default client authentication accepts both.

Settling 1 and 2 is the last of the open OIDC questions; both are one quick
script run. If both pass, kube-term needs only these settings for the site, no
code changes.

# Argo

Argo CD's configuration may answer both open questions, because argocd-server
talks to Keycloak the same way kube-term's front will: from a pod in the
cluster, server to server, after the browser login.

Things to look for in the values (usually under configs.cm, key oidc.config,
plus configs.rbac):

- No client certificate in the OIDC config. Argo CD's OIDC settings have no
  client-certificate option at all. So if Argo CD logins work on that cluster,
  Keycloak's discovery and token endpoints accept calls without one, and open
  item 2 is settled. Also check that there's no sidecar or Istio egress rule
  adding a certificate, or proxy settings (HTTPS_PROXY) on the server; any of
  those would change the picture.

- rootCA. If it's set, that's the corp CA kube-term's front will need in
  OIDC_CA_FILE, and you can take it straight from there.

- requestedIDTokenClaims (for example groups: {essential: true}) and
  requestedScopes. Argo CD reads groups from the ID token. So if its RBAC grants
  access by group (g, devops, role:... in policy.csv) and that works, the group
  mapper puts groups into the ID token, at least for Argo CD's client. Item 1 is
  then likely fine, as long as kube-term's client gets the same mapper. One
  caveat: if enableUserInfoGroups: true is set, Argo CD fetches groups from the
  userinfo endpoint instead, and that proves nothing about the ID token.

- issuer, and clientSecret. The issuer should be the same string kube-term will
  use. For the secret, note how the chart references it (usually
  $oidc.keycloak.clientSecret from a Secret), as a pattern for kube-term's
  chart.

If the values show no certificate and groups-based RBAC that works, the Keycloak
side needs nothing new beyond registering kube-term's client with the same
mapper

# Tue Dec 10

I've confirmed these site settings as they relate to Keycloak and Argo

1. The id_token tokan has (among other fields):
```json
{
  "groups" [
    "devops"
  ]
  "preferred_username": "jsmith"
  "aud": "the keycloak client id"
  "name": "Joe Smith"
  "iss": "keycloak.myco.org/auth/realms/THEREALM"
}
```
2. Client cert is not required on https://keycloak.myco.org/auth/realms/THEREALM/.well-known/openid-configuration
3. Client cert is not required for token exchange
4. Argo oidc configuration:
   - no client ca
   - does have rootCA
   - configs.rbac.policy.csv (example):
     ```
     g, devops, role:admin
     g, project-x-dev, role: admin
     ```
   - client secret from k8s secret

