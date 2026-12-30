# Testing

## Automation

Kube-term has the following test automation:

- The front's Go unit tests are run using Taskfile: `task test`
- The chart's [helm-unittest] suites in `charts/kube-term/tests` are run with
  `task chart-test`. There is one suite per template except
  `admission-policies.yaml` and `NOTES.txt` (tested by hand, below), with values
  in `tests/values`, refused values in `validate_test.yaml`. Expected values are
  the chart's own output.
- Rendered manifests are validated against the schema using
  `task chart-kubeconform` via [kubeconform].

## Containerized Automation

With the growth of supply-chain attacks I've started making aspects of the dev
process automation containerized. The following Taskfile tasks run in containers
with restricted file system access:

|Taskfile variable   |Image|
|-|-|
|ORAS_IMAGE          |ghcr.io/oras-project/oras|
|HELM_UNITTEST_IMAGE |helmunittest/helm-unittest|
|KUBECONFORM_IMAGE   |ghcr.io/yannh/kubeconform|
|TRIVY_IMAGE         |aquasec/trivy|

## Manual Test

To reduce complexity in the test assets, some functionality is intentionally
tested by hand:

- The admission policies' CEL, Pod Security, the front reading the chart's
  configuration, NOTES.txt
- Login and rejections with the mock IdP
- Various AppDev role checks (namespaces, read, refusals, policies, Pod Security,
  metadata)
- Per-session checks (lifecycle, roles, identity, impersonation refusal,
  streaming/exec, tokens ending, shell, network policy, idle timeout, caps, quota,
  restart)

## `test/chart`

All development and testing of Kube-term was performed in my own Kubernetes distro
[desktop-kubernetes]. The `test/chart` directory has values files that support
that environment named `dtk-...` (dtk=desktop-kubernetes.)

## OIDC

All development and testing of Kube-term's OIDC integration was performed using
[mock-oauth2-server] in [Desktop Kubernetes]. With Kube-term installed supporting
OIDC via `test/chart/dtk-oidc-session.yaml`, browse to `https://dtk.io/terminal/`
assuming the cluster Gateway terminates TLS. You're sent to mock-oauth2-server's
login page, on port 8443.

On the login page, you simply hand-enter your user name and claims to be returned
to Kube-term supporting whatever test scenario you're running. The claims below
integrate successfully with `test/chart/dtk-oidc-session.yaml`:

| Field | Value |
|---|---|
| Username | `alice` |
| Claims | `{"preferred_username": "alice", "groups": ["kube-term-app-dev"]}` |

After the OIDC handshake and re-direct, you land in the terminal (role
kube-term-app-dev, an AppDev role with `appdev1` and `appdev2` namespace
ownership); the banner names alice and the role. Groups may also be written with a
leading slash like Keycloak: `/kube-term-app-dev`). Repeat various scenarios by
logging out first via `https://dtk.io/terminal/oauth2/logout`).

Some test cases for the Mock OAuth2 Server:

| Claims | Result |
|---|---|
| `{"groups": ["someone-else"]}` | "Not authorized" (403), `login_denied` / `not_in_group` |
| `{}` | same: no groups |
| `{"groups": ["kube-term-app-dev"], "aud": "x"}` | "Login failed", `invalid_id_token` (audience) |
| `{"groups": ["kube-term-app-dev"], "exp": 1}` | "Login failed", `invalid_id_token` (expired) |

## Terminal commands

As stated elsewhere in the docs, the `appns` script is a helper utility to assist
logged in AppDev users manage their owned namespaces:

```sh
appns list                            # appdev1/appdev2 don't exist yet
appns create appdev1                  # namespace + full-control RoleBinding
kubectl auth can-i create deployments # yes (default namespace is appdev1)
```

Test a simple Helm install in the default namespace:

```sh
helm create demo

cat <<EOF > demo-values.yaml
replicaCount: 1
service:
  type: ClusterIP
EOF

helm install demo ./demo --values demo-values.yaml

kubectl get pods
helm uninstall demo
```

AppDev role permissions are read everywhere, but no Secrets or exec outside the
role's namespaces:

```sh
kubectl get pods -n kube-system               # works
kubectl get secrets -n kube-system            # Forbidden
kubectl exec -n kube-system <a-pod> -- ls     # Forbidden
kubectl get nodes                             # works
```

What the policy stops:

```sh
# denied by kube-term-appdev-namespaces:
kubectl create namespace jailbreak

# denied: no Pod Security label (use appns):
kubectl create namespace appdev2

# denied by kube-term-appdev-rolebindings:
kubectl create rolebinding x --clusterrole=cluster-admin \
  --group=kube-term:kube-term-app-dev -n kube-system

# a privileged pod is refused by Pod Security baseline
kubectl run priv --image=busybox --privileged -- sleep 1h

# instance metadata is unreachable (should time out)
curl -m 3 -s -X PUT http://169.254.169.254/latest/api/token \
  -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' || echo "blocked"

# allowed for owned namespace (and everything in it):
appns delete appdev1
```

`kns appdev2` switches the default namespace for kubectl, helm and k9s in **this
terminal only** (each tab has its own); the prompt shows it, and `kns` alone
prints it.

## Test per-session mode

On [desktop-kubernetes], with the mock IdP here are some of the manual tests that
were performed:

