# Design

This is the kube-term architecture:

![kube-term architecture]

## Main components

|Component|Description|
|-|-|
|The _front_| The _front_ implements basic and OIDC authentication and starts a terminal. In single-pod mode the terminal is another container. In per-session mode the terminal is another pod.|
|API Proxy| In per-session mode the API proxy proxies API requests for terminal pod(s) using impersonation request headers to the API Server. This allows each terminal pod to act as a different Kubernetes identity. In single-pod mode, the API Proxy is not started because in single-pod mode, there is one terminal pod, hence all terminals are the same Kubernetes identity. |
|Terminal| The terminal (a container beside the front in single-pod mode, a session pod in per-session mode) runs the [ttyd] daemon which connects stdin, stdout & stderr in the pod to a WebSocket which is what allows you to access the console from the browser.|

## From User to Terminal

In single-pod mode, the front proxies from the user (via the browser) to the
terminal container via loopback. In per-session mode, the front proxies from the
user to the terminal pod on port 7681.

## From Terminal to API Server

In single-pod mode there is no proxy - the terminal container's kubeconfig
directly addresses the API Server. In per-session mode, each terminal pod proxies
to the API server via the front's `kube-term-api` Service. E.g. in a per-session
terminal pod:

```sh
echo $KUBECONFIG
/tmp/kube-term-tabs/243.yaml:/home/terminal/.kube/config
```

Then:

```sh
cat /home/terminal/.kube/config | jq -r '.clusters[0].cluster.server'
```

Output:
```sh
https://kube-term-api.kube-term.svc:6443
```

## Terminals

Each terminal is a `bash` process started by `ttyd`. Each session runs
`rootfs/etc/profile.d/kube-term.sh` which is built into the runtime image by the
Dockerfile.

## Per-Session mode

