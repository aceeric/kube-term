# Using kube-term

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Opening kube-term: the URL, logging in (IdP or basic auth)
- Choosing a role
  - One role: straight in; several: the chooser page
  - `/terminal/<role>/` per tab, bookmarkable; several roles side by side in different tabs
  - What "Not authorized" means (a role you don't have) and when roles change (next login)
- The terminal
  - Banner: who you are, your role, your rights, your namespaces
  - Prompt: role and namespace; red when the role is cluster-admin
  - Tab title shows the role
- Tools: `kubectl` (`k`), `helm`, `k9s`, `curl`, `openssl`; completion
- Namespaces
  - `kns` per tab; `kns <Tab>` completion
  - `appns create|delete|list` for appDev roles
- Checking your identity and rights: `kubectl auth whoami`, `kubectl auth can-i --list -n <ns>`, the `-A` caveat for cluster-scoped questions
- What you can't do and why (Secrets outside your namespaces, exec outside them, `--as`, other roles' namespaces)
- Files: `$HOME` per role's pod, lost when the pod goes; shared between tabs of the same role
- Session end: idle timeout (only typing counts), login session length, logout (and that open terminals stay until the session ends), reconnecting
- Limits: how many roles open at once ("Too many terminals"), "kube-term is full"
- Containers without a shell (k9s `s` / `kubectl exec`): `kubectl debug`
- Terminal tips: fonts/size per browser via URL query, Ctrl+W and k9s, copy/paste

## Material from the old README

**Roles in the URL** (OIDC login). A role is one of the user's groups that
is also in `OIDC_ALLOWED_GROUPS`, as recorded in the signed session cookie at
login. Each browser tab picks one in its URL:
- **`/terminal/<role>/`** opens a terminal in that role, e.g.
  `/terminal/devops/` and `/terminal/team-a-dev/` side by side in two tabs.
  Bookmarkable.
- **`/terminal/`** sends a user with one role straight to it, and shows a
  page of links (in `OIDC_ALLOWED_GROUPS` order) to a user with several.
- **A role the user doesn't have** (another allowed group, any other group, a
  made-up name) gets 403, a page linking back to the choice, and a
  `role_denied` warning in the log. The check uses only the cookie, so a
  user's roles change at their next login. No pod is created for a refused
  role.
- `/terminal/<role>` gets a trailing slash; a Keycloak full path
  (`/team-a-dev`) is the role `team-a-dev`. A group that can't be a path
  segment (spaces, slashes, `oauth2`) isn't offered (`role_unusable` in the log).
- **The front strips the role before proxying**, so the session pod's ttyd
  still serves `/terminal/`; the browser's relative URLs (`token`, `ws`) keep
  the role.
- **Basic-auth users have one role each** (their own group,
  `kube-term:user-<username>`): `/terminal/` is the terminal, one pod per
  user.

**The shell.** Each tab:
- **Title:** the browser tab is titled `kube-term: <role>`.
- **Prompt:** `<role>:<namespace> <dir> $`, the role in red when the role is
  cluster-admin (asked once per tab: `kubectl auth can-i '*' '*' -A`), else
  cyan. Single-pod mode keeps `k8s:<namespace>`.
- **Banner:** who and which role, a cluster-admin warning or where the
  rights come from, the app namespaces only if the role can create
  namespaces.
- **Its own namespace:** `kns <name>` (with tab completion of namespace
  names) changes the namespace of this tab only, for kubectl, helm and k9s.
  How: `KUBECONFIG=/tmp/kube-term-tabs/<pid>.yaml:$HOME/.kube/config`. The
  shared file holds the cluster and credentials; the tab's file holds one
  context (named after the role) with its namespace, and kubectl writes
  namespace changes back to that file. The tab's file goes when its shell
  exits (or at the next tab's start, if the shell was killed). The prompt
  reads it without running kubectl. `k9s` starts in the tab's namespace.
- Same in single-pod mode, where it also means one user's `kns` no longer
  changes everyone's namespace.

Inside a session: `kubectl auth whoami` shows the session identity, and
`kubectl auth can-i --list -n <namespace>` its rights in a namespace (plain
`can-i` answers for the current namespace: see "Test per-session mode"). Each session pod also carries
`KUBE_TERM_USER`, `KUBE_TERM_ROLE`, `KUBE_TERM_GROUP` and the annotations
`kube-term.io/user` and `kube-term.io/role`. `appns create` binds the role's
group (RoleBinding `kube-term-full-control-<role>`) rather than a
ServiceAccount.
