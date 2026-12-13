# Final mods

1. Automation

Please preserve all current tasks in Taskfile.yml. Add the following using https://github.com/aceeric/ociregistry Taskfile.yml as the model:

- bump-chart
- coverage
- helm-artifacthub
- helm-docs
- helm-package
- helm-push
- image-archive
- release-binaries
- release-notes
- test
- update-modules
- vet
- vulncheck

2. Project structure

Please restructure the project into the following tree structure. If there are any risks or problems please ask for clarification first:

```text
(repo root)
├── docs
│   ├──docs
│   │   ├── to-be-determined-1.md
│   │   ├── to-be-determined-n.md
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
├── charts
│   ├── kube-term
│   │   └── templates
│   │       ├── from ./deploy
│   │       └── ...
│   ├── Chart.yaml
│   ├── values.yaml
│   ├── README.md.gotmpl
│   └── .helmignore
├── Taskfile.md
├── LICENSE
├── README.md
├── test
│   └── verify-role.sh
├── release-notes
│   └── 1.0.0.md
└── CHANGELOG.md
```

## Helm chart

MERGE WITH /home/eace/projects/kube-term/TEMP/helm.md

```yaml
kube-
ingress
mode
tls
ca
certs

# Roles are interpolated into a ConfigMap which is mounted by the kube-front Deployment. The roles determine the supported incoming group names
# and maps those group names to the supported kube-front RBACs.
roles:
  - rolename: appdev
    rbac: appdev
    namespaces:
      - appdev1
      - appdev2
      - appdev3
  - rolename: devops
    rbac: clusterAdmin
```

## Documentation

1. Please generate mkdocs documentation. use the docs directory from https://github.com/aceeric/ociregistry as the model.

intro.md  - Purpose of kube-term
design.md - the design
rbac.md   - How the rbac works
auth.md   - Basic auth and OICD IdP integration
install   - How to install - locally (with task) and via Helm







