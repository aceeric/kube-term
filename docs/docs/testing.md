# Testing

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Automated
  - The front's Go tests (and race detector)
  - The chart's helm-unittest suites (`charts/kube-term/tests`, `task chart-test`): one suite per template, values in `tests/values`, refused values in `validate_test.yaml`; expected values are the chart's own output, so a deliberate template change updates them
  - `task chart-kubeconform`: the rendered manifests against the Kubernetes and Gateway API schemas
  - Both run in containers (`HELM_UNITTEST_IMAGE`, `KUBECONFORM_IMAGE`)
  - Not automated, checked by hand: the admission policies' CEL, Pod Security, the front reading the chart's configuration, NOTES.txt
- Manual checks on a cluster
  - Login and rejections with the mock IdP
  - appDev checks (namespaces, read, refusals, policies, Pod Security, metadata)
  - Per-session checks (lifecycle, roles, identity, impersonation refusal, streaming/exec, tokens ending, shell, network policy, idle timeout, caps, quota, restart)
- What was tested per release (link to What Was Tested)

## Material from the old README

### Test

With `test/chart/dtk-oidc-session.yaml` installed, browse to
`https://dtk.io/terminal/` (`http://` with `tls: none`; with `mtls`, pick your
client certificate when Firefox asks). You're sent to mock-oauth2-server's
login page, on port 8443:

| Field | Value |
|---|---|
| Username | `alice` |
| Claims | `{"preferred_username": "alice", "groups": ["kube-term-app-dev"]}` |

You land in the terminal (role kube-term-app-dev, an appDev role with
`appdev1` and `appdev2`); the banner names alice and the role. Log in shapes
like Keycloak's to keep testing realistic (`preferred_username`; groups may
also be written `/kube-term-app-dev`). Check the rejections too (log out first
at `https://dtk.io/terminal/oauth2/logout`):

| Claims | Result |
|---|---|
| `{"groups": ["someone-else"]}` | "Not authorized" (403), `login_denied` / `not_in_group` |
| `{}` | same: no groups |
| `{"groups": ["kube-term-app-dev"], "aud": "x"}` | "Login failed", `invalid_id_token` (audience) |
| `{"groups": ["kube-term-app-dev"], "exp": 1}` | "Login failed", `invalid_id_token` (expired) |

and watch `kubectl -n kube-term logs deploy/kube-term -c front -f`. Then, in the
terminal:

```sh
appns list                                   # appdev1/appdev2 don't exist yet
appns create appdev1                         # namespace + full-control RoleBinding
kubectl auth can-i create deployments        # yes (default namespace is appdev1)

# heredoc + helm
helm create demo
cat <<EOF > demo-values.yaml
replicaCount: 1
service:
  type: ClusterIP
EOF
helm install demo ./demo --values demo-values.yaml
kubectl get pods
helm uninstall demo

# read everywhere, but no Secrets or exec outside the role's namespaces
kubectl get pods -n kube-system               # works
kubectl get secrets -n kube-system            # Forbidden
kubectl exec -n kube-system <a-pod> -- ls     # Forbidden
kubectl get nodes                             # works

# what the policy stops
kubectl create namespace jailbreak            # denied by kube-term-appdev-namespaces
kubectl create namespace appdev2              # denied: no Pod Security label (use appns)
kubectl create rolebinding x --clusterrole=cluster-admin \
  --group=kube-term:kube-term-app-dev -n kube-system   # denied by kube-term-appdev-rolebindings

# a privileged pod is refused by Pod Security
kubectl run priv --image=busybox --privileged -- sleep 1h   # Forbidden (baseline)

# instance metadata is unreachable (should time out)
curl -m 3 -s -X PUT http://169.254.169.254/latest/api/token \
  -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' || echo "blocked"

appns delete appdev1                         # namespace and everything in it
```

`kns appdev2` switches the default namespace for kubectl, helm and k9s in
**this terminal only** (each tab has its own); the prompt shows it, and `kns`
alone prints it. The earlier jailbreak script now fails at its first line
(`create ns jailbreak`).

### Test per-session mode

On dtk, with the mock IdP:

1. `task image image-export && task chart-install VALUES=test/chart/dtk-oidc-session.yaml CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt`
2. In one shell: `kubectl -n kube-term get pods -w`
3. Log in at `/terminal/` with the mock's default claims (one group,
   `kube-term-app-dev`): redirected to `/terminal/kube-term-app-dev/`,
   "Starting your kube-term-app-dev terminal…", then the terminal. A pod
   `kube-term-session-<hash>-<suffix>` appears (annotations `kube-term.io/user`,
   `kube-term.io/role`; `echo $KUBE_TERM_ROLE` in the terminal).
