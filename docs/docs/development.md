# Development

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Repository layout
- Building the image: Taskfile tasks, build args, pinning tool versions, registry/org/tag
- How tools are installed (`image/tools.d`): version lookup, verified downloads, adding a tool
- The front: Go module in `image/cmd`, standard library only, running its tests
- The chart: lint, helm-unittest suites and kubeconform (in containers), helm-docs
- Scanning the image: `task image-scan` (Trivy in a container, from a saved tar: no Docker socket; `SCAN_IMAGE`, `TRIVY_SEVERITY`, `TRIVY_EXIT_CODE`, `TRIVY_IMAGE` pinned)
- Working on desktop-kubernetes: example values, CA file, preload registry, restarting to pick up `:latest`
- Docs: mkdocs build and preview
- Releasing: versions, changelog, release notes
  - `task bump-chart CHART_VERSION_NEW=n.n.n` (version, appVersion and the `artifacthub.io/images` tag, which Artifact Hub lists and scans: it can't detect the image because the default values are refused), a `## n.n.n` CHANGELOG section, optional `release-notes/n.n.n.md`, tag `n.n.n` (`n.n.n-xxx` for a pre-release), push
  - `task release-notes TAG=<ref>` to preview the GitHub release notes
- GitHub workflows (`.github/workflows`)
  - unit-test.yml (every push): the front's tests with the coverage badge, `chart-lint`, `chart-test`, `chart-kubeconform`
  - vulncheck.yml (every push): govulncheck on the front
  - docs.yml (push to main): mkdocs to GitHub Pages (`gh-pages` branch)
  - release.yml (version tag): preflight checks, then server.yml (multi-arch image to `ghcr.io/aceeric/kube-term:<tag>`, OCI archive) and chart.yml (`oci://ghcr.io/aceeric/charts/kube-term:<chart version>`), then the GitHub release with the archive, chart package and `SHA256SUMS`
  - Repository setup: secret `MY_TOKEN` (pushes the coverage badge to the `badges` branch); ghcr.io uses the workflow's own token; Pages from the `gh-pages` branch; make the ghcr.io packages public after the first push; Artifact Hub registration and `task chart-artifacthub` (oras in a container: `GHCR_USER`, `GHCR_TOKEN`)

## Material from the old README

### Layout

```
Taskfile.yml                    build, export, chart install/test/lint/docs, credential tasks (`task` lists them)
image/                          everything the image is built from (the build context)
  Dockerfile                    stages: download tools, build the front, a small Alpine runtime
  tools.d/
    _common.bash                helpers: arch detection, version lookup, sha256 check
    10-kubectl.sh               one script per tool, run in number order
    20-helm.sh
    30-ttyd.sh
    40-k9s.sh                   k9s, plus its bundled skins
  cmd/                          kube-term-front (Go module, standard library only) and its tests
    options.go                  the chart's files: basic users, roles, session pod options
  entrypoint.sh                 starts ttyd: loopback + --auth-header beside the front, or pod network + credential in a session pod
  bin/appns                     create/delete the app namespaces
  rootfs/etc/profile.d/kube-term.sh   kubeconfig (shared + per tab), completion, `k`/`kns`, prompt, banner, k9s config
  rootfs/usr/local/share/kube-term/k9s-config.yaml   the k9s config each pod starts with
charts/kube-term/               the Helm chart (values.yaml, values.schema.json, README.md.gotmpl for helm-docs)
charts/kube-term/tests/         helm-unittest suites and their values (task chart-test, chart-kubeconform)
test/chart/dtk-*.yaml           values for desktop-kubernetes; lint-values.yaml for task chart-lint
docs/mkdocs.yml                 the documentation site (mkdocs, Material)
docs/docs/UPGRADING.md          each version's changes and how to move to it
docs/docs/TESTED.md             what was tested before each delivery
```

#### How tools are installed

Like `devbox-alma10/tools.d`, each tool in `image/tools.d` is a self-contained numbered script, and
adding a tool means adding a script. Two differences, both to keep the image small:

- **Versions are looked up with `git ls-remote --tags`**, as in the devbox, so
  there are no GitHub API calls and no API rate limit.
- **Official release binaries are downloaded and sha256-verified** instead of
  built from source. kubectl comes from `dl.k8s.io`, helm from `get.helm.sh`,
  ttyd and k9s from their GitHub releases (plain download URLs, not the API).

Everything happens in the first build stage, so `git`, `curl` and the downloads
never reach the final image.

Version build args (empty = newest stable):

| Arg | Example | Meaning |
|---|---|---|
| `KUBECTL_VERSION` | `1.37`  | newest 1.37.x           |
| `HELM_VERSION`    | `4.3.2` | exactly that version    |
| `TTYD_VERSION`    | `1.7.7` | (ttyd tags have no `v`) |
| `K9S_VERSION`     | `0.60`  | newest 0.60.x           |
| `ALPINE_VERSION`  | `3.25`  | base image tag          |

**Pin `KUBECTL_VERSION` to your cluster's minor version.** kubectl is supported
within one minor version of the API server. Docker caches the tools layer, so
with nothing pinned a rebuild won't pick up new releases until you change an
arg or build with `--no-cache`.

`curl` and `openssl` come from Alpine's packages (the `apk add` line in the
Dockerfile's last stage), not `tools.d`: they're ordinary distribution tools
with no version to pin. Alpine is the smallest base with a package manager;
`jq`, `yq`, an editor and the like are each one `apk add` away too. For a RHEL-family base, swap both `FROM`
lines for `ubi9/ubi-minimal` or `almalinux:10-minimal` and use `microdnf install`.

### Build

```sh
task                              # list tasks
task vartest                      # show the image tag and tool versions it will use
task image KUBECTL_VERSION=1.35   # build ghcr.io/aceeric/kube-term:latest (not pushed)
task image-export                 # save it into /var/lib/ociregistry/preload/ (sudo)
```

If you change `REGISTRY`, `ORG` or `TAG`, set the chart's `image.registry`,
`image.repository` and `image.tag` to match.

### Development loop

```sh
task unzip-increment -- kube-term-increment-1.tar.gz   # unpack a new increment over this directory
task image KUBECTL_VERSION=1.35
task image-export
task chart-install VALUES=test/chart/dtk-oidc-session.yaml CA_FILE=$DTKROOT/generated/dtk-ca/ca.crt
task admin-creds                                        # basic auth only: print the users and passwords
kubectl -n kube-term rollout restart deploy/kube-term   # pick up a rebuilt :latest image
task test-front                                         # front's tests (needs Go; the image build runs them too)
task chart-test                                         # helm-unittest suites (needs docker)
task chart-kubeconform                                  # rendered manifests against the schemas (needs helm, docker)
task chart-lint
task image-scan                                         # Trivy on the image (needs docker)
```

`unzip-increment` overwrites files that are in the archive and never deletes.

If kubectl in the terminal hangs (`lookup kubernetes.default.svc: i/o timeout`,
or a dial timeout to the API server), check for a NetworkPolicy in the
kube-term namespace: `kubectl -n kube-term get networkpolicy`.
`networkPolicy.blockInstanceMetadata` is only for EKS with the VPC CNI.

See [UPGRADING.md](UPGRADING.md) for what each version changed and how to move to it.
