# Final mods

## structure

First I propose the following repo structure. If there are any risks or problems please ask for clarification first:

```text
(repo root)
├── docs
│   ├──docs
│   │   ├── <to be determined later>
│   │   └── etc.
│   └── mkdocs.yml
├── front
│   ├── bin
│   │   └── appns
│   ├── rootfs (from ./rootfs)
│   ├── tools.d
│   │   ├── 10-kubectl.sh
│   │   ├── 20-helm.sh
│   │   ├── 30-ttyd.sh
│   │   ├── 40-k9s.sh
│   │   └── _common.bash
│   ├── cmd (from ./front)
│   │   ├── config.go
│   │   ├── front_test.go
│   │   └── etc...
│   ├── entrypoint.sh
│   └── Dockerfile
├── charts (already done)
├── Taskfile.md
├── LICENSE
├── README.md
├── test (already done)
├── release-notes
│   └── 1.0.0.md (empty for now)
└── CHANGELOG.md
```


1. The image should be published to ghcr.io/aceeric/kube-term
2. Please preserve all current tasks in Taskfile.yml. Add the following using https://github.com/aceeric/ociregistry Taskfile.yml as the model:

- bump-chart
- coverage - runs unit test coverage on front
- helm-artifacthub - change to run in docker: docker run -it --rm -v $(pwd):/workspace ghcr.io/oras-project/oras:v1.4.0 etc...
- helm-docs
- helm-package
- helm-push - to ghcr.io/aceeric/charts/kube-term
- release-notes
- test
- vet
- vulncheck



## Documentation

1. Please generate mkdocs documentation in docs. Use the docs directory from https://github.com/aceeric/ociregistry as the model for mkdocs. In each document, generate only bullet points with what you think should be documented. I will use the bullet points as input and write the documentation myself. Here is an initial list of document files - please recommend others.

intro.md  - Purpose of kube-term and key features
design.md - The design
rbac.md   - How the RBAC works
auth.md   - Basic auth and OICD integration
install   - How to install via Helm
