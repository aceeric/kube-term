# kube-term: increment 1

A browser terminal running in a pod, with `kubectl` and `helm`. This increment
is the smallest working version: one pod, basic auth, reached with
`kubectl port-forward`.

```
browser ──http://localhost:7681──▶ kubectl port-forward ──▶ Service ──▶ Pod
                                                                        tini
                                                                         └─ ttyd (basic auth)
                                                                             └─ bash --login  (one per browser tab)
                                                                                 └─ kubectl / helm ──▶ API server
                                                                                    (in-cluster config, pod's ServiceAccount)
```

## Layout

```
Taskfile.yml                    build, export, deploy and credential tasks (`task` lists them)
Dockerfile                      two stages: download tools, then a small Alpine runtime
tools.d/
  _common.bash                  helpers: arch detection, version lookup, sha256 check
  10-kubectl.sh                 one script per tool, run in number order
  20-helm.sh
  30-ttyd.sh
entrypoint.sh                   starts ttyd
rootfs/etc/profile.d/kube-term.sh   completion, `k` alias, prompt, login banner
deploy/                         kustomize directory
  kustomization.yaml            resource list + image name/tag
  00-namespace.yaml
  10-rbac.yaml                  ServiceAccount + RoleBinding to "edit" in its own namespace
  20-deployment.yaml
  30-service.yaml
```

### How tools are installed

Like `devbox-alma10/tools.d`, each tool is a self-contained numbered script, and
adding a tool means adding a script. Two differences, both to keep the image small:

- **Versions are looked up with `git ls-remote --tags`**, as in the devbox, so
  there are no GitHub API calls and no API rate limit.
- **Official release binaries are downloaded and sha256-verified** instead of
  built from source. Building kubectl from source in an image build needs the Go
  toolchain and a multi-GB clone. kubectl comes from `dl.k8s.io`, helm from
  `get.helm.sh`, and ttyd from its GitHub release (a plain download URL, not
  the API).

Everything happens in the first build stage, so `git`, `curl` and the downloads
never reach the final image.

Version build args (empty = newest stable):

| Arg | Example | Meaning |
|---|---|---|
| `KUBECTL_VERSION` | `1.35` | newest 1.35.x |
| `HELM_VERSION` | `4.3.2` | exactly that version |
| `TTYD_VERSION` | `1.7.7` | (ttyd tags have no `v`) |
| `ALPINE_VERSION` | `3.24` | base image tag |

**Pin `KUBECTL_VERSION` to your cluster's minor version.** kubectl is supported
within one minor version of the API server, and "newest" may be ahead of your
cluster.

Docker caches the tools layer. When nothing is pinned, a rebuild will not pick
up new releases until you change an arg or build with `--no-cache`.

### Why Alpine

It's the smallest base image that still has a package manager. Increment 2's
tools are each one `apk add` away: `jq`, `yq`, `vim`/`nano`, `less`, `curl`,
`git`, `openssl`. kubectl, helm and ttyd are static binaries, so musl libc
doesn't matter for them. If you need a RHEL-family base for compliance, swap both
`FROM` lines for `ubi9/ubi-minimal` or `almalinux:10-minimal` and change `apk
add` to `microdnf install`. The tools.d scripts need no changes.

## Build

