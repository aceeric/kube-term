# Prompts

Helm Options

```yaml
mode: singlePod / perSessionPods

# if k9s is enabled include the image with k9s, else include
# an image without k9s to save in-cluster resource use
k9s:
  enabled: true / false

ca:

auth:
  # if auth.none is enabled then the user runs as cluster admin.
  none:
    enabled: true
  oidc:
    enabled: true
    client_id:
    client_secret_name: # name of k8s secret with client secret
    redirect_url:
    tls:
      tls.crt: zzz
      tls.key: zzz
      ca.crt: zzz
    # If clusterAdmin is true that's exactly what it means. Ignore groups.
    # This is a valid use case for dev or ephemeral test clusters.
    clusterAdmin: true / false
    # Group names are valid with or without the slash. Match Keycloak group
    # names with or without the slash. E.g. in addition to exact match:
    # /dev1 matches dev1
    # dev1 matches /dev1
    groups:
      - name: /dev1
        namespaces:
        - appdev1
        - project-x
      - name: /dev2
        namespaces:
        - appdevs
        - project-q
      
  # passwords are generated to secrets at install time and must be provided after install
  basic:
    enabled: true
    # clusterAdmin as in oidc
    clusterAdmin: true / false
    users:
      - username: sally
        namespaces:
        - appdev1
        - project-x
      - username: bob
        namespaces:
        - appdevs
        - project-q
```
