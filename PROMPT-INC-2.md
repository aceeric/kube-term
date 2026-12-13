{"preferred_username": "alice", "groups": ["kube-term-app-dev", "devops"]}

kubectl create clusterrolebinding kube-term-app-dev-admin \
  --clusterrole=cluster-admin \
  --group=kube-term:kube-term-app-dev

======
CLAUDE
======

Here's the per-session design I'd build. A few decisions are yours; questions follow.

**Shape**
- **The same image and the same front container for both modes,** selected by `KUBE_TERM_MODE=single|per-session`. In single mode nothing changes.
- **In per-session mode, the front stays in front:**
  1. It handles the OIDC login, as now.
  2. It creates one **session pod per user** in a `kube-term-sessions` namespace, or reuses the user's existing one.
  3. It proxies the user's terminal WebSocket to that pod.
  
  The session pod runs ttyd and the tools, exactly as the terminal container does now.
- **Permissions come from impersonation, as in Rancher.** Per user, the front creates:
  - a ServiceAccount;
  - a ClusterRole allowing it to impersonate **only that user's identity and groups**, plus the binding.
  
  The session pod runs as that ServiceAccount, and its kubeconfig sets `as`/`as-groups`. So whatever the user does in the shell, the API server authorizes the user's groups, and the audit log names them. A user who reads their own token can only impersonate themselves.
- **Who gets what is ordinary RBAC on the groups,** for example `project-x-dev` → the app-dev role in that team's namespaces, `devops` → more. The existing ValidatingAdmissionPolicies switch from matching the ServiceAccount to matching groups.
- **The session pod's ttyd listens on the pod network,** so it needs real protection: a random per-session credential that only the front knows (held in a Secret, not in the pod spec), and a NetworkPolicy allowing only the front.
- **Cleanup:** the front deletes the pod, ServiceAccount and role after an idle timeout or when the login session expires. A sweep at startup removes leftovers.

======
ERIC
======

Agree option A. Question though - consider the following use case:

1. After OIDC authentication user follows redirect back to kube-term front:
2. browser > redirect with token (two groups /team-a-dev /devops) > kube-term front > user selects the group for the session > begin impersonate and session

======
CLAUDE
======

Yes, the front can do that, and it fits the fixed-identity design well. The role choice becomes one more step between login and the terminal:

1. **Login as now.** The front checks the token and keeps the user's groups that are in `OIDC_ALLOWED_GROUPS`, here `team-a-dev` and `devops`.
2. **Choose a role.** If more than one allowed group remains, the front shows a short page: "Open a terminal as: team-a-dev | devops". With exactly one, it skips the page. The choice is stored in the session cookie, and a "switch role" link brings the page back.
3. **Impersonate only the chosen group.** The session impersonates `kube-term:session` with **just** `kube-term:team-a-dev`, not all the user's groups. The per-session ClusterRole allows impersonating only that one group, so the shell can't add `devops` on its own.
4. **One pod per user per role.** Choosing `devops` gives the user a separate pod with its own ServiceAccount and impersonation grant. Switching roles opens new terminals in the other pod; the unused one is cleaned up after its idle timeout.
5. **Make the role visible.** The banner and the prompt show the active role, for example `[devops] appdev1 $`, so it's obvious when a terminal has cluster-admin.

This works like `sudo`: people work with limited permissions by default and choose `devops` deliberately. The audit log records exactly which role each action used, with the person's name in the impersonation "extra" field.

RBAC stays ordinary bindings, owned by DevOps or the chart. For your example: `kube-term:devops` → `cluster-admin` (ClusterRoleBinding), and `kube-term:team-a-dev` → the app-dev role in team A's namespaces. The guardrail policies would then apply to the app-dev groups only.

For the questions you left open, I'd assume:
- **Group names:** prefixed, `kube-term:<group>`, so kube-term's grants can't collide with other group sources and are easy to find.
- **Lifecycle:** one pod per user and role. It's deleted 30 minutes after the last terminal to it closes (configurable), or when the login session expires.
- **Scope:** the front's per-session mode with tests, plus dtk overlays like the single-pod ones. The Helm chart, covering both modes, comes next.