The image is `ghcr.io/aceeric/kube-term:latest`. Build it with [Task](https://taskfile.dev):

```sh
task                              # list tasks
task vartest                      # show the image tag and tool versions it will use
task image KUBECTL_VERSION=1.35   # build and tag locally (nothing is pushed)
```

Every var in the Taskfile can be overridden the same way, e.g. `task image
TAG=v0.1.0`. If you change `REGISTRY`, `ORG` or `TAG`, change `images:` in
`deploy/kustomization.yaml` to match. `VERSION` (from `git describe`) is
recorded as an image label, not used as the tag.

Without Task, the equivalent is:

```sh
docker build -t ghcr.io/aceeric/kube-term:latest --build-arg KUBECTL_VERSION=1.35 .
```

For a quick check without a cluster (kubectl will have nothing to talk to, but
the terminal, auth and shell work):

```sh
docker run --rm -p 7681:7681 -e TTYD_CREDENTIAL=admin:test \
  --read-only --tmpfs /tmp --tmpfs /home/terminal:uid=1000,gid=1000 \
  ghcr.io/aceeric/kube-term:latest
# browse http://localhost:7681, log in as admin / test
```

The image isn't pushed yet. `task image-export` saves it to a tar and moves it
to `/var/lib/ociregistry/preload/` (with sudo), so your local ociregistry can
serve it as `ghcr.io/aceeric/kube-term:latest`. The Deployment uses
`imagePullPolicy: IfNotPresent`. (On kind you could instead use
`kind load docker-image ghcr.io/aceeric/kube-term:latest`.)

## Development loop

```sh
task unzip-increment -- kube-term-increment-1.tar.gz   # unpack a new increment over this directory
task image KUBECTL_VERSION=1.35                         # build ghcr.io/aceeric/kube-term:latest
task image-export                                       # hand it to the ociregistry preload dir
task kustomize-deploy                                   # apply deploy/
task admin-creds                                        # create the login Secret if missing, print the password
kubectl -n kube-term rollout restart deploy/kube-term   # pick up a rebuilt :latest image
```

`unzip-increment` drops the archive's top-level `kube-term/` folder, so run it
from the project directory. It overwrites files that are in the archive and
leaves any other files alone; it never deletes.

## Deploy

`deploy/` is a kustomize directory. `kustomization.yaml` lists the manifests
and sets the image (the Deployment says just `kube-term`; kustomize replaces it
with `ghcr.io/aceeric/kube-term:latest`).

```sh
kubectl kustomize deploy          # optional: look at what will be applied
task kustomize-deploy             # = kubectl kustomize deploy | kubectl apply -f -
task admin-creds
kubectl -n kube-term rollout status deploy/kube-term
```

The login Secret (`kube-term-auth`, value `admin:<random hex>`) is created by
`task admin-creds`, not kept in `deploy/`, so the password is never in a file.
Until it exists the pod waits in `CreateContainerConfigError`, then starts on
its own. Re-running either task later leaves the Secret alone. To rotate the
password, delete the Secret, run `task admin-creds` again, then restart the
Deployment (the pod reads the Secret only at startup).

## Test

```sh
task admin-creds                  # prints the password again

kubectl -n kube-term port-forward svc/kube-term 7681:7681
```

Browse to **http://localhost:7681** and log in. In the terminal:

```sh
kubectl auth whoami                          # system:serviceaccount:kube-term:kube-term
kubectl get pods                             # works: namespace comes from the pod
kubectl auth can-i create deployments        # yes
kubectl auth can-i create rolebindings       # no  ("edit" can't grant RBAC)
kubectl get nodes                            # Forbidden: no cluster-wide access

# heredoc + helm
helm create demo
cat <<EOF > demo-values.yaml
replicaCount: 1
service:
  type: ClusterIP
EOF
helm install demo ./demo --values demo-values.yaml
helm list                                    # NAMESPACE column shows kube-term
kubectl get pods
helm uninstall demo
```

Also try:
- A second browser tab gets a **separate** shell, but files are shared: both
  shells see the same `$HOME`.
- `kubectl -n kube-term rollout restart deploy/kube-term`, then reconnect.
  `demo-values.yaml` is gone because `$HOME` is an `emptyDir`.
- `curl -i http://localhost:7681/` with no credentials returns `401`.

## What was tested before delivery

I couldn't build the image here: the sandbox has no Docker daemon and blocks
`dl.k8s.io`, `get.helm.sh` and Docker Hub. These parts were checked:

- Version lookup through `git ls-remote` for all three tools, including the
  `X.Y` → newest patch form and a clear error for a version that doesn't exist.
- `30-ttyd.sh` end to end: download, sha256 check, install.
- `entrypoint.sh` with that ttyd binary. No credentials → 401, wrong password →
  401, right password → 200. A WebSocket session ran a heredoc and read the file
  back, and a WebSocket from a foreign Origin was rejected.
- Shell syntax of every script, and YAML parsing of every manifest.
- In the client-go and helm source: with no kubeconfig, both default to the
  pod's own namespace.

Not yet run: `10-kubectl.sh` and `20-helm.sh` downloads, the Docker build
itself, `task` itself and `kubectl kustomize` (the Taskfile and
kustomization were only YAML-parsed), and the deployment on a cluster.

## Known limitations (on purpose, fixed in later increments)

| Limitation | Why it matters | Fixed by |
|---|---|---|
| One shared credential | No per-user identity, no audit trail | Gateway auth, then OIDC |
| Terminal users can read the credential (`ps` shows ttyd's arguments) | Anyone in the terminal can hand it out | Auth moves to the Gateway; ttyd trusts a header (`--auth-header`) |
| Everyone acts as one ServiceAccount | RBAC can't tell users apart | Impersonation from OIDC groups |
| Users can `kubectl delete` the terminal itself | Same namespace, same `edit` rights | Separate target namespace(s) |
| Shared `$HOME`, lost on restart | Users see each other's files | Per-user pods, or a PVC |
| No TLS | Port-forward only, for now | HTTPRoute + Gateway TLS |
