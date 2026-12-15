# kube-term

![Version](https://img.shields.io/github/v/tag/aceeric/kube-term?label=Version&style=rounded-square)
[![Unit tests](https://github.com/aceeric/kube-term/actions/workflows/unit-test.yml/badge.svg)](https://github.com/aceeric/kube-term/actions/workflows/unit-test.yml)
[![Go Vuln Check](https://github.com/aceeric/kube-term/actions/workflows/vulncheck.yml/badge.svg)](https://github.com/aceeric/kube-term/actions/workflows/vulncheck.yml)
[![Artifact HUB](https://img.shields.io/endpoint?url=https://artifacthub.io/badge/repository/kube-term)](https://artifacthub.io/packages/search?repo=kube-term)
![coverage](https://raw.githubusercontent.com/aceeric/kube-term/badges/.badges/main/coverage.svg)

<!--
Stub. Bullet points for the README's three sections; the documentation
itself is in docs/ (mkdocs). Everything the README used to say is now under
docs/docs/, in "Material from the old README" sections.
-->

# = UNDER DEVELOPMENT - NOT RELEASED =

## Introduction

- A browser terminal in the Kubernetes cluster: `kubectl`, `helm`, `k9s`, `curl` and `openssl`, behind the cluster's Gateway at `/terminal/`
- Users log in with OIDC (their IdP groups become roles) or basic auth
- Per-session mode (default): a pod per person and role, acting in Kubernetes as that role, with the person's name in the audit log
- Single-pod mode: one shared terminal pod and one role for everyone
- appDev roles read the cluster and fully control only their own namespaces; devops roles are cluster-admin
- Installed with a Helm chart (`charts/kube-term`)
- Documentation: the mkdocs site in `docs/` (link to the published site)

## Goals of the project

- Give app teams cluster access for supporting their applications without kubeconfigs, credentials or tools on their machines
- Least privilege by default: read everywhere except Secrets, write only in a team's own namespaces, enforced by RBAC and admission policies
- Attribute every action to a person (per-session mode) while RBAC stays group-based
- No standing credentials in terminals: session pods get a short-lived token valid only through kube-term
- Fit enterprise sites: OIDC (Keycloak), Gateway API, TLS at the gateway, private CAs, air-gapped image builds
- Simple to operate: one image, one chart, no state to back up, works with Argo CD

## Quick start

- Prerequisites in one line each: Kubernetes 1.30+, a Gateway, an OIDC client (or basic auth)
- A minimal values file (OIDC, one appDev group and one devops group)
- `helm install kube-term charts/kube-term -n kube-term --create-namespace -f values.yaml [--set-file auth.oidc.tls.ca=ca.crt]`
- Browse to `<externalUrl>/terminal/`, log in, try `kubectl auth whoami` and `appns create <namespace>`
- Without an IdP: the basic-auth example and port-forward
- Next: links to Install, Using kube-term, Roles and RBAC
