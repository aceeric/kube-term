# Operations and sizing

Sizing is configurable via Helm values.

## Single-Pod mode

In single-pod mode there is one pod with two containers - the front and the
terminal. The terminal container limit 2Gi is shared by everyone
(`terminal.resources`). You may need to raise that for many concurrent k9s users.
Exceeding it will result in an OOMKill and end every session.

## Per-Session mode

In per-session mode each session pod is configured with requests 50m CPU and 128Mi
memory with limits 1Gi. k9s on a busy cluster takes 100-300Mi per user. Shells and
kubectl consume very little overhead.

The `perSession.maxPods` setting × the requests must fit the nodes the pods may
land on: 50 pods request 2.5 CPU and 6.25Gi (6400Mi). The ResourceQuota
(`perSession.quota.pods`) must be at least `perSession.maxPods` + 2 (the chart
checks).

The front runs one replica (sessions are in its memory), requests are defaulted at
10m and 32Mi, limit 128Mi. The front proxies bytes and holds no terminal state, so
50 sessions don't need more. A restart ends every session.

Every kubectl call from a session goes through the front to the API server, as the
front's ServiceAccount (API Priority and Fairness counts it as one client). k9s
polls: many open k9s windows are a steady load; watch the API server's metrics for
`kube-term-front` if sessions grow.

## Both modes

`$HOME` is limited at up to 1Gi and `/tmp` up to 256Mi, on the node's disk
(emptyDir). A pod starts in a few seconds once the image is on the node; the first
pull of the image on a node (k9s alone is about 140MB of it) takes longer.

## Stateless

The front is stateless aside from its management of ephemeral session pods. So
nothing needs to be backed up. Session pods use ephemeral node storage which is
lost when the pod is destroyed.
