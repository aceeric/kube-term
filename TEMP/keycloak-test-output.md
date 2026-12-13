# Script invocation

```
./keycloak-test\
 --client-id argocd-mycluster\
 --client-secret REDACTED\
 --app-url https://argocd-mycluster.myco.org\
 --cert /path/to/my/cert.pem\
 --key /path/to/my/key.pem
```

# Script output

```
WORKDIR=/home/jsmith/tmp/tmp.rtan2ZQWWR
Issuer:            https://keycloak.myco.org/auth/realms/THEREALM
Authorization URL: https://keycloak.myco.org/auth/realms/THEREALM/protocol/openid-connect/auth
Token URL:         https://keycloak.myco.org/auth/realms/THEREALM/protocol/openid-connect/token
Redirect URI:      https://argocd-mycluster.myco.org/auth/callback
CALLBACK_URL     = /auth/callback?state=222847d3eb36c46384d8b46f647c5f5ad44a64e913c9c38a&session_state=7274543c-50e1-4c45-94c3-a2111b9aa19a&iss=https%3A%2F%2Fkeycloak.myco.org%2Fauth%2Frealms%2FTHEREALM&code=3dd37d13-8c3d-44ca-8d8e-331122144aec.7274543c-50e1-4c45-94c3-a2111b9aa19a.ba467957-3eb7-41da-aa33-37aad8eaad65
AUTH_CODE        = 3dd37d13-8c3d-44ca-8d8e-331122144aec.7274543c-50e1-4c45-94c3-a2111b9aa19a.ba467957-3eb7-41da-aa33-37aad8eaad65
RETURNED_STATE   = 222847d3eb36c46384d8b46f647c5f5ad44a64e913c9c38a
OAUTH_ERROR      =
OAUTH_ERROR_DESC =
Token obtained.
Token type: Bearer
Expires in: 300 seconds
Token JSON: /home/jsmith/tmp/tmp.rtan2ZQWWR/token.json

Testing the secured application:
HTTP/2 200
accept-ranges: bytes
content-length: 926
content-security-policy: frame-ancestors 'self';
content-type: text/html; charset=utf-8
vary: Accept-Encoding
x-frame-options: sameorigin
x-robots-tag: noindex, nofollow
x-xss-protection: 1
date: Wed, 09 Dec 2026 15:23:08 GMT
x-envoy-upstream-service-time: 0
server: istio-envoy

<!doctype html><html lang="en"><head><meta charset="UTF-8"><title>Argo CD</title><base href="/"><meta name="viewport" content="width=device-width,initial-scale=1"><link rel="icon" type="image/png" href="assets/favicon/favicon-32x32.png" sizes="32x32"/><link rel="icon" type="image/png" href="assets/favicon/favicon-16x16.png" sizes="16x16"/><link href="assets/fonts.css" rel="stylesheet"><script defer="defer" src="runtime.a2b5de2fd2c78d7f5465.js"></script><script defer="defer" src="vendors.d45d40b3a5fea0f36b7c.js"></script><script defer="defer" src="main.cf1218810d8597f35608.js"></script></head><body><noscript><p>Your browser does not support JavaScript. Please enable JavaScript to view the site. Alternatively, Argo CD can be used with the <a href="https://argoproj.github.io/argo-cd/cli_installation/">Argo CD CLI</a>.</p></noscript><div id="app"></div></body><script defer="defer" src="extensions.js"></script></html>

Decoded access-token JWT payload:
{
  "acr": "1",
  "allowed-origins": [
    "https://argocd-mycluster.myco.org"
  ],
  "aud": [
    "realm-management",
    "ingest-scdf-stg",
    "broker",
    "account"
  ],
  "auth_time": 1796829786,
  "azp": "argocd-mycluster",
  "email": "theuser@myco.org",
  "email_verified": true,
  "exp": 1796830088,
  "family_name": "Smith",
  "given_name": "Joseph",
  "groups": [
    "devops"
  ],
  "iat": 1796829788,
  "iss": "https://keycloak.myco.org/auth/realms/THEREALM",
  "jti": "cd5bff79-2a18-440c-a435-22adec83d194",
  "name": "Joseph Smith",
  "preferred_username": "jsmith",
  "realm_access": {
    "roles": [
      "offline_access",
      "default-roles-therealm",
      "uma_authorization"
    ]
  },
  "resource_access": {
    "account": {
      "roles": [
        "manage-account",
        "view-applications",
        "view-consent",
        "view-groups",
        "manage-account-links",
        "manage-consent",
        "delete-account",
        "view-profile"
      ]
    },
    "broker": {
      "roles": [
        "read-token"
      ]
    },
    "ingest-scdf-stg": {
      "roles": [
        "ADMIN"
      ]
    },
    "realm-management": {
      "roles": [
        "impersonation",
        "create-client"
      ]
    }
  },
  "scope": "openid profile email",
  "sid": "7274543c-50e1-4c45-94c3-a2111b9aa19a",
  "sub": "963c956b-ce25-4009-ad6d-d2215ecd9311",
  "typ": "Bearer"
}
```

# Redacted contents of `token.json`:

```
{
  "access_token": "REDACTED",
  "expires_in": 300,
  "refresh_expires_in": 1800,
  "refresh_token": "REDACTED",
  "token_type": "Bearer",
  "id_token": "REDACTED",
  "not-before-policy": 0,
  "session_state": "7274543c-50e1-4c45-94c3-a2111b9aa19a",
  "scope": "openid profile email"
}
```
