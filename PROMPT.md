# Kube-Term

What libraries or tools exist to expose a terminal session through the browser to a pod running in kubernetes? Here is the use case:

1. Pod is running in a cluster, it has kubectl and helm installed
2. Pod has ability to get a token which is entitled to the cluster
3. Pod presents a UI - a simple console
4. Pod is exposed through an HTTPRoute e.g. https://my-cluster-1.foo.bar.gov/terminal
5. User access the URL and receive a blank terminal window in the browser
6. User can run kubectl and helm commands
7. User can run shell commands - e.g.:
   ```
   cat <<EOF > somefile.yaml
   helm install somechart --values somefile.yaml
   etc..
   ```
8. Begin with basic auth
9. Plan for future OIDC integration: parse user group membership, select RBAC accordingly

## Start

Let's build it up in increments, please. I'd like to start as simple as possible to learn from the increments.
Overarching concepts

1. Cannot rely on any ingress technology, except prefer latest Gateway API

Increment one:

1. A Dockerfile and container that installs kubectl, helm, and ttyd (other tools you determine needed for this increment)
2. For tool installation consider https://github.com/aceeric/dev-tools/tree/main/devbox-alma10/tools.d which uses git clone to avoid rate limiting, and tools.d for simple expansion
3. Smallest reasonable base image - keeping in mind that later increments will want jq, yq, and other utils (e.g. small editor etc.)
4. A Deployment to run the container
5. Simplest possible auth (likely a token)
6. First test will port-forward to the container service and then browse against localhost

## Increment 2

Excellent! The next increment will be defining cluster privileges independent of any authentication mechanism. Recommend best practice user entitelment tiers just at a high level without generating any RBAC yet.

I'd like to initially tailor for our use case: there are many teams, each team has 1+ clusters and everything in a team's cluster is theirs. The teams have operational accountabilty for SLAs of their workloads in the cluster. The separation of concern is:
1. Devops manages certain helm releases and eks addons and all related resources - examples: karpenter, coredns, kube-proxy etc.
2. App teams manage other helm releases and all related resources including CRDs, Cluster Roles and Cluster Role bindings, etc. Unfortunately, Devops can't know which Cluster Role bindings an app team needs until they attempt to install the chart (e.g. kube-prometheus-stack)

Outsanding analysis. Here is where I'm landing - please evaluate:

1. Support delegating the guardrails to a validating admission policy. It places the burden on devops to guard the things that need to be guarded. Let's proceed this way for now.
2. Assume that kube-term will eventually be helm-installed (not yet though) so the admission policy can be updated by `helm upgrade --install` with a later chart version that has more labels / annotations. DevOps owns the kube-term deployment.
3. Handle guardrail-can't-guard-itself by audit alerting.
4. Some app teams use Argo - but Devops installs Argo and it is highly-entitled and we are satisfied with that - kube-term is another path into the cluster.
5. Do not rely on any other agent (e.g. Kyverno) to define the RBAC - only the kube-term (eventual) chart and kustomize today.
6. Increment 2 validating admission policy will be mostly a stub but as a test let's have it implement:
   - deny 'kubectl delete node`
   - deny impersonation or any form of privilege escalation
7. I would like simplified roles. Our environment is unique with highly privileged users at all levels and many hidden audits. The discriminating factor is user expertise - we don't want inexpert users to accidentally damage the cluster. So:
   - Role: read-only     - Read only all objects, all namespaces - no exceptions
   - Role: app-dev       - Anything not rejected by the kube-term validating admission policy
   - Role: cluster-owner - No limits (i.e. like having the admin kubeconfig - e.g. "user: admin")
8. It should be possible for the deploy directory kustomization to assign a given role at time of apply for testing

## Claude (Inc 2 resp)

Your plan holds together, and I agree with points 1–5 as written. Point 6 needs
a change: admission policy can't block impersonation at all, because
impersonation is checked before admission runs. Checking that led to two
findings worth settling before increment 2: one about the app-dev role, and one
about where kube-term keeps its cluster credential.