In per-session mode, one terminal pod is created for every combination of person
and role. It's therefore possible for one person to open one tab as AppDev and
another as DevOps (with OIDC, when they're in both groups).

A NetworkPolicy is installed by the chart that secures network traffic between the
front and the session pods.

In per-session mode, the API Proxy adds the user extra `kube-term.io/user` (the
`Impersonate-Extra-kube-term.io%2fuser` header) to each call to the Kube API
Server. This enables audit logging - if enabled in Kubernetes - at the individual
user level. Without this, logging is only available at the group level.

## Single-pod mode

In single-pod mode, the Deployment's pod has two containers built from the same
image (see chart's `deployment.yaml`):

| Container | Runs |
|---|---|
| `front` | `kube-term-front`: login, cookie, and the WebSocket proxy to ttyd on `127.0.0.1:7681` |
| `terminal` | `tini` → `entrypoint.sh` → `ttyd`, which starts a `bash --login` for each browser connection |

So each terminal session is a `bash` process started by `ttyd`, all inside the one
`terminal` container. Everyone who logs in shares it, along with its `$HOME` (the
`home` volume at `/home/terminal`). Because both containers are in the same pod,
they share its network: ttyd listens on loopback only, and only the front can
reach it. That's also why the terminal container's probes are `exec` checks of
`127.0.0.1:7681` rather than kubelet HTTP probes, since kubelet can't reach the
pod's loopback.

## Process flow

These diagrams show the interaction between the main actors in the architecture:

1. Browser
2. Front
3. Kube-term API Proxy (per session mode only)
4. ttyd
5. kubectl
6. Kubernetes API Server

The diagrams omit `Service` and `Gateway` actors as they over-complicate. The API
proxy is drawn as its own participant, but it runs in the same process as the
front: `kube-term-front` serves both `:8080` and `:6443`. Login itself (the OIDC
redirect or basic auth) is shown as one step, since the identity provider isn't
one of the actors.

### Per-Session Mode

The diagram shows OIDC's `/terminal/<role>/` URL; with basic auth it's
`/terminal/`.

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant F as front (:8080)
    participant P as API proxy (:6443, in the front's process)
    participant T as ttyd (session pod :7681)
    participant K as kubectl (in the session pod)
    participant A as Kubernetes API server

    Note over B,F: login: OIDC sets the session cookie, basic auth sends the password with each request
    B->>F: GET /terminal/#lt;role#gt;/ (cookie)
    alt no session pod for this user and role yet
        F->>A: create Secret (ttyd credential, API token), as SA kube-term-front
        A-->>F: created
        F->>A: create Pod
        A-->>F: created
        F-->>B: "Starting your terminal" page (Refresh: 1)
        par front, in the background (watchStart)
            loop every 1s until Ready, failed or startTimeout
                F->>A: get Pod
                A-->>F: status
            end
            Note over F: Ready: record the pod IP (failed: delete the Pod and Secret)
        and browser
            loop every 1s while the pod is starting
                B->>F: GET /terminal/#lt;role#gt;/ (reload)
                F-->>B: "Starting your terminal" page (from the front's own state)
            end
        end
    end
    B->>F: GET /terminal/#lt;role#gt;/ (the reload after Ready)
    F->>T: proxied HTTP, with the pod's ttyd credential
    T-->>F: ttyd page
    F-->>B: ttyd page
    B->>F: WebSocket upgrade
    F->>T: WebSocket (ttyd credential)
    Note over T: ttyd starts bash --login for this tab
    B-)F: keystrokes
    F-)T: keystrokes
    T-)F: output
    F-)B: output

    Note over K: the user runs kubectl get pods
    K->>P: HTTPS kube-term-api:6443<br/>Bearer #lt;per-pod token#gt;
    P->>P: check the token: which session pod, user, role
    P->>A: same request, as SA kube-term-front<br/>Impersonate-User: kube-term:session<br/>Impersonate-Group: kube-term:#lt;role#gt;<br/>Impersonate-Extra-kube-term.io/user: #lt;user#gt;
    A-->>P: response (RBAC on group kube-term:#lt;role#gt;)
    P-->>K: response

    Note over B,F: the user closes the last tab
    B--xF: WebSocket closed
    F--xT: WebSocket closed
    Note over F: after the grace period (15s) with no tabs open
    F->>A: delete Pod and Secret
    A-->>F: deleted
```

Notes on per-session mode:

1. **The front polls the API server, in the background** (`watchStart` in
   `image/cmd/sessions.go`). Right after `Ensure` creates the Secret and then the
   Pod, it starts a goroutine (`go m.watchStart(sp)`). The goroutine does
   `GET pods/<name>` once a second (`m.poll`, 1s) until the pod is Ready, fails,
   or `perSession.startTimeout` runs out. When the pod is ready it records the
   pod's IP. On failure or timeout it deletes the pod and Secret, and the next
   page load shows "Terminal failed to start".
2. **The browser reloads the page every second, with no API call** (`startingPage`
   in `image/cmd/session_proxy.go`). The starting page sets `Refresh: 1` and
   `<meta http-equiv="refresh" content="1">`, so the browser re-requests the same
   `GET /terminal/<role>/`. The front answers from its in-memory session state
   (`Ensure` → `podStarting`); there's no separate status endpoint. Once the state
   is `podReady`, that same reload is proxied straight to ttyd, so there's no
   separate request for the ttyd page.

### Single-Pod Mode

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser
    participant F as front (:8080, container "front")
    participant T as ttyd (127.0.0.1:7681, container "terminal")
    participant K as kubectl (in container "terminal")
    participant A as Kubernetes API server

    Note over B,F: login: OIDC sets the session cookie, basic auth sends the password with each request
    B->>F: GET /terminal/ (cookie or password)
    F->>T: proxied HTTP over the pod's loopback<br/>X-Kube-Term-User: #lt;user#gt;
    T-->>F: page
    F-->>B: page
    B->>F: WebSocket upgrade
    F->>T: WebSocket over loopback (X-Kube-Term-User)
    Note over T: ttyd starts bash --login for this tab<br/>(every user shares the container and $HOME)
    B-)F: keystrokes
    F-)T: keystrokes
    T-)F: output
    F-)B: output

    Note over K: the user runs kubectl get pods
    K->>A: HTTPS kubernetes.default.svc<br/>Bearer #lt;the pod's ServiceAccount token#gt;
    A-->>K: response (RBAC on SA kube-term, the same for every user)

    Note over B,F: closing a tab ends its bash, nothing is deleted
    B--xF: WebSocket closed
    F--xT: WebSocket closed
```

### Differences

The two diagrams differ in three places:

- **Session pods:** in per-session mode the front talks to the API server itself,
  to create and delete each session pod and its Secret. In single-pod mode it
  never does.
- **How the front reaches ttyd:** in per-session mode it crosses the pod network
  to the session pod's IP and authenticates with the pod's own ttyd credential. In
  single-pod mode it goes over the pod's loopback and passes only the user header.
- **How kubectl reaches the API server:** in per-session mode every call goes
  through the proxy, which adds the impersonation headers. In single-pod mode
  kubectl calls the API server directly with the pod's ServiceAccount token.

## Terminal Lifecycle

Opening `/terminal/<role>/` creates the user's session pod for that role if
there's none, and shows "Starting your `<role>` terminal…" (reloading itself every
second) until it's ready. This takes a few seconds - more on the first pull of the
image. This URL form is used only with OIDC in per-session mode: a basic-auth user
has exactly one role, so their URL stays `/terminal/`, and in single-pod mode all
users share the same role.

