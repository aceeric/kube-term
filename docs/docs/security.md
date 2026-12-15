# Security

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Threat model: who the users are, what they may do, what must not happen
- The security model table: single pod vs per-session (authentication, authorization, credentials, attribution, isolation, privileged component, session end, resource exhaustion, containers, instance metadata)
- Trust boundaries to keep
  - Secrets in kube-term's namespace (session credentials)
  - ServiceAccounts in kube-term's namespace
  - The impersonation list; never `system:` groups
  - Group bindings (devops = cluster-admin for a whole group)
- The shared Gateway listener: other namespaces' routes; dedicated listener with `allowedRoutes`
- Gateway to pod is plain HTTP; mesh mTLS option
- Pod Security: restricted for everything the chart and front create; the front's separate UID
- Network policies: what each allows; mesh/CNI caveats
- Instance metadata (EKS)
- Admission policies as guardrails; alerting on changes to them
- Audit: what kube-term logs vs what Kubernetes logs
- Reporting security issues

## Material from the old README

### Security model

What each mode protects, and how. "Enforced" means by Kubernetes or the
front, not by convention.

| Concern | Single pod | Per-session |
|---|---|---|
| Who may open a terminal | OIDC login in an allowed group (or basic auth); the front checks the signed ID token | Same, and the URL's role must be one of the person's groups, as recorded at login |
| What a terminal may do in the cluster | The `singlePod` role, for everyone: RBAC, plus (appDev) the admission policies (no namespaces or RoleBindings beyond its namespaces) | The role's group's RBAC (`kube-term:<role>`), plus the same policies for appDev roles. Sessions can't impersonate anything else |
| Kubernetes credentials in the terminal | The ServiceAccount token, mounted in the shared pod | None of their own: a random per-pod token valid only at the front's API proxy, only while the session lasts |
| Attribution | Kubernetes sees kube-term's ServiceAccount; the front logs who opened which terminal | Kubernetes audit events carry the person (`impersonatedUser.extra["kube-term.io/user"]`) and role (group) |
| Isolation between users | None: one pod, one `$HOME`, one process space | A pod per person and role; NetworkPolicy lets only the front reach a session pod's ttyd, which also needs the front's per-pod credential |
| The privileged component | n/a | The front: it creates pods and Secrets in its namespace, and impersonates only `kube-term:session`, the listed role groups and the user extra. It holds no other rights |
| Session end | Login session length (`KUBE_TERM_SESSION_MAX`), idle timeout, pod restart; logout stops new terminals (open ones last until the session's end) | The same; ending also deletes the pod and invalidates its API token. Pods also carry `activeDeadlineSeconds` and an owner reference to the front's pod |
| Resource exhaustion | One pod's memory limit, shared | Caps on session pods (all, per person) and a ResourceQuota; per-pod CPU and memory limits |
| Container | restricted Pod Security; non-root; no privilege escalation; read-only root filesystem | The same, for every session pod |
| Instance metadata (EKS) | `networkPolicy.blockInstanceMetadata` (optional) | The same, covering session pods and the front |

Trust boundaries to keep:
- **Secrets in the kube-term namespace** hold session credentials (ttyd's,
  and the API token in each kubeconfig). Only cluster administrators should
  read them.
- **ServiceAccounts in the kube-term namespace**: the front can create pods,
  so it could run one as any ServiceAccount there. Keep rights-holding
  ServiceAccounts out, apart from kube-term's own (single-pod mode's).
- **The impersonation list** (`templates/rbac-front.yaml`, generated from the
  values) decides which groups kube-term can act as. Never `system:` groups.
- **Group bindings** decide what each role may do. A `devops` role (bound to
  `cluster-admin`) gives everyone in that OIDC group
  cluster-admin through the browser; the prompt turns red as a reminder.

**About the shared listener.** `dtk-gateway`'s listeners accept routes
from every namespace, including appDev namespaces. appDev could attach its
own HTTPRoute with a more specific path (e.g. `/terminal/ws`) or an exact host
name, which would take precedence and receive kube-term's traffic: the OIDC callback
(with its one-time code) and session cookies. With per-user logins this now
matters, and TLS doesn't change it: the gateway decrypts before it picks a
route. The fix is a dedicated listener with its own host name (e.g.
`kube-term.dtk.io`, already covered by the certificate) whose `allowedRoutes`
admits only the kube-term namespace (a Gateway change, owned by DevOps).
mTLS doesn't change this either: a route in another namespace gets the same
protection.