Point by point

1–3. Agreed. The admission policy as DevOps's guardrail fits the accountability
     split. Shipping it in the kube-term chart means helm upgrade --install is how
     protection grows. Audit alerting for the policy's own gap is proportionate to
     a guardrails-not-walls model. On EKS, that needs control-plane audit logging
     turned on, with alerts on changes to admission policies and bindings and to
     kube-term's own RBAC.

4. Agreed. One thing to state openly: the guardrails will apply to people at the
   kube-term prompt, not to Argo. Argo-driven changes go through Argo's
   identity, which you've accepted.

5. Agreed. Nothing in this design needs Kyverno or another policy engine.

6a. Denying node deletion: good, and more meaningful than it looks. With
    Karpenter, deleting a Node (or a NodeClaim) makes Karpenter drain and terminate
    the instance. That makes it a good first guardrail. NodeClaim and NodePool
    deletes are natural next additions.

6b. Impersonation can't be denied by admission policy. The API server authorizes
    impersonation while it identifies the caller, before any admission policy runs,
    so a ValidatingAdmissionPolicy never sees it. Only RBAC can block it. That
    interacts with point 7.

7. The three roles are a good fit, with two adjustments:

   - app-dev can't be a literal wildcard. If it is, it includes impersonate, and
     kubectl --as=x --as-group=system:masters is a one-line way around every
     guardrail. RBAC can't subtract from a wildcard, but app-dev can list its
     verbs instead: all resources in all API groups, with get list watch create
     update patch delete deletecollection, and no impersonate, bind, escalate,
     approve or sign. Kubernetes's own escalation rule then blocks the obvious
     bypasses with no policy needed: Binding yourself to cluster-admin fails,
     because you don't hold its wildcard verbs. Creating a role that grants
     impersonation fails. Approving your own certificate request fails.

     The cost: a chart whose own ClusterRole uses verbs: ["*"] won't install as
     app-dev. Kubernetes only treats * as covered by * (I checked the API server
     source). kube-prometheus-stack is fine, since its operator role lists verbs
     explicitly. Charts that do need * are the powerful ones, and installing
     those as cluster-owner seems right to me.

   - read-only, "no exceptions", includes two things to know about. It can read every
     Secret, including any long-lived ServiceAccount tokens stored there. And get
     permission on nodes/proxy is not a read-only permission: it reaches the kubelet
     API, which can run commands in pods. Given your audits, reading Secrets may be
     acceptable. For nodes/proxy, I'd test in increment 2 whether the admission
     policy can deny it, and if so deny it for read-only and app-dev.

8. Selecting the role at apply time: yes. One kustomize overlay per role, e.g.
   deploy/overlays/app-dev, and task kustomize-deploy ROLE=app-dev picks the
   folder. How cleanly that works depends on the next point.

The credential problem to fix now

Today the shell has the pod's ServiceAccount token mounted, and the user runs as
the same Linux user that can read it. In the eventual design, that
ServiceAccount must be able to impersonate every role group, cluster-owner
included. Any user could then read the token and run kubectl
--as-group=kube-term:cluster-owner.

The usual remedy, kubectl proxy holding the credential, doesn't solve this
either. I checked client-go: if a request already carries an Impersonate-User
header, kubectl's impersonation code passes it through unchanged, so a user's
own --as would win.

My recommendation: add a tiny auth proxy to the pod in increment 2.

- A second container holds the ServiceAccount token. The terminal container gets
  no token at all.
- The proxy strips any Impersonate-* headers from incoming requests and sets its
  own: a fixed user plus the configured role group, e.g. kube-term:app-dev.
- The shell's kubeconfig points at http://localhost:<port> with no credentials.
- It's about 100 lines of Go using only the standard library. It can be built in
  the existing tools stage and shipped in the same image.

This gives you the final architecture now:

