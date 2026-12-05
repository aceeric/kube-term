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

