# Upgrading

Each kube-term version, newest first: what changed and what to do. Rebuild the image (`task image image-export`) and redeploy (`task kustomize-deploy AUTH=<auth> TLS=<tls> [MODE=per-session]`) unless a section says otherwise.

## Upgrading to the helm-unittest chart tests

- No change to the chart or the image: nothing to redeploy.
- **The chart's tests are helm-unittest suites** in `charts/kube-term/tests`
  (excluded from the package by `.helmignore`). `task chart-test` runs them
  in a container (`HELM_UNITTEST_IMAGE`), and the new
  `task chart-kubeconform` checks the rendered manifests with kubeconform in
  a container (`KUBECONFORM_IMAGE`). Both need Docker; Python is no longer
  needed. `test/chart/test_chart.py` and the front's `TestChartConfig` are
  removed. The admission policies' CEL, Pod Security, the front reading the
  chart's configuration and NOTES.txt are now checked by hand.

## Upgrading to the appDev read catalog version

- **appDev roles can read more custom resources.** The chart adds a static
  ClusterRole of read rules for common operators
  (`<release>-appdev-read-catalog`, from
  `templates/rbac-appdev-read-catalog.yaml`) and binds it to appDev
  subjects. Review it before upgrading; `appDev.readCatalog: false` drops it.
  Argo CD and Flux are in it commented out (inline Helm values).
- `appDev.extraReadRules` (empty by default) adds per-site read rules,
  bound the same way (`<release>-appdev-read-extra`). They're read-only: the
  chart refuses verbs, a `*` API group, and core-group `*`, Secrets and
  subresources.
- No change for devops and external roles.

## Upgrading to the close-out layout

- **Chart: `auth.oidc.tls.caPath` is gone.** Put the CA in
  `auth.oidc.tls.ca`: inline, or from a file with
  `--set-file auth.oidc.tls.ca=<path>` (`task chart-install CA_FILE=<path>`).
  The chart refuses `caPath` (schema) and a `ca` that isn't PEM
  certificates. Any `front.extraVolumes` added only to mount the CA can go.
- **The kustomize deploy is removed** (`deploy/`, `task kustomize-deploy`,
  `task trust-ca`, `task verify-role`). Install with the chart. To move a
  kustomize install to the chart, delete the kube-term namespace and the
  kustomize install's cluster-scoped objects first (Helm won't adopt them).
- **The image's sources moved to `image/`** (the build context):
  `image/Dockerfile`, `image/tools.d`, `image/rootfs`, `image/bin`,
  `image/entrypoint.sh`, and the front's Go module in `image/cmd`.
  `task image` builds from there; the image is unchanged.
- `task admin-creds` now prints the chart's basic-auth users (Secret
  `kube-term-auth`, key `users.json`).
- Docs are an mkdocs (Material) site: `docs/mkdocs.yml`, pages in
  `docs/docs/`.

## Upgrading to the Helm chart version

- The Helm chart (`charts/kube-term`) is new; the kustomize deploy still
  works unchanged. They can't share a cluster: remove one before installing
  the other (their object names overlap, and Helm won't adopt objects it
  didn't create).
- Rebuild the image: the front reads the chart's files (basic users, roles,
  session pod options), and the shell's banner knows the single-pod role
  (`KUBE_TERM_SHARED_ROLE`).
- New front settings, all optional: `KUBE_TERM_BASIC_USERS_FILE`,
  `KUBE_TERM_ROLES_FILE`, `KUBE_TERM_SESSION_POD_FILE`.

## Upgrading to the hardening version

- Rebuild the image (front) and redeploy.
- **Both modes:** terminals close after 30 minutes without keyboard input
  (`KUBE_TERM_IDLE_TIMEOUT` in the base Deployment; `0s` turns it off).
  `terminal_session` events gain `ended`.
