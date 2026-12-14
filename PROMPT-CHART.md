======
CLAUDE
======

I'll start with the front changes, then the chart. First, the front's current
basic-auth and configuration code:

Now the front changes: several basic users with their own roles, per-role
namespaces, and session-pod scheduling options, each read from a JSON file the
chart will mount.

Front builds and the existing tests pass. Now tests for the new files:

One race-detector run failed and the next three passed, so something is flaky.
I'll hunt it in the background while I build the chart.

The sandbox has no `helm` binary, so before writing templates I need a way to
render them. Checking which Go module sources are reachable:

The Go module proxy is blocked, but GitHub is reachable, so I'll fetch sprig
(Helm's template functions) and the YAML library from their GitHub mirrors:

The renderer builds. Now let me review the kustomize manifests I'll translate
into templates:

I have what I need. Writing the chart templates, starting with the helpers and
validation:

Now the Deployment, config files, and Services:

Now RBAC, admission policies, network policies and the quota:

The race-detector hunt came back clean: six more runs, no failures. I'll keep an
eye out for it. Now a first render of the chart:

Rendering works. Next: NOTES.txt and the values schema.

Now the chart test driver. It lives in the repo (`test/chart/`) and runs with
real `helm template` or, here, my renderer:

All 7 render cases and 34 refusals pass. Next, the shell banner in single-pod
mode, which still assumes the appDev role:

Single-pod banners now match each role. Next, the remaining chart files:
`.helmignore`, a Kubernetes version floor (the admission policies need 1.30+),
and Taskfile tasks.

Example values for trying the chart on dtk, mirroring the kustomize OIDC setup:

The chart renders on the dtk examples and passes schema checks. One fix: `task
trust-ca` needs the namespace, so it runs after the install. Then the
bullet-point README template:

I'll add a Pod Security `restricted` check to the test driver, covering the
chart's Deployment and the session pod the front builds:

The tests catch all three deliberate breakages. Now the repo docs:

The Helm chart is in `charts/kube-term`, with the front changes it needs, in
`kube-term-chart.tar.gz`. None of it has been run with real `helm` or on a
cluster yet. There's no helm binary here, so I rendered the chart with a
stand-in built from Helm's template function library (sprig) and its YAML
library.

**Please run first:** `task chart-lint` and `task chart-test` (both use real
`helm`), then rebuild the image and try `task chart-install
VALUES=test/chart/dtk-oidc-session.yaml` followed by `task trust-ca`. There's
also a basic-auth example (`test/chart/dtk-basic-session.yaml`).

**The chart:**
- **Roles and rights:** RBAC, the impersonation list and the admission policies
  are all generated from `auth.oidc.groups` or `auth.basic.users`, so they can't
  drift apart.
- **Per-role namespaces:** each appDev role can only create, bind and delete its
  own namespaces.
- **Basic-auth users** are each their own role, with group
  `kube-term:user-<name>`.
- **`values.schema.json`** refuses unknown keys (including the dropped
  `auth.none`, `insecure` and `clusterAdmin`) and wrong types. The templates
  refuse inconsistent combinations, each with a message saying what to fix.
- **`README.md.gotmpl`** has the bullet points for you to write up, under these
  headings: what it is, before installing, key values, security notes,
  operations, limits. The helm-docs sections stay at the end, and the list of
  requirements you gave me was replaced by these bullets.

**Front changes** (the kustomize deploy still works unchanged):
- **Several basic-auth users,** each with their own role.
- **Per-role namespaces** for session pods.
- **Session pod scheduling settings:** resources, node selection, tolerations,
  affinity, priority, pull secrets, labels, annotations.
- **A single-pod banner for every role:** in single-pod mode the banner now
  shows the devops role (in red, as cluster-admin) and the external role
  correctly, not just appDev.

**Decisions I made that you should check:**
- **`admissionPolicies.enabled: false`** gives appDev roles read access only.
  Their rights to create namespaces and RoleBindings would otherwise reach every
  namespace.
- **`kubeVersion: ">=1.30.0-0"`** was added to Chart.yaml (the admission
  policies need 1.30).
- **`sessionPod.priorityClassName`** was added to the values.
- **Kustomize and chart can't share a cluster.** Their object names overlap and
  Helm won't adopt objects it didn't create, so remove one before installing the
  other.

**Tests:** `task chart-test` renders seven cases and checks 34 inputs that must
be refused. For each case it:
- checks the values against the schema and every object against the Kubernetes
  1.34 schema;
- checks the Deployment and session pods against Pod Security `restricted`;
- evaluates the admission policies' rules for allowed and denied requests;
- feeds the rendered configuration to the front's own config loader, so a
  mismatch between chart and front fails the test.

Three deliberate breakages of the chart were each caught. The front's own tests
pass, including under the race detector.

**Intermittent failure:** one earlier race-detector run of the front's tests
failed once and I couldn't catch which test. It hasn't come back in nine runs
since, so something in the tests may be intermittent.