This is a large build: the front gets a Kubernetes client for pods, Secrets, ServiceAccounts and roles, plus the role page and session-pod proxying, with a fake API server for tests. So I'd like your OK on the role-selection behavior and the three assumptions first. Should I go ahead?

======
ERIC
======

Group names: Since the groups come from keycloak and are unique within a realm - agree kube-term:<group>
All pods should be created in kube-term namespace if this does not add complexity
Lifecycle: Agree one session pod per user/role. The pod should be destroyed as soon as the terminal is closed. Question on session timeout - is the session managed by front or the tty pod?

======
CLAUDE
======

**The front manages the session; the session pod knows nothing about it.**
- **The session is the front's signed cookie**, with its expiry (`KUBE_TERM_SESSION_MAX`, default 8h) fixed at login. The front checks it on every request.
- **The front ends terminals at expiry.** Each proxied terminal connection carries a deadline at the session's expiry; when it passes, the front closes the WebSocket. To the front, that's "terminal closed", so the session pod is deleted too.
- **The session pod is only a worker:** ttyd plus the tools, reachable only by the front, with a credential only the front knows. It has no login or timeout logic of its own.
- **Backstops in case the front itself fails:**
  - Each session pod gets `activeDeadlineSeconds` equal to the session maximum, so Kubernetes kills it even if the front crashed.
  - The front's startup sweep deletes leftover session pods and their ServiceAccounts, roles and Secrets, found by label. A front restart ends all sessions anyway, because the cookie key is per process.
- **The front stays a single replica.** It counts open terminals per pod in memory, which is how it knows when the last one closes.

**Your other decisions:**
- **Group names `kube-term:<group>`:** agreed.
- **Session pods in the `kube-term` namespace:** no added complexity. Users can't create pods there, the app-dev read access doesn't include Secrets (where the ttyd credentials live), and a NetworkPolicy limits connections to session pods to the front.
- **Pod deleted when the terminal closes,** meaning when the **last** terminal for that user and role closes, since tabs for the same role share a pod.

One consequence of deleting immediately: **reloading the tab closes the terminal**, so the pod would be deleted, along with `$HOME` and any files the user made, and a fresh one created. I'd add a short grace period, **15 seconds by default** (`0` for truly immediate), so a reload or a dropped connection reconnects to the same pod.

If the 15-second default is fine, I'll start building on these decisions.

======
ERIC
======

Before deciding the grace period - please elaborate on "tabs for the same role share a pod". How do you envision multiple browser tabs being used (of course users can do anything they want)

======
CLAUDE
======

Each browser tab gets its own shell; tabs for the same role share the machine that shell runs on. It's like opening several SSH sessions to one server.

**What's separate per tab:** the shell process and everything that lives only inside it: environment variables, the current directory, running programs. ttyd starts a new `bash` for every WebSocket connection, i.e. for every tab.

**What's shared within a pod:** the filesystem, including `$HOME`.
- **Files:** a YAML file written in one tab can be `kubectl apply`'d in another.
- **Shell history:** bash writes it when a shell exits, so it accumulates across tabs.
- **The kubeconfig, including its default namespace.** `kns appdev2` in one tab changes the namespace for `kubectl` in every tab of that pod. That surprises people; see the caveat below.
- **Memory and CPU limits** apply to the pod as a whole.

**How I'd expect people to work:**
- Tab 1 runs `k9s`, tab 2 edits YAML and runs `kubectl apply`/`helm upgrade`, tab 3 follows `kubectl logs -f`. All in the same role, all seeing the same files.
- A separate tab in the `devops` role for an occasional admin task, deliberately in its own pod with its own `$HOME`. Nothing written there is visible in the `team-a-dev` pod, and the reverse.

**The role should be in the URL, not the cookie.** Earlier I said the cookie would remember the chosen role, but that breaks with tabs:
- **The problem:** all tabs share one cookie. You open tab A as `devops`, then switch to `team-a-dev` for tab B. Reloading tab A would then reconnect it as `team-a-dev`, quietly changing its permissions.
- **The fix:** put the role in the path: `https://host/terminal/devops/` and `https://host/terminal/team-a-dev/`.
  - Each tab keeps its role across reloads, and different roles sit side by side in different tabs.
  - Each role is bookmarkable.
  - The cookie then holds only who you are and your allowed groups; the front checks the path's role against them on every request.
  - `https://host/terminal/` goes straight to your only role, or shows the role page if you have several.
  - ttyd sees no difference: the front removes the role from the path before passing requests to that role's pod.

