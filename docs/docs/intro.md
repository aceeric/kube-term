# Introduction

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- What kube-term is: a browser terminal running inside the cluster, with `kubectl`, `helm`, `k9s`, `curl` and `openssl`
- The problem it solves: app teams supporting their applications without local tooling, kubeconfigs or cluster credentials on their machines
- Who it's for: app teams (appDev roles), platform/DevOps (devops role), auditors or others (external roles)
- Key features
  - Login with OIDC (groups from the ID token) or basic auth
  - Two install modes: per-session pods (default) and a single shared pod
  - Roles chosen per browser tab in the URL (`/terminal/<role>/`)
  - Per-person identity in the Kubernetes audit log (per-session mode), through impersonation
  - appDev roles: read the cluster, full control of their own namespaces, nothing else
  - Per-tab namespace (`kns`), role in the tab title and prompt (red for cluster-admin)
  - Idle timeout and maximum session length
  - Installed with one Helm chart; works with Argo CD
- What it is not: not a replacement for DevOps' own cluster-admin access; not a general-purpose shell host; no persistent home directories
- A picture of the request path (browser → Gateway → front → terminal → API server)
- Where to go next: Install, Using kube-term, Design

## Material from the old README

A browser terminal in Kubernetes, with `kubectl`, `helm`, `k9s`, `curl` and
`openssl`, reached through the cluster's Gateway at `/terminal/` (or with
`kubectl port-forward`). Users log in with OIDC (or, optionally, basic auth).
Two install modes, one image:

| | Single pod | Per-session |
|---|---|---|
| Terminals run in | one shared pod | a pod per person and role, started on demand, deleted when the last terminal closes |
| Kubernetes identity | kube-term's ServiceAccount, with one role (`auth.*.singlePod`) for everyone | the role picked in the URL (`/terminal/<role>/`), one of the person's OIDC groups, impersonated by the front, with the person's name in the audit log |
| `$HOME` | shared by everyone | the person's, per role |
| Install | the Helm chart (`charts/kube-term`) with `mode: singlePod` | the same with `mode: perSessionPods` (the default) |
