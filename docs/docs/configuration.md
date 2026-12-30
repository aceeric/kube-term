# Configuration reference

For a configuration guide, you can refer to the [chart] README or the annotated
[values] (which are included in the generated chart README.) You can get plenty of
detail there but the core decisions to make at install time are documented here.

### OIDC - Per-Session mode

Per-session mode is the default, OIDC is **not**:

```yaml
auth:
  oidc:
    enabled: true
    issuerUrl: https://keycloak.myco.org/auth/realms/myrealm
    clientId: kube-term-client
    clientSecret: Abc123Def456Hij789 # inline! guard with automation (Secrets + Terraform)
    scopes: openid profile
    usernameClaim: preferred_username
    groupsClaim: groups
    # trust the IdP's server certificate
    tls:
      ca: # helm install ... --set-file auth.oidc.tls.ca=/path/to/ca.crt
    groups:
      - name: /team-a
        role: appDev
        namespaces:
          - appdev1
          - project-x
      - name: /devops # coincidence, could be /tiddlywinks
        role: devops # fixed kube-term rolename
```

### OIDC - Single-Pod mode

In single-pod mode, all users are the same role:

```yaml
mode: singlePod
auth:
  oidc:
    # everything the same up to and including tls.ca then only the
    # groups that are allowed to authenticate and their common role
    # and namespaces:
    groups:
      - name: /team-a
      - name: /devops
    singlePod:
      role: appDev
      namespaces:
        - foobar
        - frobozz
```

### Basic Auth - Per-Session mode

Per-session mode is the default. So all that's needed are users, passwords, role,
and optionally namespaces:

```yaml
auth:
  basic:
    enabled: true
    users:
      - username: sally
        password: Gw&6Zw#4Mi(7Aq@-
        role: appDev
        # sally is namespace owner for appdev-1 and project-x
        namespaces:
          - appdev-1
          - project-x
      - username: betty
        password: Jse^$%Bpr734Zpq!
        role: devops
```

### Basic Auth - Single-Pod mode

In single-pod mode, all users are the same role:

```yaml
mode: singlePod
auth:
  basic:
    enabled: true
    singlePod:
      role: appDev
      namespaces:
        - foobar
        - frobozz
    users:
      - username: sally
        password: Gw&6Zw#4Mi(7Aq@-
      - username: betty
        password: Jse^$%Bpr734Zpq!
```

### Files

For OIDC, if the IdP implements TLS then it may be necessary for Kube-Term to have
the CA that issues the IdP cert (if not already trusted by the system CA.) The
values key for that is `auth.oidc.tls.ca`: one or more PEM certificates
(`-----BEGIN CERTIFICATE-----`), not base64-encoded. Set it inline in values as a
YAML block scalar (`ca: |`), or with
`--set-file auth.oidc.tls.ca=/path/to/ca.crt`. The chart refuses anything that
isn't PEM. These CAs are trusted in addition to the image's system CAs.

### Endpoints

The front container serves the following endpoints:

|Endpoint|Purpose|
|-|-|
|`<base>/oauth2/login`   |Log in|
|`<base>/oauth2/callback`|Redirect provided to the IdP|
|`<base>/oauth2/logout`  |Ends the kube-term session: terminals already open stay open until the session's end|
|`/healthz`              |Probes (not routed by the Gateway)|

[chart]: https://artifacthub.io/packages/helm/kube-term/kube-term
[values]: https://github.com/aceeric/kube-term/blob/main/charts/kube-term/values.yaml