- **Per-session:** new objects: NetworkPolicy `kube-term-front` (the API
  proxy port from session pods only; port 8080 open) and ResourceQuota
  `kube-term` (60 pods, 70 Secrets). Caps on session pods: 50 in all, 3 per
  person (`KUBE_TERM_MAX_SESSION_PODS`, `..._PER_USER`).
  If your namespace runs an Istio sidecar or ambient mesh, check that the
  front still becomes ready under the new policy (see its comments).
- **`eks-no-imds`** now also selects session pods (and the front), so in
  per-session mode it protects the terminals it was meant for.
- The README was reorganized: the upgrade notes (this file) and the test
  record (`docs/TESTED.md`) moved out of it.

## Upgrading to the shell polish version

- Rebuild the image (profile script, `entrypoint.sh`); nothing in the
  manifests changed. Both modes get per-tab namespaces; per-session also the
  role in tab titles, prompts and banners.
- In single-pod mode the generated kubeconfig's cluster is now named
  `kube-term` (was `in-cluster`); it's regenerated in each new pod.

## Upgrading to the impersonation version

- Rebuild the image (front, profile script, `appns`), then redeploy. The
  base changes for both modes: the app-dev bindings gain the group
  `kube-term:kube-term-app-dev`, and the admission policies match it (their
  match condition is renamed `is-app-dev`). Single-pod mode behaves as before.
- Per-session: new objects (ServiceAccount `kube-term-session`, ClusterRole
  and ClusterRoleBinding `kube-term-front-impersonate`, Service
  `kube-term-api`, and on OIDC overlays ClusterRoleBinding `kube-term-devops`).
  Check the front's log for `impersonation_check` without `missing`.
- App namespaces created in single-pod mode (or before this version) bind
  kube-term's ServiceAccount only: run `appns create <ns>` again from a
  kube-term-app-dev session to add the group's binding (the namespace is
  kept).

## Upgrading to the roles-in-the-URL version

- Rebuild the image and redeploy with `MODE=per-session`. Bookmarks of
  `/terminal/` still work (the role page or the single role). Everyone logs in
  again anyway (the new front has a new signing key), which records the roles.
- The `oidc-mock-*` components now allow `kube-term-app-dev,devops`, to test
  two roles. In single-pod mode a `devops` login gets the same app-dev rights
  as everyone.
- Single-pod mode and basic login are unchanged.

## Upgrading to the per-session version

- Rebuild the image (`task image image-export`): the front has the new mode,
  and `entrypoint.sh` the session-pod way of starting ttyd.
- Single-pod mode is unchanged: `task kustomize-deploy AUTH=<auth> TLS=<tls>`.
- Per-session: `task kustomize-deploy AUTH=<auth> TLS=<tls> MODE=per-session`.
  Switching between the two with `kubectl apply` works both ways (the terminal
  container, volumes and ServiceAccount change on the Deployment).

## Upgrading to the allowed-groups version

- `OIDC_REQUIRED_GROUP` is replaced by `OIDC_ALLOWED_GROUPS`, a comma-separated
  list (e.g. `devops,project-x-dev`). The front refuses to start if the old
  variable is still set, so a stale manifest can't silently admit the wrong
  people. The `oidc-mock-*` components are updated; check any copies.
- Rebuild the image, then `task kustomize-deploy AUTH=oidc TLS=<tls>`.

## Upgrading to the curl and openssl version

- Rebuild the image (`task image image-export`) and restart:
  `kubectl -n kube-term rollout restart deploy/kube-term`.
- Both trust the system CAs only. For `https://dtk.io/...` from the terminal,
  pass the gateway CA: `curl --cacert <file>`, with the file copied in from
  ConfigMap `kube-public/dtk-ca` (readable with the app-dev role:
  `kubectl -n kube-public get cm dtk-ca -o jsonpath='{.data.ca\.crt}' > ~/dtk-ca.crt`).

## Upgrading to the k9s version

- Rebuild the image (`task image image-export`); it now runs `tools.d/40-k9s.sh`.
  Docker's cache keeps the earlier tools layer only if nothing in `tools.d`
  changed, so this build downloads all tools again.
- `task kustomize-deploy AUTH=<auth> TLS=<tls>`: the terminal container's
  memory limit goes from 512Mi to 2Gi.

