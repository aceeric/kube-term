# Development

## Project structure

The main directories and files that make up Kube-term are shown below:

```text
.
├── charts
│   └── kube-term
├── docs
├── image
│   ├── bin
│   ├── cmd
│   ├── Dockerfile
│   ├── entrypoint.sh
│   ├── rootfs
│   └── tools.d
├── release-notes
├── resources
├── scripts
├── Taskfile.yml
└── test
    └── chart
```

|Item|Type|Description|
|-|-|-|
|charts/kube-term    | Dir  | The Helm chart |
|docs                | Dir  | [MkDocs] Documentation |
|image               | Dir  | Builds the single image that runs both the _front_, and _terminal_ pods / container |
|image/bin           | Dir  | Script(s) to copy to terminal pods - mainly to help AppDev's administer their owned namespaces |
|image/cmd           | Dir  | The _Front_ container go code |
|image/Dockerfile    | File | Builds the image |
|image/entrypoint.sh | File | Entrypoint for the terminal container |
|image/rootfs        | Dir  | Inits the terminal container file system (profile, etc.) |
|image/tools.d       | Dir  | Downloads, builds, installs `kubectl`, `helm`, `ttyd`, and `k9s`. Clone the pattern to add more tools |
|release-notes       | Dir  | Release Notes |
|resources           | Dir  | Images, logo, etc. |
|scripts             | Dir  | Misc. helpers |
|Taskfile.yml        | File | The project [Taskfile] (instead of Makefile) |
|test/chart          | Dir  | Supports some ancillary chart automation |

## Taskfile

The project standardizes on [Taskfile] rather than the venerable Make. So to use
the project automation in your dev environment will require you to install
**Taskfile**:

[https://taskfile.dev/docs/installation]

Once installed, to see a list of provided tasks, run `task` with no args.

## How tools are installed

The terminal container gets its tools (e.g. `kubectl`) from `image/tools.d`: each
tool is a self-contained numbered script. To add a tool, you add a script. Things
to note:

- **Versions are looked up with `git ls-remote --tags`**, so there are no GitHub
  API calls and no API rate limit.
- **Official release binaries are downloaded and sha256-verified** instead of
  built from source. kubectl comes from `dl.k8s.io`, helm from `get.helm.sh`, ttyd
  and k9s from their GitHub releases (plain download URLs, not the API).

Everything happens in the first build stage, so `git`, `curl` and the downloads
never reach the final image.

The Taskfile accepts version build args. Empty means newest stable:

| Arg | Example | Meaning |
|---|---|---|
| `KUBECTL_VERSION` | `1.37`  | newest 1.37.x           |
| `HELM_VERSION`    | `4.3.2` | exactly that version    |
| `TTYD_VERSION`    | `1.7.7` | (ttyd tags have no `v`) |
| `K9S_VERSION`     | `0.60`  | newest 0.60.x           |
| `ALPINE_VERSION`  | `3.25`  | Alpine minor of the DHI base (`dhi.io/alpine-base:3.25-dev`) |

Pin `KUBECTL_VERSION` to your cluster's minor version. `kubectl` is supported
within one minor version of the API server. Docker caches the tools layer, so with
nothing pinned a rebuild won't pick up new releases until you change an arg or
build with `--no-cache`.

The `curl` and `openssl` tools come from the base's packages (the `apk add` line
in the Dockerfile's last stage), not `tools.d`: they're ordinary distribution
tools with no version to pin.

The base is Docker Hardened Images' Alpine,
`dhi.io/alpine-base:<ALPINE_VERSION>-dev`, for both the tools stage and the
runtime stage. DHI rebuilds and patches Alpine's packages, which keeps the image's
OS-level CVEs near zero. The `-dev` variant is used because it has the shell and
`apk` that the build and a login terminal need; DHI's runtime variant has neither.
The Go build stage stays on `docker.io/library/golang` (it doesn't ship).

Pulling from `dhi.io` needs a login. Once per machine, with a Docker Hub username
and access token (read-only is enough):

```sh
DHI_USR=<user> DHI_PASS=<token> task dhi-login
```

For a RHEL-family base instead, swap both `FROM dhi.io/alpine-base` lines for
`ubi9/ubi-minimal` or `almalinux:10-minimal` and use `microdnf install`.

### Development loop

This is the dev loop that I followed when developing Kube-term. Some background:

When developing for Kubernetes you have an OCI image that you are iteratively
updating that you need your test cluster to use. The way I accomplish this is
tailored to my dev environment:

1. I run small Kubernetes clusters in VMs on my desktop.
2. I run my own caching pull-through registry [Ociregistry] as a systemd service
   on my desktop, configured to watch for container image updates in a certain
   file system directory.
3. I configure containerd in the Kubernetes dev cluster to mirror to
   _Ociregistry_.
4. I use Task to build the image and export it as a tarball to the _Ociregistry_
   watch directory. (`task image image-export`.)
5. _Ociregistry_ picks up the new image from the watch directory and caches it.
6. I configure the Front deployment image pull policy `image.pullPolicy` in the
   `values.yaml` file as `Always`.
7. So re-building and exporting the image only requires to `rollout restart` the
   Kube-term deployment to test new changes incrementally.

Since this is my dev workflow, the specific tasks supported by the `Taskfile.yml`
are optimized to implement that workflow.

Example for testing with a Mock OAuth2 IdP:

```sh
# build the image (needs docker), and export it to a .tar file for Ociregistry
task image
task image-export
# (re)install the chart
task chart-install VALUES=test/chart/dtk-oidc-session.yaml\
  CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt
# pick up a rebuilt :latest image
kubectl -n kube-term rollout restart deploy/kube-term
# tests and checks
task test-front                               # front's tests (needs Go; the image build runs them too)
task chart-test                               # helm-unittest suites (needs docker)
task chart-kubeconform                        # rendered manifests against the schemas (needs helm, docker)
task chart-lint                               # Lint chart changes
task image-scan                               # Trivy on the image (needs docker)
```

With basic auth instead (`VALUES=test/chart/dtk-basic-session.yaml`),
`task admin-creds` prints the users and passwords from the chart's Secret.

## Releasing

See `RELEASE-CHKLIST.md` in the project root.

## GitHub Workflows (`.github/workflows`)

| Workflow | When | What |
|-|-|-|
| chart.yml | Called by `release.yml` | Build and push `oci://ghcr.io/aceeric/charts/kube-term:<chart version>` |
| docs.yml | Every push to main | Runs mkdocs to GitHub Pages (`gh-pages` branch) |
| release.yml | Every version tag | Runs preflight checks, then `server.yml` and `chart.yml`, then the GitHub release with the archive, chart package and `SHA256SUMS` |
| server.yml | Called by `release.yml` | Build multi-arch image to `ghcr.io/aceeric/kube-term:<tag>`, and OCI archive. Logs in to `dhi.io` with repository secrets `DHI_USR` and `DHI_PASS` |
| unit-test.yml | Every push | Runs the front's tests with the coverage badge, `chart-lint`, `chart-test`, `chart-kubeconform` |
| vulncheck.yml | Every push | Runs govulncheck on the front |

[Taskfile]: https://taskfile.dev/
[MkDocs]: https://www.mkdocs.org/
[Ociregistry]: https://github.com/aceeric/ociregistry
[https://taskfile.dev/docs/installation]: https://taskfile.dev/docs/installation

## Testing the image

After building the image locally with `task image`, then:

```sh
docker run -it --rm --entrypoint sh ghcr.io/aceeric/kube-term:latest
```
