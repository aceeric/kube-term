# Design

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Components: the front (Go, standard library), ttyd, the shell environment, one image
- Single-pod mode: the pod, ttyd on loopback, `--auth-header`, the shared ServiceAccount
- Per-session mode
  - Session pods per person and role; created on demand
  - Lifecycle: starting page, readiness, grace period, start timeout, deletion, failure handling
  - The front as the only manager: in-memory counts, one replica, rollout strategy
  - Backstops: owner references, `activeDeadlineSeconds`, sweeps at start and stop
  - Session pod protection: per-pod ttyd credential in a Secret, NetworkPolicy, labels kept apart from the Deployment's
  - The API proxy: TLS with a startup certificate, per-pod tokens, impersonation headers
  - Role routing: role in the URL, stripped before proxying
- Why per-session (Rancher-inspired), and why both modes exist
- The shell: profile script, per-tab kubeconfig files, banner, prompt, `appns`
- The chart's generated pieces (roles file, users file, session pod options, impersonation list, policy map)
- Diagrams: request path for each mode; login sequence; session pod lifecycle

## Material from the old README

Single-pod mode:

```
browser ──https://dtk.io/terminal/──▶ Gateway: TLS ends here, HTTPRoute
                                        │ http
                                        ▼
                                      Service :8080 ──▶ Pod
                                                         ├─ front: kube-term-front  :8080
                                                         │    OIDC login (or basic auth), session cookie,
                                                         │    then proxies /terminal/... with X-Kube-Term-User
                                                         │                      │ (pod loopback only)
                                                         └─ terminal: ttyd  127.0.0.1:7681  (--auth-header)
                                                              └─ bash --login  (one per browser tab)
                                                                   └─ kubectl / helm ──▶ API server
                                                                      (kube-term ServiceAccount = the singlePod role)
```

### Per-session mode

The chart's default (`mode: perSessionPods`). Instead of a terminal container shared by everyone, each user gets a
**session pod** of their own for each role they use, started when they open
the terminal and deleted when they close it.

```
browser ──▶ Gateway ──▶ front (Deployment, 1 replica, SA kube-term-front)
                          │ creates/deletes, proxies with a per-pod credential
                          ▼
                        session pod per user and role (SA kube-term-session: no token)
                          └─ ttyd :7681 ── bash ── kubectl / helm / k9s
                                                     │ kubeconfig: per-pod token
                                                     ▼
                        front's API proxy (Service kube-term-api :6443, TLS)
                          │ the front's token + Impersonate-User/Group/Extra
                          ▼
                        Kubernetes API server: RBAC of group kube-term:<role>
```

**Lifecycle**
- **Opening `/terminal/<role>/`** creates the user's session pod for that role
  if there's none, and shows "Starting your <role> terminal…" (reloading
  itself every second) until it's ready. A few seconds, more on the first pull
  of the image.
- **Every tab in the same role is a terminal in the same pod**: its own shell,
  shared files (`$HOME`). Tabs in different roles are in different pods and
  share nothing.
- **A role's pod is deleted when its last terminal has been closed for
  `KUBE_TERM_SESSION_GRACE`** (15s): long enough that reloading the page
  reconnects to the same pod. Files in `$HOME` go with it.
- **A pod no terminal connects to** (the tab was closed while it started) is
  deleted after `KUBE_TERM_SESSION_START_TIMEOUT` plus the grace period.
- **The login session's end** (`KUBE_TERM_SESSION_MAX`) closes the user's
  terminals, so their pod goes too.
- **A pod that can't start** (e.g. the image can't be pulled) is deleted, and
  the page says why; reloading tries again.

**The front manages everything; session pods know nothing about logins.**
- The front counts open terminals per pod in memory, so it runs as **one
  replica**; the chart's rollout strategy stops the old front before the new
  one starts.
- **Backstops when the front can't clean up:** session pods and their Secrets
  are owned by the front's pod (Kubernetes deletes them with it); each session
  pod has `activeDeadlineSeconds` at its login session's end plus a minute; and
  the front deletes leftover session objects (label
  `app.kubernetes.io/name=kube-term-session`) when it starts and stops. Session
  cookies don't survive a front restart anyway (the signing key is per
  process).

**Protection of session pods.** Their ttyd listens on the pod network:
- It requires a **per-pod credential** (random, HTTP basic auth) that the front
  creates and passes to the pod in a Secret, never in the pod spec (which
  everyone with read access can see). The browser of the pod's own user gets
  it from ttyd's token endpoint, as ttyd's login works; that gives them nothing
  they don't already have.
- A **NetworkPolicy** admits only the front's pods to port 7681, and
  another admits only session pods to the front's API proxy port (6443); the
  front's browser port (8080) stays open to the Gateway.
- Session pods are labeled `kube-term-session`, never `kube-term`: the front
  Deployment's ReplicaSet would otherwise adopt and delete them, and the
  Service would route to them.
