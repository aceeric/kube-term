Before proceeding - the formal name for the capability is "kube-term" so use that as the base dir for archive files and rename all occurrences of web-terminal to kube-term.

Next please create four new tasks to facilitate iterative development

New task unzip-increment:
  accept a command line arg being the name of a tar.gz - unzip skipping the first segment into the current working directory

New task image-export:
  docker tag kube-term:latest ghcr.io/aceeric/kube-term:latest
  docker save ghcr.io/aceeric/kube-term:latest -o kube-term-latest.tar
  sudo mv kube-term-latest.tar /var/lib/ociregistry/preload/

New task kustomize-deploy:
  kubectl kustomize deploy | kubectl apply -f -

New task admin-creds:
  kubectl -n web-terminal create secret generic web-terminal-auth \
    --from-literal=credential="admin:$(openssl rand -hex 16)"
  PASS=$(kubectl -n web-terminal get secret web-terminal-auth -o jsonpath='{.data.credential}' | base64 -d; echo)
  echo "admin pass = $PASS"


admin:3a9680343b2a0015e3e23d3488c5c18f
