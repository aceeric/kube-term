# Limitations

| Limitation | Why it matters | Fixed by |
|---|---|---|
| Single-pod mode: everyone acts as one ServiceAccount | The Kubernetes audit log shows kube-term, not the person (the front's log records who opened which terminal) | Per-session mode |
| Single-pod mode: shared `$HOME`, lost on restart | Users see each other's files | Per-session mode (per person and role; still lost when the pod goes) |
| Per-session mode: one front replica, sessions in memory | A front restart (upgrade, node drain) ends every session | On purpose: simple and safe. Sessions are short and reconnecting is cheap |
| Per-session mode: RBAC by role, not by person | Everyone in a role has the same rights | On purpose; the individual person is recorded in the audit log |
| Shared Gateway listener | Other namespaces' routes can take precedence and receive codes and cookies | A dedicated listener or Gateway admitting only kube-term's namespace (a DevOps choice; point `httpRoute.parentRef` at it) |
| Gateway to pod is plain HTTP | Inside the cluster network only; may not meet a re-encryption policy | Later, if required: mesh mTLS or TLS in the front |
| Logout doesn't end the IdP session or close open terminals | With an IdP session, logging in again may be silent | N/A |
| One install per cluster | The session user `kube-term:session` and the group prefix `kube-term:` are fixed | N/A |
| Only typing counts as activity | A terminal following `kubectl logs -f` or `kubectl get pods -w` is closed by the idle timeout | Set `idleTimeout` longer, or `0s` (never) |
| Basic auth has no login session and no logout | `sessionMax` doesn't close basic-auth terminals; users close the browser to log out | OIDC |
| Session pods take no extra volumes or sidecars | `front.extra*` apply to the front's pod only | N/A |
| The tab title is set by kube-term (the role) | `clientOptions.extra.titleFixed` is refused | N/A |