**Caveat, the shared namespace:** I'd make `kns` change the namespace for **that tab only**. Each shell would get its own copy of the kubeconfig. Then a namespace switch in one tab can't redirect a `kubectl delete` in another.

**How this affects the grace period:** a pod is deleted when the **last** tab for that user and role closes. Closing one of three tabs changes nothing. Reloading a single open tab closes it and reconnects within a second or so, which is the case the grace period covers. Without one, a reload wipes that role's `$HOME`.

======
ERIC
======

if the  role is in the path and a user knows there are three roles in their project A, B, and C but they only have A, can the enter https://host/terminal/C ?

======
CLAUDE
======

No. The front checks the role in the path against the groups in the user's verified login on every request, including the terminal's WebSocket. The path only says which role you're asking for; it isn't trusted.

- **Where the groups come from:** at login, the front verifies the ID token (signature, issuer, audience, expiry) and keeps the user's allowed groups in its session cookie. The cookie is signed with a key only the front has, so a user can't edit it to add `C`.
- **What `https://host/terminal/C/` gets:** if `C` isn't among the user's groups, a 403 page ("you're not a member of C") and a `role_denied` line in the front's log with the user and role. This happens **before** anything is created, so probing role names doesn't start pods.
- **A second layer, outside the front's code:** the front's own permission to impersonate groups is limited by RBAC to the groups in `OIDC_ALLOWED_GROUPS`. A role that isn't in that list can't be impersonated at all, even if the front had a bug. For roles that *are* in the list, the front's check is what keeps a user to their own.
- **Group changes take effect at the next login.** The groups are fixed in the cookie when the user logs in. If someone is added to `C` in Keycloak, they get it after logging in again. If they're removed from `A`, they keep it until their session expires (8 hours by default), or until they log in again.

======
ERIC
======

I agree. Please recommend a build strategy in increments

======
CLAUDE
======

I'd build it in five increments, each deployable and testable on dtk before the next starts. The single-pod mode keeps working throughout: per-session is a new `KUBE_TERM_MODE`, not a replacement.

**1. Session pods: lifecycle and proxying, no impersonation yet**
- **Front:**
  - `KUBE_TERM_MODE=per-session`;
  - a small Kubernetes API client for pods and Secrets, written with Go's standard library like the rest of the front (it also keeps the image lean, and I can't download Go modules in my environment);
  - one session pod per user, created on the first terminal and proxied to;
  - deleted when the last terminal closes, after the grace period;
  - `activeDeadlineSeconds`, and the startup sweep of leftovers.
- **Session pod:**
  - the same image, a "session" entrypoint;
  - ttyd on the pod network with a per-pod credential from a Secret;
  - a NetworkPolicy allowing only the front.
- **For now, every session pod runs as the existing `kube-term` ServiceAccount (the app-dev role),** so permissions behave exactly as today and this increment isolates the mechanics.
- **Test on dtk:** open and close tabs and watch pods come and go; reload within the grace period; restart the front and check the sweep.
- **Risk:** this is the biggest increment, mostly in the WebSocket proxying and the counting of open terminals.

**2. Roles in the URL**
- `/terminal/<role>/`, role checks against the signed cookie (403 plus `role_denied`), and the role page for users with several groups.
- The role selects the pod: one per user and role.
- **Test** with the mock IdP and `"groups": ["team-a-dev", "devops"]`:
  - the role page appears;
  - two tabs in different roles get two pods;
  - typing a role you don't have gets a 403.

**3. Impersonation**
- **Per session pod, the front creates:**
  - a ServiceAccount;
  - a ClusterRole allowing impersonation of `kube-term:session`, the one group `kube-term:<role>`, and the user's name as the extra;
  - the binding.
  
  All are deleted with the pod.