Every tab in the same role is a terminal in the same pod: it has its own shell and
shared files (`$HOME`). Tabs in different roles are in different pods and share
nothing.

A role's pod is deleted when its last terminal has been closed for
`perSession.grace` (default 15s): long enough that reloading the page reconnects
to the same pod. Files in `$HOME` go with it.

Any pod that is created but no terminal connects to it (i.e. the tab was closed
while it started) is deleted after `perSession.startTimeout` (default 90s) plus
the grace period.

When an OIDC login session ends (`sessionMax`, default 8h) kube-term closes the
user's terminals, so their pod goes too. Basic auth has no login session; its
session pods end through `activeDeadlineSeconds` (below).

If a terminal pod can't start (e.g. the image can't be pulled) then the pod is
deleted, and the page says why; reloading tries again.

The front manages everything; session pods know nothing about logins. The front
counts open terminals per pod in memory, so it runs as **one replica**; the
chart's rollout strategy stops the old front before the new one starts.

Session pods and their Secrets are owned by the front's pod (Kubernetes cascade
deletes them with the front). Each session pod has `activeDeadlineSeconds` at its
login session's end plus a minute (with basic auth, `sessionMax` plus a minute
after the pod starts); and the front deletes leftover session objects (label
`app.kubernetes.io/name=kube-term-session`) when it starts and stops. Session
cookies don't survive a front restart - the signing key is per process.

Each Session pod ttyd process listens on the pod network:

- It requires a **per-pod credential** (random, HTTP basic auth) that the front
  creates and passes to the pod in a Secret, never in the pod spec (which everyone
  with read access can see). The browser of the pod's own user gets it from ttyd's
  token endpoint, as ttyd's login works; that gives them nothing they don't
  already have.
- A **NetworkPolicy** admits only the front's pods to port 7681, and another
  admits only session pods to the front's API proxy port (6443); the front's
  browser port (8080) is open to every source, not just the Gateway. The policies
  restrict incoming traffic only (see [Security]).
- Session pods are labeled `kube-term-session` rather than `kube-term`: the front
  Deployment's ReplicaSet would otherwise adopt and delete them, and the Service
  would route to them.

[kube-term architecture]: assets/kube-term-architecture.svg
[ttyd]: https://github.com/tsl0922/ttyd
[Security]: security.md#network-policy
