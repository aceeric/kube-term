# Release Steps

| Step                                               | Command                                    |
|----------------------------------------------------|--------------------------------------------|
| Bump chart version                                 | `task bump-chart CHART_VERSION_NEW=n.nn.n` |
| Update CHANGELOG.md (add a `## n.nn.n` section)    | manual                                     |
| (Optional) Preview the GitHub release notes        | `task release-notes TAG=ref` (e.g. main)   |
| Commit to main                                     | manual                                     |
| Tag n.nn.n (use n.nn.n-xxx for a pre-release)      | manual                                     |
| Push main branch and tag                           | manual                                     |
| `.github/workflows/release.yml` runs automatically | github workflow                            |
