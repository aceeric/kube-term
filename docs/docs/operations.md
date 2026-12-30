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

Every kubectl call from a session goes through the front to the API server. The
API server applies impersonation before API Priority and Fairness, so every
session's requests share one flow, user `kube-term:session`. k9s polls: many open
k9s windows are a steady load. If sessions grow, a FlowSchema matching user
`kube-term:session` can give them their own priority level, so they can't crowd
out other clients.

## Both modes

`$HOME` is limited at up to 1Gi and `/tmp` up to 256Mi, on the node's disk
(emptyDir). A pod starts in a few seconds once the image is on the node; the first
pull of the image on a node (k9s alone is about 140MB of it) takes longer.

## Placement and footprint

- **Session pods** are placed with `sessionPod.nodeSelector`, `tolerations`,
  `affinity` and `priorityClassName`, and carry `sessionPod.podLabels`,
  `podAnnotations` and `imagePullSecrets`. The `front.*` settings (including
  `front.extra*`) apply to the front's pod only.
- **Cluster-scoped objects.** Besides the namespaced Deployment, Services,
  ConfigMap, Secret, ServiceAccounts, NetworkPolicies, ResourceQuota, Role and
  HTTPRoute, the chart creates ClusterRoles and ClusterRoleBindings (the roles'
  rights, and in per-session mode the front's impersonation) and, with
  `admissionPolicies.enabled`, ValidatingAdmissionPolicies and their bindings. See
  [Roles and RBAC].
- **Pre-pulling.** The first session pod on a node waits for the image pull;
  consider pre-pulling the image on large clusters.

## Upgrades and changes

- The front restarts when its pod template changes, which includes changes to the
  chart's ConfigMap or Secret (checksum annotations on its pod). The old front
  stops before the new one starts, so there's a short outage and every session
  ends. Users reload and get new pods.
- Changing an `auth.oidc.existingSecret` or an extra volume does **not** restart
  the front. Restart it yourself:
  `kubectl -n kube-term rollout restart deploy/kube-term`.

## Uninstall

`helm uninstall` removes the chart's objects; session pods and their Secrets go
with the front's pod (owner reference). Namespaces created with `appns`, and the
RoleBindings in them, stay: delete them yourself if they're no longer wanted.

## Stateless

The front is stateless aside from its management of ephemeral session pods. So
nothing needs to be backed up. Session pods use ephemeral node storage which is
lost when the pod is destroyed.

[Roles and RBAC]: rbac.md#more-detail
