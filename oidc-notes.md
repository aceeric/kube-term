OIDC

Browser → Gateway → kube-term. The gateway terminates TLS, and also checks the client certificate if that Gateway uses mTLS. The front finds no session and sends the browser to its login endpoint. That endpoint stores state, nonce and the PKCE verifier in a short-lived cookie and redirects the browser to Keycloak.
The redirect is a browser redirect (a 302), not a call from kube-term to Keycloak. kube-term hasn't contacted Keycloak at this point.
Browser → Ingress → Keycloak. Yes, Keycloak must receive the client certificate. It arrives in one of two ways:
passthrough: Keycloak terminates TLS itself and reads the certificate from the handshake;
the ingress terminates TLS: it requests the certificate (the auth-tls-* annotations) and forwards it in a header, which Keycloak is configured to trust.

Keycloak maps the DN to a user and loads that user's groups. If the user already has a Keycloak session (from Rancher, say), there may be no certificate prompt at all.

Keycloak redirects the browser back to kube-term's callback with a one-time code and the state. No tokens are sent at this point.
Browser → Gateway → kube-term callback. Correct as you have it.
kube-term gets the token itself, server-to-server. The front checks state against its login cookie. Then the kube-term pod calls Keycloak's token endpoint directly with the code, its client secret and the PKCE verifier, and receives the ID token in the response. It verifies:
the signature, against Keycloak's published keys;
the issuer (iss), the audience (aud), the expiry and the nonce;
membership in the required group.

It then sets its own signed session cookie, which holds the username and an expiry, not the token. Later requests authenticate with that cookie. The front passes the username to ttyd in a header, inside the pod only.

Groups decide only who gets in, in single-pod mode. Everyone admitted acts as the one app-dev ServiceAccount. Mapping groups to different permissions comes with the per-session mode (impersonating the user and their groups).

Things to check on the site because of step 6. The kube-term pod must be able to reach Keycloak's URL directly:

Egress: DNS and the firewall must allow the cluster to reach that URL.
Trust: the front must trust the corp CA (OIDC_CA_FILE).
Client certificates on Keycloak's ingress: if the ingress demands a certificate on every request (auth-tls-verify-client: "on"), kube-term's call fails, because it has no certificate. This is the real-world version of the dtk 8443 question. Rancher is a good clue: its back-channel calls to Keycloak already work, so the ingress probably either passes TLS through, or requests certificates without requiring them (optional). The ingress annotations will tell you which.

Ask the Keycloak admins for the kube-term client:

a confidential client with the redirect URI https://<kube-term host>/terminal/oauth2/callback;
a group-membership mapper that puts groups into the ID token (a "full path" setting gives /app1-dev, which kube-term accepts);
confirmation of what preferred_username contains: the corp ID or something else.