- **The session's kubeconfig** sets `as`, `as-groups` and `as-user-extra`.
- **The front's own RBAC:** impersonation limited to `kube-term:session` and the groups in `OIDC_ALLOWED_GROUPS`.
- **The dtk overlay binds** `kube-term:kube-term-app-dev` → the app-dev role and `kube-term:devops` → `cluster-admin`. The guardrail policies switch to matching the app-dev group, and `verify-role` tests through impersonation.
- **Test:**
  - app-dev limits in one role, admin rights in the other;
  - the audit annotation shows the person;
  - a shell can't impersonate other groups with its own token.

**4. Shell polish**
- The role in the banner and prompt (`[devops] appdev1 $`).
- `kns` per tab (each shell gets its own kubeconfig copy).
- Per-role default namespace.

**5. Hardening and docs**
- Audit events (`session_start`/`session_end` with user, role and pod).
- Debug logging for the lifecycle.
- A cap on session pods per user and in total.
- Resource sizing per session pod.
- Failure pages: pod didn't start, quota exceeded.
- README sections for per-session mode and the operational notes for the Helm docs.

**After that, the Helm chart**, covering both modes.

**Why this order:** 1 settles the hard mechanics on known permissions. 2 is mostly front logic and easy to test. 3 changes security, so it comes last among the core pieces, when everything around it already works. Each increment arrives with its own Go tests, using a fake Kubernetes API server alongside the existing fake IdP. Steps 1 and 3 also get a dtk test checklist.

Shall I start with increment 1, using a 15-second grace period?

======
ERIC
======

Very good - please go ahead with increment 1, 15-second grace period thank you.

======
CLAUDE
======


Now the config additions for per-session mode.

Now the README: a per-session section, config, audit events, layout, upgrade notes and test checklist.

Increment 2, step 1 is ready in kube-term-increment-2.tar.gz: session pods, their lifecycle, and proxying terminals to them. Single-pod mode is unchanged. I tested it against a fake Kubernetes API, not on your cluster yet.

**How it works**
- **A new setting, `KUBE_TERM_MODE=per-session`.** When a user opens `/terminal/`, the front creates their session pod in the `kube-term` namespace. The page says "Starting your terminal…" and reloads itself until the pod is ready, then shows the terminal from that pod.
- **Tabs share the pod.** Each tab is its own shell in the same pod.
- **Cleanup:** the pod and its Secret are deleted 15 seconds after the user's last terminal closes, so a reload keeps the same pod. Also deleted:
  - a pod nobody connects to, after the start timeout;
  - a pod that fails to start, such as an image pull error, with the reason shown on the page;
  - everything, when the login session expires.
- **Backstops if the front can't clean up:** session objects are owned by the front's pod, so Kubernetes deletes them with it. Each pod also has a hard deadline, and the front sweeps leftovers when it starts and stops.
- **Protecting the session pods:** their ttyd needs a random per-pod credential that only the front knows. It's passed in a Secret, never in the pod spec. A NetworkPolicy also lets only the front connect.
- **Permissions are unchanged for now:** session pods run as the existing `kube-term` ServiceAccount (the app-dev role). The front gets its own ServiceAccount, allowed only to manage pods and Secrets in its namespace.
- **The front code** still uses only Go's standard library, including a small Kubernetes API client.

**One bug found during the build: an early label choice would have broken everything.** My first labels gave session pods `app.kubernetes.io/name: kube-term`, the same as the front. The front Deployment's ReplicaSet would have adopted them and deleted them as surplus replicas, and the Service would have sent traffic to them. Session pods are now labeled `kube-term-session`. The overlay checks confirm that neither the Deployment nor the Service selects them, and that the NetworkPolicy selects exactly them.

**How it was tested**
- **New Go tests** run against a fake Kubernetes API and a fake session ttyd, which only answers requests carrying a credential stored in one of the Secrets. They cover:
  - the starting page, then proxying;
  - one pod per user, each user's cookie reaching only their own pod;
  - shared tabs, a reload within the grace period, and deletion after the last tab;
  - 503 for assets and the terminal before the pod is ready;
  - an image pull failure;
  - an unused pod;
  - session expiry;
  - the startup sweep;
  - the generated manifests;
  - the configuration settings.
  
  Everything passes, also under the race detector.
- **Mutation checks:** two deliberate bugs were each caught: not sending the credential, and deleting a pod while a terminal is open.
- **The generated session Pod** passes the Kubernetes schema and the "restricted" Pod Security level, which the namespace enforces.
- **All twelve overlays** were rendered and checked.

