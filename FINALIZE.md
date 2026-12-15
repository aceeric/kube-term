# Final mods

## Setup on your side:

- Secrets:
  - MY_TOKEN, for the coverage badge push (same as ociregistry).
  - ghcr.io needs no secret: the workflows log in with their own token and packages: write.
- After the first release: make the kube-term and charts/kube-term packages public on ghcr.io. They start private.
- Pages: serve from the gh-pages branch.
- Artifact Hub: register the repository, put its ID in charts/artifacthub-repo.yml (currently a placeholder),
  and run task chart-artifacthub. The badge URL assumes the repository is named kube-term there.
- First release: until CHANGELOG.md has a ## 1.0.0 section, the preflight check will stop a 1.0.0 tag.

# TODO

1. jq and yq to tools.d