- RBAC never changes. Three ClusterRoleBindings permanently bind the three role
  groups. The ServiceAccount can impersonate exactly those three groups, named
  explicitly.
- The admission policy matches on one group, kube-term:app-dev. The same rules
  will apply to real OIDC users later.
- Changing role at apply time changes one config value. The alternative, binding
  the ServiceAccount directly to the chosen role, leaves the old binding behind
  when you switch overlays, because kubectl apply doesn't delete. Switching from
  cluster-owner to read-only would silently keep cluster-owner.
- OIDC later only changes where the user and group come from. The proxy, RBAC
  and policy stay the same.

Remaining limits (accepted under your model)

app-dev can still get around the guardrails deliberately, in several steps. One
way: create a ServiceAccount, bind it to a role they're allowed to grant, run a
pod as that ServiceAccount and act through it. The policy applies to the person
at the prompt, not to workloads they create. Another way is a privileged pod
with node access. Under "expertise, not trust, with hidden audits" these are
audit matters, not things to engineer away. Increment 2 can still close the easy
ones cheaply: no exec, port-forward, ServiceAccount token requests or pod
creation in DevOps-labelled namespaces. Otherwise exec into Argo's or
Karpenter's pods would hand over their credentials in one step.

Proposed increment 2

- Three role ClusterRoles: read-only, app-dev with listed verbs, and
  cluster-owner. Each is bound to its kube-term:<role> group.
- The auth proxy container, plus a ServiceAccount limited to impersonating those
  three groups.
- A stub admission policy for kube-term:app-dev: deny Node deletion, and deny
  CONNECT on nodes/proxy. The test confirms whether admission actually sees that
  request.
- Three kustomize overlays and task kustomize-deploy ROLE=….
- A test checklist per role, including kubectl --as=… attempts that must fail.

Two decisions for you:

- Do you accept app-dev listing verbs, so that charts with *-verb ClusterRoles
  need cluster-owner? The alternative is giving app-dev bind and escalate and
  having the admission policy inspect every role and binding it creates. That's
  much more policy, and more ways for it to miss something.
- Should the auth proxy be part of increment 2? Alternatively, bind the
  ServiceAccount directly now and accept the stale-binding problem until OIDC.

ERIC: question on the auth proxy - what will prevent a malicious user from
      patching a different image into the auth proxy to leak the credential?

CLAUDE:

Nothing in the proxy itself prevents that. The protection has to come from
making kube-term's own namespace off-limits to everyone below cluster-owner.
That's the key requirement your question exposes, and increment 2 should include
it.

Who would gain anything

- cluster-owner: nothing. The ServiceAccount can only impersonate the three role
  groups, and cluster-owner already has full access.
- read-only: has no write access by RBAC, so it can't patch, exec or create
  anything.
- app-dev: this is the real risk. As designed so far, app-dev can update
  Deployments in every namespace, including kube-term's. Leaking the token would
  let them impersonate kube-term:cluster-owner.

Patching the image is only one of several ways in. The same credential can be
reached by:

- running exec in the proxy container and reading the token,
- requesting a new token for the kube-term ServiceAccount,
- running their own pod in the kube-term namespace as that ServiceAccount,
- patching the Deployment to mount the token into the terminal container,
- editing the config that sets the role to app-dev.

The controls

1. Treat the kube-term namespace as DevOps-owned (admission policy). Label it
   like any DevOps namespace. The policy then denies kube-term:app-dev:

   - create, update and delete of anything in it,
   - exec, attach and port-forward into its pods,
   - token requests for its ServiceAccount.

   This one rule covers every path above. It's also a good first real guardrail
   for increment 2: it protects something concrete, and you can test it from the
   kube-term prompt.