**To try it on dtk:**
1. Unpack it like the earlier archives (`task unzip-increment`).
2. `task image image-export`, then `task kustomize-deploy AUTH=oidc TLS=<mode> MODE=per-session`.

The README has a "Test per-session mode" checklist: watching pods come and go, a second user, confirming the NetworkPolicy blocks other pods, and restarting the front. Switching between modes with `kubectl apply` works in both directions.

Step 2 is next: the role in the URL and the role page.

======
ERIC
======

This test worked perfectly - please proceed

======
CLAUDE
======

Now implement roles: the cookie carries the user's allowed groups, and per-session mode routes by `/terminal/<role>/`.

Now the README edits.

Both mutations are caught. Now the README's tested and upgrade notes, then the overlay check and package.

Step 2 (roles in the URL) is done and in `kube-term-increment-2.tar.gz`. All the front's Go tests pass, including under the race detector. I haven't run it on a cluster.

**How it works:**
- **One role:** `/terminal/` sends the user straight to it.
- **Several roles:** `/terminal/` shows a page with a link per role, in `OIDC_ALLOWED_GROUPS` order.
- **Each tab picks its role in the URL**, for example `/terminal/devops/`. Each user gets one pod per role, so tabs in the same role share a pod and tabs in different roles don't.
- **A role the user doesn't have** gets a 403 page and a `role_denied` warning in the front's log, and no pod is started. This applies to the page, the token and the WebSocket alike.
- **The front removes the role from the path before passing requests to the session pod**, so the terminal inside still runs at `/terminal/`.
- **Basic login has no roles:** `/terminal/` is the terminal, as in step 1.
- **The front's log** now includes the role in its terminal and session-pod events, and logs `role_unusable` for an allowed group that can't be used in a URL (one with a space, say).

**Changes you'll notice:**
- **Encoded paths:** a path with an encoded `/../` (like `team-a-dev%2F..%2Fdevops`) now gets a 400 instead of being passed to the pod. The tests turned up that case and the front now refuses it.
- **Mock settings:** the mock login components now allow `kube-term-app-dev,devops`, so you can test two roles. In single-pod mode a `devops` user gets the same app-dev rights as everyone else.

**Rights:** every role still runs as the `kube-term` ServiceAccount. The role decides which pod you get, but not yet what you can do; that comes with impersonation in step 3.

To test on dtk, rebuild the image and deploy with `MODE=per-session`. The full checklist is under "Test per-session mode" in the README. The new checks are:
- **Default mock login:** you're redirected to `/terminal/kube-term-app-dev/`, and `echo $KUBE_TERM_ROLE` shows that role.
- **Typing `/terminal/devops/`:** you get a 403, a `role_denied` line in the log, and no pod.
- **Logging in with `"groups": ["kube-term-app-dev", "devops"]`:** you get the role page. Opening each role in its own tab gives two pods that don't share files, and closing the devops tab deletes only its pod.


======
ERIC
======

We're good. Please proceed with increment 3.

======
CLAUDE
======

Config first.

Now the session manager: per-pod API token, kubeconfig, certificate.

Now tests. First update the existing ones, then the fake API server additions.

Now the API proxy tests.

Mutation checks on the security-relevant lines:

Front is done. Now the manifests.

Now the shell side: kubeconfig from the session Secret, banner, and `appns` binding the role's group.

Now `verify-role` for the per-session identity, plus a check of the front's impersonation scope.

Code and manifests done. Now the README.

Now writing the README changes.

Step 3 (impersonation) is in `kube-term-increment-2.tar.gz`. All the front's Go tests pass, including under the race detector, but nothing has run against a real API server yet. Untested: whether the API server and RBAC accept the impersonation, and whether kubectl and k9s work through the proxy.

**Change from the plan.** I didn't put `--as`/`--as-group` in the session pod's kubeconfig. That would need the pod to hold the right to impersonate. Anyone in the terminal could then pick another role's group (devops → cluster-admin) or put someone else's name in the audit log. Instead it follows Rancher's approach:
- **Session pods have no Kubernetes credentials.** They run as `kube-term-session` with no token mounted. Their kubeconfig points at the front's API proxy (Service `kube-term-api:6443`, TLS) with a random token for that pod.
- **The front sets the identity.** It forwards each request with its own token and impersonates:
  - user `kube-term:session`;
  - group `kube-term:<role>`;
  - the person's login name as the user extra `kube-term.io/user`.
  
  In the API server's audit events, the person shows up under `impersonatedUser.extra`.
