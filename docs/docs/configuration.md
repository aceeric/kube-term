# Configuration reference

The annotated [values] are the full reference (they're also in the generated
[chart] README). This page shows the authentication setups, then lists the other
values most installs can expect to set.

## OIDC - Per-Session mode

Per-session mode is the default, OIDC is **not**:

```yaml
externalUrl: https://devcluster.myco.org   # required with OIDC
httpRoute:
  parentRef:
    name: default                          # your Gateway
    namespace: istio-ingress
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
        role: appdev
        namespaces:
          - appdev1
          - project-x
      - name: /devops # coincidence, could be /tiddlywinks
        role: devops # fixed kube-term rolename
```

## OIDC - Single-Pod mode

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
      role: appdev
      namespaces:
        - foobar
        - frobozz
```

## Basic Auth - Per-Session mode

Per-session mode is the default. So all that's needed are users, passwords, roles,
and namespaces for AppDev users:

```yaml
auth:
  basic:
    enabled: true
    users:
      - username: sally
        password: Gw&6Zw#4Mi(7Aq@-
        role: appdev
        # sally is namespace owner for appdev-1 and project-x
        namespaces:
          - appdev-1
          - project-x
      - username: betty
        password: Jse^$%Bpr734Zpq!
        role: devops
```

## Basic Auth - Single-Pod mode

In single-pod mode, all users are the same role:

```yaml
mode: singlePod
auth:
  basic:
    enabled: true
    singlePod:
      role: appdev
      namespaces:
        - foobar
        - frobozz
    users:
      - username: sally
        password: Gw&6Zw#4Mi(7Aq@-
      - username: betty
        password: Jse^$%Bpr734Zpq!
```

## IdP CA

For OIDC, if the IdP implements TLS then it may be necessary for Kube-term to have
the CA that issues the IdP cert (if not already trusted by the system CA.) The
values key for that is `auth.oidc.tls.ca`: one or more PEM certificates
(`-----BEGIN CERTIFICATE-----`), not base64-encoded. Set it inline in values as a
YAML block scalar (`ca: |`), or with
`--set-file auth.oidc.tls.ca=/path/to/ca.crt`. The chart refuses anything that
isn't PEM. These CAs are trusted in addition to the image's system CAs.

## Other values

This is a subset of the `values.yaml` settings:

| Value | Default | What it decides |
|---|---|---|
| `mode` | `perSessionPods` | `perSessionPods` or `singlePod` |
| `externalUrl` | none | `https://host[:port]` users browse to; required with OIDC (the redirect URL and the cookie's `Secure` flag) |
| `basePath` | `/terminal` | The URL path kube-term serves under |
| `httpRoute.enabled`, `.hostname`, `.parentRef.*` | enabled, no hostname | The HTTPRoute and the Gateway (and listener) it attaches to |
| `sessionMax` | `8h` | How long an OIDC login lasts; with basic auth, the longest a session pod lives |
| `idleTimeout` | `30m` | Close a terminal after this long without typing (`0s`: never) |
| `logLevel` | `info` | The front's log level |
| `admissionPolicies.enabled` | `true` | The AppDev admission policies; without them AppDev can't create namespaces |
| `appdev.readCatalog`, `appdev.extraReadRules` | `true`, `[]` | AppDev's read access to custom resources |
| `networkPolicy.enabled`, `.blockInstanceMetadata` | `true`, `false` | The NetworkPolicies; blocking the instance metadata endpoint (EKS) |
| `perSession.grace`, `.startTimeout` | `15s`, `90s` | How long a pod outlives its last tab; how long a pod may take to start |
| `perSession.maxPods`, `.maxPodsPerUser`, `.quota.*` | `50`, `3`, enabled with `60` | The caps on session pods, and the ResourceQuota behind them |
| `sessionPod.resources`, `.homeSizeLimit`, scheduling | 50m/128Mi, limit 1Gi; `1Gi` | Session pods' sizing and placement (`nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, labels, annotations, pull secrets) |
| `terminal.resources`, `.homeSizeLimit` | 50m/128Mi, limit 2Gi; `1Gi` | Single-pod mode: the shared terminal container |
| `front.resources` and `front.*` | 10m/32Mi, limit 128Mi | The front's pod: sizing, scheduling, extra env, volumes and containers (see [Security] before adding containers) |
| `clientOptions.*` | a light theme | The terminal's look, and the k9s skin (see [Terminal appearance]) |
| `image.*`, `imagePullSecrets` | `ghcr.io/aceeric/kube-term`, tag = the chart's `appVersion` | Where the image comes from (e.g. a mirror) |

## Endpoints

The front container serves the following endpoints:

|Endpoint|Purpose|
|-|-|
|`<base>/`               |The terminal. With OIDC in per-session mode, the role chooser (or a redirect to the user's one role)|
|`<base>/<role>/`        |OIDC, per-session mode: the terminal in that role|
|`<base>/oauth2/login`   |OIDC only: log in|
|`<base>/oauth2/callback`|OIDC only: redirect provided to the IdP|
|`<base>/oauth2/logout`  |OIDC only: ends the kube-term session: terminals already open stay open until the session's end|
|`/healthz`              |Probes (not routed by the Gateway)|
|`:6443` (Service `<release>-api`)|Per-session mode: the API proxy for session pods' kubectl. Not routed by the Gateway; a NetworkPolicy admits only session pods|

`<base>` is `basePath` (default `/terminal`); the front listens on `:8080`.

[chart]: https://artifacthub.io/packages/helm/kube-term/kube-term
[values]: https://github.com/aceeric/kube-term/blob/main/charts/kube-term/values.yaml
[Security]: security.md#containers-added-to-the-fronts-pod
[Terminal appearance]: terminal.md