2. Isolate the containers inside the pod.

   - Mount the token only into the proxy container, as a projected volume, with
     pod-level automounting turned off.
   - Don't share the process namespace between containers (the default), and run
     the proxy as a different user from the shell. The shell then can't reach
     the proxy's files or memory.
   - Have the proxy listen on 127.0.0.1 only. Otherwise any pod in the cluster
     could reach it on the pod IP and use it as kube-term.
   - Use a short-lived projected token (expiry of 10 minutes, the minimum)
     rather than a long-lived token Secret. read-only can read every Secret, so
     no kube-term token should ever exist as one.

3. Detect what you can't prevent (audit alerts). Alert on:

   - any write in the kube-term namespace by anyone outside DevOps,
   - any change to the admission policies,
   - use of the kube-term ServiceAccount's token from an address other than the
   - kube-term pod. EKS audit records include source IPs.

What's left

   - app-dev can still delete the guardrail policy first. Its listed verbs cover
     all API groups, which includes admission policies, and RBAC can't exclude
     that group without breaking CRD installs. So app-dev could delete the
     policy, then patch kube-term. That's two deliberate steps, both caught by
     the alerts above. It's the "guardrail can't guard itself" gap you already
     chose to handle with audit alerting, but here the consequence is escalation
     rather than an accident, so make that alert a high priority.
   - Node access gets every credential on that node. app-dev can run privileged
     pods with host mounts (node-exporter needs them), and such a pod can read
     every token stored on its node: kube-term's, Argo's, Karpenter's.
     kube-term's token is no more exposed than those already are, and the short
     expiry limits how long a stolen copy is useful. If it matters, kube-term
     can run on dedicated tainted nodes. That helps only if app teams'
     privileged DaemonSets don't tolerate the taint, and many tolerate
     everything.

I'll add the protected kube-term namespace and the container isolation to
increment 2's scope.

ERIC: I'm still seeking to simplify.


Please consider the following. I propose to simplify permissioning. Let me know if you see any escalation or jailbreak risk:

- In my view the policy inversion approach introduces too much risk in the cluster for the small benefit of being able to run kubectl and helm. It could go wrong in unexpected ways after days or weeks of stable operation based on introduction of an unrelated cluster feature.
- It is safer to apply the security constraints only to the role.
- This removes some flexibility from the role - that is acceptable to me.
- Id like to have only one role: the app-dev role. Devops (cluster admin) can run kubectl externally. Read-only is overly complex.
- The goal of the tool is to allow app dev teams to support their applications
- Therefore app-dev should have:
  1. Full control for all objects in a set of namespaces. Initially, hard code these namespaces into the simple RBAC as a proof of concept
  2. Read access to all objects, all namespaces
  3. Nothing else
- By completely removing cluster-level entitlements we greatly simplify. A necessary outcome is that DevOps must install anything that operates at the cluster level (e.g. cert manager, metric-server, etc.) and DevOps must also maintain and troubleshoot those cluster-level entities.

SUNDAY

Excellent! All is working. Let's now simply enhance increment 1 with an HTTPRoute . My desktop-kubernetes distro installs nginx-gateway-fabric and a gateway by default:
```
k -n nginx-gateway get gateway dtk-gateway -oyaml | yq .spec
gatewayClassName: nginx
listeners:
  - allowedRoutes:
      namespaces:
        from: All
    name: http
    port: 80
    protocol: HTTP
```
Use this gateway or create one as needed. Note the helm charts that are available:

|NAME                 |NAMESPACE       |CHART                       |
|---------------------|----------------|----------------------------|
|cert-manager         |cert-manager    |cert-manager-v1.21.3        |
|cilium               |cilium          |cilium-1.20.4               |
|coredns              |kube-system     |coredns-1.50.4              |
|headlamp             |headlamp        |headlamp-0.46.0             |
|kube-prometheus      |kube-prometheus |kube-prometheus-stack-93.1.2|
|metrics-server       |metrics-server  |metrics-server-3.14.0       |
|nginx-gateway-fabric |nginx-gateway   |nginx-gateway-fabric-2.8.1  |
|ociregistry          |ociregistry     |ociregistry-2.1.0           |
|openebs              |openebs         |localpv-provisioner-4.6.0   |