- **The front is the only thing that can impersonate, and only that identity.** Its ClusterRole allows only that user, the listed role groups and that extra.
- **Sessions can't impersonate.** `kubectl --as` or `--as-group` from a session gets a 403 and is never forwarded.
- **A session's token stops working when the session ends**: when the role's pod is deleted, the login session expires, or the front restarts.

**What else changed:**
- **Shared role:** the app-dev role is now bound to both kube-term's ServiceAccount (single-pod mode) and the group `kube-term:kube-term-app-dev` (per-session mode). The admission policies match either, so both modes share one definition.
- **devops on dtk:** `kube-term:devops` is bound to cluster-admin in a new `components/dtk-roles`, used only by the OIDC per-session overlays.
- **Basic login in per-session mode** uses `KUBE_TERM_BASIC_ROLE`, which the overlay sets to `kube-term-app-dev`.
- **`appns create`** in a session now binds the role's group in a RoleBinding named `kube-term-full-control-<role>`. App namespaces made before this version only bind the ServiceAccount; running `appns create <ns>` again from a kube-term-app-dev session adds the group's binding and keeps the namespace.
- **One list to keep in step by hand:** the groups in `components/per-session/rbac.yaml` must match `OIDC_ALLOWED_GROUPS`. At startup the front checks each one and logs `impersonation_check`, naming anything missing. The Helm chart can generate this list.
- **Session Secrets:** anyone who can read Secrets in the kube-term namespace can use the sessions' tokens. The app-dev role can't; cluster-admin can, but could do anything anyway.

**To test on dtk:** rebuild the image and deploy with `MODE=per-session`. The README's "Test per-session mode" adds steps 10–15. The key checks:
1. The front's log shows `impersonation_check` with nothing missing.
2. In the kube-term-app-dev tab, `kubectl auth whoami` shows `kube-term:session`, the group and `kube-term.io/user: alice`, and the usual app-dev checks behave as before.
3. The devops tab can read Secrets in kube-system.
4. `--as-group=kube-term:devops` from the app-dev tab is refused.
5. `exec`, `logs -f`, `get -w`, `port-forward` and k9s work through the proxy.
6. With your admin kubeconfig, `task verify-role AS=session` checks the role as a session, and the front's exact impersonation rights.

======
ERIC
======

Thanks. Let's proceed to the next increment.

======
CLAUDE
======

Now rewrite the profile script with per-tab kubeconfigs, a role-aware prompt, and the role in the tab title.

Step 4 (shell polish) is in `kube-term-increment-2.tar.gz`. Only the image changed (the profile script and `entrypoint.sh`); the manifests didn't, so rebuild and redeploy. I tested the shell parts here against a stand-in `kubectl`, not on the cluster.

**Each tab has its own namespace.** `kns <name>` now changes only that terminal's namespace, for kubectl, helm and k9s, and tab-completes namespace names.
- **How:** each tab's `KUBECONFIG` lists a small file of its own (one context and its namespace, no credentials) ahead of the shared `~/.kube/config` (cluster and credentials). kubectl writes namespace changes back to the tab's file.
- **Cleanup:** the tab's file goes when the shell exits, or at the next tab's start if the shell was killed.
- **Single-pod mode** gets this too, which fixes an old problem: one user's `kns` used to change everyone's namespace.

**Telling roles apart:**
- **Tab title:** browser tabs are titled `kube-term: <role>`.
- **Prompt:** `<role>:<namespace> ~ $`, in red when the role is cluster-admin (checked once per tab) and cyan otherwise. The prompt now reads the tab's file instead of running kubectl each time.
- **Banner:** a cluster-admin role gets a red warning. Other roles see where their rights come from, plus the app-namespaces line only if the role can create namespaces.
- **k9s** starts in the tab's namespace. k9s remembers its last namespace in state shared by the role's tabs; a `-n` you pass still wins.