4. Open a second tab at the same URL: same pod. Close one tab: the pod stays.
   Close the other: the pod and its Secret go about 15 seconds later.
5. Reload the page: same pod (`touch ~/x` survives the reload).
6. Type `/terminal/devops/`: 403 "Not authorized", and a `role_denied` line
   in the front's log. No pod.
7. Log out, log in with
   `{"preferred_username": "alice", "groups": ["kube-term-app-dev", "devops"]}`
   (the example values allow both groups): `/terminal/` shows the role page.
   Open each role in its own tab: two pods, `~/x` made in one isn't in the
   other. Close the devops tab: only its pod goes.
8. Log in as a second user (a private window, another `preferred_username`):
   their own pods.
9. `kubectl -n kube-term logs deploy/kube-term` for the `session_pod_*` events
   (with `role`), and `impersonation_check` at startup with nothing missing.
10. **Identity.** In the kube-term-app-dev tab: `kubectl auth whoami` shows
   `kube-term:session`, groups `kube-term:kube-term-app-dev` and
   `system:authenticated`, extra `kube-term.io/user: alice`. The appDev
   checks from "Test" behave as before (`appns create appdev1`, read
   everywhere, no Secrets in kube-system, `kubectl create namespace jailbreak`
   denied by the policy). `ls /var/run/secrets/kubernetes.io` finds nothing.
11. In the devops tab: `kubectl auth whoami` shows group `kube-term:devops`;
   `kubectl get secrets -n kube-system` works (cluster-admin).
12. In the app-dev tab: `kubectl get secrets -n kube-system --as-group=kube-term:devops`
   is refused by kube-term ("sessions can't impersonate"), and the front logs
   `api_denied` / `impersonation`.
13. `kubectl exec`, `kubectl logs -f`, `kubectl get pods -w`, `kubectl
   port-forward` and k9s work through the proxy (in appdev1).
14. Copy `~/.kube/config` aside, close the tab, wait 15s: the copied
   kubeconfig gets "this session has ended" (401).
15. Note: `kubectl auth can-i` adds the current namespace to its question, so
   in appdev1 it says yes to cluster-scoped things like
   `create clusterrolebindings` (the namespace's RoleBinding grants
   cluster-admin there). Ask with `-A` for cluster scope.
16. **Shell.** Tab titles read `kube-term: devops` and
   `kube-term: kube-term-app-dev`. The devops prompt and banner are red
   (cluster-admin), the app-dev ones cyan, with the app namespaces line. Two
   tabs in one role: `kns kube-system` in one leaves the other's prompt and
   `kubectl get pods` in appdev1. `kns <Tab>` completes namespaces. `k9s`
   opens in the tab's namespace. `ls /tmp/kube-term-tabs` shows one file per
   open tab of that role; closing a tab removes its file.
17. From the first user's terminal: `curl -s <second pod's IP>:7681` must fail
   (NetworkPolicy); from the pod list, no credential or token in `kubectl get pod -o yaml`.
18. **Idle timeout.** `helm upgrade kube-term charts/kube-term -n kube-term
   --reuse-values --set idleTimeout=2m`, open a terminal and leave it: after 2
   minutes ttyd shows the connection closed, the front logs `terminal_session`
   with `"ended":"idle"`, and the pod goes 15 seconds later. A terminal you
   type into stays open; one running `kubectl get pods -w` with no typing
   closes too. Set it back to `30m`.
19. **Caps.** The same with `--set perSession.maxPodsPerUser=1`, then open the
   devops role and the kube-term-app-dev role as alice: the second shows "Too
   many terminals" and the front logs `session_refused` (`user_capacity`).
   Set it back to `3`.
20. `kubectl -n kube-term get resourcequota kube-term`: pods used vs. 60.
   `kubectl -n kube-term get networkpolicy`: `kube-term-session` and
   `kube-term-front`. From a pod outside kube-term (e.g. in appdev1),
   `curl -k https://kube-term-api.kube-term.svc:6443/` should time out; from a
   session terminal it answers 401.
21. `kubectl -n kube-term rollout restart deploy/kube-term`: all session pods
   go with the old front.

### What was tested

See [TESTED.md](TESTED.md): what was tested before each delivery, and what was then run on a cluster.