Let's us navikt mock-oauth2-server for now.

The site environment runs istio - consisting of two charts istio-official/istio-base istio-official/istiod. Let's reproduce that here. Can you analyze the desktop-kubernetes add-on patterns in https://github.com/aceeric/desktop-kubernetes/tree/main/scripts/addons and create a new addon "istio" that does the following:

1. Install https://artifacthub.io/packages/helm/istio-official/base
2. Install https://artifacthub.io/packages/helm/istio-official/istiod
3. Create a GatewayClass istio
4. Create a Gateway on 80 and 443 (we'll continue to use 80 for now.)

If you provide that istio addon tarball I will uninstall nginx and install istio into the cluster

The istio install worked and both headlamp and kube-term run on it - thank you. Please make a note for next download to set the imagePullPolicy to Always for now in 20-deployment.yaml since we are not tagging the image. Let's now proceed with integrating OIDC using navikt/mock-oauth2-server.

Please assess feasibility:
1. Run the mock-oauth2-server as a kubernetes workload
2. Install it as a desktop-kubernetes addon in namespace mock-oauth2-server with empty config in a ConfigMap mounted at env var JSON_CONFIG_PATH
3. Reach it through HTTPRoute on dtk.io/mock-oauth2-server (if path-based routing does not work I will add mock-oauth2-server.dtk.io to /etc/hosts)
4. Create a ConfigMap in kube-term progect that configures the mock server - apply with kustomize to mock-oauth2-server namespace if possible or use separate task


The addon installs and works perfectly. Next step then is to integrate OIDC into kube-term. In the operational environment, the browser presents a PKI cert to Keycloak which extracts the CN and uses it to obtain the user and group. In the test environment here we will use the interactive login. Is it correct to say thatthe functionality will be identical either way from kube-term's perspective?

What differs, and how to keep it from mattering:

- Which claim names the user. Keycloak's sub is an internal UUID, and the
  readable name (your CN-derived username) is in preferred_username. The mock
  puts whatever you typed into sub. kube-term should read the username from a
  configurable claim (default preferred_username), and test logins should type
  it explicitly, e.g. {"preferred_username": "alice", "groups":
  ["kube-term-app-dev"]}.
- What group names look like. Keycloak's group mapper sends full paths by
  default (/kube-term-app-dev, or /team-x/app-dev for nested groups). The mock
  sends exactly what you type. Decide which form the role mapping expects, and
  type that same form in test logins. Also treat a missing groups claim as no
  groups: Keycloak may leave it out for users with no groups.
- HTTPS and a site CA. Keycloak will be on HTTPS with your organisation's
  certificates. kube-term must accept a CA bundle for its calls to the issuer.
  The mock is plain HTTP, so nothing exercises that here.
- Strictness. Keycloak checks the client secret and the registered redirect
  URIs; the mock accepts anything. A misconfigured secret or callback URL will
  pass every test here and fail on first contact with Keycloak. Use the real
  values in testing anyway, so the configuration is at least correct by
  construction.
- Token lifetimes. Keycloak's access tokens last 5 minutes by default; the
  mock's last an hour. If kube-term tied session length to token expiry,
  sessions would behave differently in the two environments. kube-term should
  set its own maximum session length and check identity only when a terminal
  session opens.
- Re-login and logout. With certificate authentication and an existing Keycloak
  session, re-login is silent: no page to click through. The mock always shows
  its form. That doesn't change kube-term's code, but it does change what a user
  sees after a session expires.

In short: the functionality will be identical as long as kube-term is written
against the standard (configurable claim names, a CA bundle, no reliance on the
mock being lenient) and test logins mimic Keycloak's claim shapes. I'll build
the OIDC increment that way, and the mock's README table of claims to type can
include the Keycloak-shaped example.


3:44 PM

Let's proceed with HTTP for the first OIDC increment. kube-term needs to optionally support HTTPS and mTLS - that can be another increment after this.

Earlier we had discussed using 