**Two things to watch on dtk**, since I couldn't run real kubectl, helm or k9s here:
- **kubectl's write-back:** `kns` in one tab should leave the other tab's prompt and `kubectl get pods` alone. If both change, kubectl wrote to the shared file, and per-tab namespaces don't work.
- **helm and k9s:** both should follow the tab's namespace.

Checklist step 16 in the README covers these and the prompts, titles and tab files. It also explains the `can-i` answer you hit earlier.

The next step is hardening and docs.


======
ERIC
======

Tab 1: https://dtk.io/terminal/kube-term-app-dev/
echo $KUBECONFIG
/tmp/kube-term-tabs/8.yaml:/home/terminal/.kube/config
kubectl config set-context --current --namespace=headlamp
kubectl get po
NAME                        READY   STATUS    RESTARTS      AGE
headlamp-75d47cbb58-rcf8l   1/1     Running   1 (15h ago)   18h

Tab 2: https://dtk.io/terminal/kube-term-app-dev/
echo $KUBECONFIG 
/tmp/kube-term-tabs/56.yaml:/home/terminal/.kube/config
kubectl config set-context --current --namespace=cert-manager
Context "kube-term-app-dev" modified.
kube-term-app-dev:cert-manager ~ $ kubectl get po
NAME                                       READY   STATUS    RESTARTS      AGE
cert-manager-bc8ddc9f6-5qfkq               1/1     Running   1 (15h ago)   18h
cert-manager-cainjector-557444dc8d-f9ktd   1/1     Running   1 (15h ago)   18h
cert-manager-webhook-bf7f8b575-6nsrw       1/1     Running   1 (15h ago)   18h

Thanks - please go ahead on step 5.

======
CLAUDE
======

Front done. Now manifests.

Manifests done. Now the docs: the README has grown to 1300 lines under an "increment 1" title. Let me see its shape.

Now the README restructure: move the upgrade history and test record into `docs/`, retitle, and add security model and sizing sections.

Step 5 is done, which completes increment 2. It's in `kube-term-increment-2.tar.gz`. The front's tests pass, including under the race detector, and all twelve overlays pass the emulated kustomize checks. None of it has run on a cluster yet.

**What changed:**
- **Idle timeout, both modes:** a terminal is closed after 30 minutes with no typing (`KUBE_TERM_IDLE_TIMEOUT` in the base Deployment; `0s` turns it off). Output, resizes and the browser's automatic keep-alive replies don't count as activity. So a terminal left on `kubectl logs -f` or `get -w` also closes. ttyd then offers to reconnect; in per-session mode the pod is deleted 15 seconds later as usual. The front's `terminal_session` log line now says how the terminal ended: `closed`, `idle` or `session_expired`.
- **Caps on session pods:** 50 in all and 3 per person, both settable. Past them, users get a "kube-term is full" (503) or "Too many terminals" (429) page, and the front logs `session_refused`. A ResourceQuota (60 pods, 70 Secrets) backs this up in case the front ever leaks pods.
- **Network policies:**
  - A new policy lets only session pods reach the front's API proxy port (6443). The browser port (8080) stays open to the Gateway.
  - **Fix:** the optional `eks-no-imds` policy, which blocks the EC2 metadata service, only selected `kube-term` pods. In per-session mode it missed the session pods it was meant to protect; it now covers them and the front.
- **Docs:**
  - The README now covers both modes, with a contents line, a security model table (what each mode protects and how, plus the trust boundaries to keep) and a sizing section.
  - The upgrade notes moved to `docs/UPGRADING.md` (newest first), and the test record to `docs/TESTED.md`, which takes the README from about 1300 lines to about 900.

**Also fixed:** earlier tarballs included a 10MB compiled front binary (`front/front`). It's now excluded, and a `.gitignore` covers it.

**One thing to watch on dtk:** the new front policy shouldn't affect readiness on Cilium. But if the kube-term namespace has Istio sidecars or ambient mode, check that the front still becomes ready (the policy's comments say what to allow).

The README's "Test per-session mode" adds steps 18–20: the idle timeout (set it to `2m` to see it), the per-person cap, and the quota and policies (the API port should time out from outside kube-term).

The Helm chart is next.