# Final mods

## Github workflows

Please clone and adapt from https://github.com/aceeric/ociregistry/.github

chart.yml     - Publish the chart to ghcr.io/aceeric/charts/kube-term using the chart version as the tag
docs.yml      - Generate GitHub Pages documentation
release.yml   - ?????
server.yml    - Build and publish the OCI image to ghcr.io/aceeric/kube-term using same tag logic
unit-test.yml - Run init tests
vulncheck.yml - Run go vulncheck

Update README.md with badges: Version, Unit Tests,  Vuln Check, ArtifactHub, Unit Test Coverage


# Taskfile

1. The image should be published to ghcr.io/aceeric/kube-term
2. Please preserve all current tasks in Taskfile.yml. Add the following using https://github.com/aceeric/ociregistry/Taskfile.yml as the model:

- bump-chart
- helm-artifacthub - change to run in docker: docker run -it --rm -v $(pwd):/workspace ghcr.io/oras-project/oras:v1.4.0 etc...
- helm-package
- helm-push - to ghcr.io/aceeric/charts/kube-term
- release-notes
- test
- vet
- vulncheck

## Documentation

The next close out task is documentation. I have my own writing style. So please generate mkdocs documentation stub files in docs/docs. In each document, generate only bullet points you think should be documented by subject. I will use the bullet points as input and write the documentation myself later. Also - move content from the current README.md into current or new document files in docs/docs leaving only the following in README.md - sections and bullet points

1. Introduction
2. Goals of the project
3. Quick start

Here is an initial list of document files - please recommend others as you see fit.

intro.md    - Purpose of kube-term and key features
install.md  - How to install via Helm
users.md    - How users will use it
design.md   - The design
rbac.md     - How the RBAC works
auth.md     - Basic auth and OICD integration

## NOTES