## Upgrading to the terminal appearance version

- Rebuild the image (`entrypoint.sh` reads the options file), then
  `task kustomize-deploy AUTH=<auth> TLS=<tls>`.
- The terminal turns black on white. To keep ttyd's dark look, empty
  `deploy/base/terminal-options.conf` (or delete its `theme` line).

## Upgrading to the TLS modes version

- The base moved to `deploy/base/` (without route or login); you deploy an
  overlay, `deploy/overlays/<auth>-<tls>`. `task kustomize-deploy`
  takes `AUTH` (`basic`, `oidc`; default `oidc`) and `TLS` (`none`, `1way`,
  `mtls`; default `none`, like the istio add-on). **Match `TLS` to the istio
  add-on's `tls` setting.**
- `unzip-increment` doesn't delete, so remove the moved and replaced files once:
  `rm -r deploy/kustomization.yaml deploy/[0-9]*.yaml deploy/components/dtk-gateway deploy/components/oidc-mock`.
- With TLS, the issuer moved to port 8443: `https://dtk.io:8443/mock-oauth2-server/kube-term`.
  Reinstall the `istio` add-on (new 8443 listener) and the `mock-oauth2-server`
  add-on (comments only), then `task kustomize-deploy TLS=<mode>`.
- In the istio add-on, delete `gateway-template.yaml` (replaced by
  `gateway-class.yaml` and `gateway-<tls>.yaml`) and add `tls: 1way` (or
  `mtls`) to its `config.yaml` entry: the default is `none`, which removes the
  https listeners.
- No image rebuild needed.

## Upgrading to the TLS version

- **Rebuild the image**: the front has the new `OIDC_CA_FILE` option.
- **Reinstall the `istio` add-on** (with the `coredns` add-on's `import`
  change in place). It creates the gateway CA and certificate, ConfigMap
  `kube-public/dtk-ca` and the CoreDNS override; see its README.
- **Reinstall the `mock-oauth2-server` add-on**: its route now attaches to
  both listeners, so it answers on `https://dtk.io/...`.
- **Import the CA into Firefox**: `generated/dtk-ca/ca.crt` in your
  desktop-kubernetes directory (steps in the istio add-on's README, "Trusting
  the CA in Firefox").
- `task kustomize-deploy` now also runs `task trust-ca`, which copies the CA
  into ConfigMap `kube-term/kube-term-ca`. The pod waits in
  `ContainerCreating` until that ConfigMap exists.
- Browse to `https://dtk.io/terminal/`. `http://dtk.io/terminal...`
  redirects there.

## Upgrading to the OIDC version

- **Rebuild the image** (`task image && task image-export`): it now contains
  `kube-term-front`, and the entrypoint changed.
- The Service port changed from 7681 to **8080** (port-forward commands too).
- The Deployment now has two containers, `front` and `terminal`; logs and
  `kubectl exec` need `-c front` or `-c terminal`.
- `kube-term-auth` is now only used in basic mode and may be left in place.
- The `istio` add-on's CoreDNS rewrite must be in place: the front reaches the
  IdP at `dtk.io` from inside the cluster.

## Upgrading from the earlier increment 1

The earlier version bound `edit` in the kube-term namespace. `kubectl apply`
doesn't delete objects that disappeared from the manifests, so remove it once:

```sh
kubectl -n kube-term delete rolebinding kube-term-edit --ignore-not-found
kubectl -n kube-term delete networkpolicy kube-term-no-imds --ignore-not-found   # unless you enabled eks-no-imds
kubectl delete validatingadmissionpolicybinding kube-term-app-dev --ignore-not-found   # replaced by three
kubectl delete validatingadmissionpolicy kube-term-app-dev --ignore-not-found          # kube-term-app-dev-* policies
rm -f deploy/50-networkpolicy.yaml        # moved to deploy/components/eks-no-imds/
```

Also delete anything you installed into the kube-term namespace while testing
(e.g. `helm -n kube-term uninstall demo`): that namespace now enforces the
`restricted` Pod Security level.