### General

1. Build and install:
   ```sh
   task image image-export
   task chart-install VALUES=test/chart/dtk-oidc-session.yaml\
     CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt
   ```
2. In one shell: `kubectl -n kube-term get pods -w`
3. Log in at `/terminal/` with the mock's default claims (one group,
   `kube-term-app-dev`): redirected to `/terminal/kube-term-app-dev/`, "Starting
   your kube-term-app-dev terminal…", then the terminal. A pod
   `kube-term-session-<hash>-<suffix>` appears (annotations `kube-term.io/user`,
   `kube-term.io/role`; `echo $KUBE_TERM_ROLE` in the terminal).
4. Open a second tab at the same URL: same pod. Close one tab: the pod stays.
   Close the other: the pod and its Secret go about 15 seconds later.
5. Reload the page: same pod (`touch ~/x` survives the reload).
6. Type `/terminal/devops/`: 403 "Not authorized", and a `role_denied` line in the
   front's log. No pod.
7. Log out, log in with
   `{"preferred_username": "alice", "groups": ["kube-term-app-dev", "devops"]}`
   (the example values allow both groups): `/terminal/` shows the role page. Open
   each role in its own tab: two pods, `~/x` made in one isn't in the other. Close
   the devops tab: only its pod goes.
8. Log in as a second user (a private window, another `preferred_username`): their
   own pods.
9. `kubectl -n kube-term logs deploy/kube-term` for the `session_pod_*` events
   (with `role`), and `impersonation_check` at startup with nothing missing.

### Identity

1. In the kube-term-app-dev tab: `kubectl auth whoami` shows `kube-term:session`,
   groups `kube-term:kube-term-app-dev` and `system:authenticated`, extra
   `kube-term.io/user: alice`. The AppDev checks from [Terminal commands] behave
   as before (`appns create appdev1`, read everywhere, no Secrets in kube-system,
   `kubectl create namespace jailbreak` denied by the policy).
   `ls /var/run/secrets/kubernetes.io` finds nothing.
2. In the devops tab: `kubectl auth whoami` shows group `kube-term:devops`;
   `kubectl get secrets -n kube-system` works (cluster-admin).
3. In the app-dev tab:
   `kubectl get secrets -n kube-system --as-group=kube-term:devops` is refused by
   kube-term ("sessions can't impersonate"), and the front logs `api_denied` /
   `impersonation`.
4. `kubectl exec`, `kubectl logs -f`, `kubectl get pods -w`,
   `kubectl port-forward` and k9s work through the proxy (in appdev1).
5. Copy `~/.kube/config` aside, close the tab, wait 15s: the copied kubeconfig
   gets "this session has ended" (401).
6. Note: `kubectl auth can-i` adds the current namespace to its question, so in
   appdev1 it says yes to cluster-scoped things like `create clusterrolebindings`
   (the namespace's RoleBinding grants cluster-admin there). Ask with `-A` for
   cluster scope.

### Shell

1. Tab titles read `kube-term: devops` and `kube-term: kube-term-app-dev`. The
   devops prompt and banner are red (cluster-admin), the app-dev ones cyan, with
   the app namespaces line. Two tabs in one role: `kns kube-system` in one leaves
   the other's prompt and `kubectl get pods` in appdev1. `kns <Tab>` completes
   namespaces. `k9s` opens in the tab's namespace. `ls /tmp/kube-term-tabs` shows
   one file per open tab of that role; closing a tab removes its file.
2. From the first user's terminal: `curl -s <second pod's IP>:7681` must fail
   (NetworkPolicy); from the pod list, no credential or token in
   `kubectl get pod -o yaml`.

### Idle timeout

1. Shorten the idle timeout:
   ```sh
   helm upgrade kube-term charts/kube-term -n kube-term --reuse-values\
     --set idleTimeout=2m
   ```
   Open a terminal and leave it: after 2 minutes ttyd shows the connection closed,
   the front logs `terminal_session` with `"ended":"idle"`, and the pod goes 15
   seconds later. A terminal you type into stays open; one running
   `kubectl get pods -w` with no typing closes too. Set it back to `30m`.

### Caps

1. Helm updated as above with `--set perSession.maxPodsPerUser=1`, then open the
   devops role and the kube-term-app-dev role as alice: the second shows "Too many
   terminals" and the front logs `session_refused` (`user_capacity`). Set it back
   to `3`.
2. `kubectl -n kube-term get resourcequota kube-term`: pods used vs. 60.
   `kubectl -n kube-term get networkpolicy`: `kube-term-session` and
   `kube-term-front`. From a pod outside kube-term (e.g. in appdev1),
   `curl -k https://kube-term-api.kube-term.svc:6443/` should time out; from a
   session terminal it answers 401.
3. `kubectl -n kube-term rollout restart deploy/kube-term`: all session pods are
   destroyed along with the old front.

[helm-unittest]: https://github.com/helm-unittest/helm-unittest
[desktop-kubernetes]: https://github.com/aceeric/desktop-kubernetes
[mock-oauth2-server]: https://github.com/navikt/mock-oauth2-server
[kubeconform]: https://github.com/yannh/kubeconform
[Terminal commands]: #terminal-commands
[Desktop Kubernetes]: https://github.com/aceeric/desktop-kubernetes
