# Limitations

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- One front replica; restarts end sessions
- RBAC per role, not per person
- One install per cluster (fixed group prefix and session user)
- `$HOME` not persistent
- Logout doesn't end the IdP session or close open terminals
- Idle timeout counts typing only
- Session pods take no extra volumes or sidecars
- Shared Gateway listener exposure
- Gateway to pod plain HTTP
- Single-pod mode: shared identity, `$HOME` and memory

## Material from the old README

### Known limitations

| Limitation | Why it matters | Fixed by |
|---|---|---|
| Single-pod mode: everyone acts as one ServiceAccount | The Kubernetes audit log shows kube-term, not the person (the front's log records who logged in) | Per-session mode |
| Single-pod mode: shared `$HOME`, lost on restart | Users see each other's files | Per-session mode (per person and role; still lost when the pod goes) |
| Per-session mode: one front replica, sessions in memory | A front restart (upgrade, node drain) ends every session | On purpose: simple and safe. Sessions are short and reconnecting is cheap |
| Per-session mode: RBAC by role, not by person | Everyone in a role has the same rights | On purpose (option A); the person is in the audit log |
| Shared listener | Other namespaces' routes can take precedence and receive codes and cookies | A dedicated listener or Gateway admitting only kube-term's namespace (a DevOps choice; point `httpRoute.parentRef` at it) |
| Gateway to pod is plain HTTP | Inside the cluster network only; may not meet a re-encryption policy | Later, if required: mesh mTLS or TLS in the front |
| Logout doesn't end the IdP session or close open terminals | With an IdP session, logging in again may be silent | Possible later: IdP logout (`end_session_endpoint`) |
