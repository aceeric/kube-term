# For packaging

## k9s

- Image size. The binary is 139 MB unpacked, more than kubectl and helm
  together, so the image roughly doubles. That's a one-time pull per node, but
  worth knowing.
- Memory. k9s keeps watches and caches per running instance, typically 100–300
  MB on a busy cluster. All terminals share the terminal container's 512 Mi
  limit, so two or three people running k9s at once could get the container
  killed for running out of memory, ending everyone's sessions. The limit should
  go up, to around 1.5–2 Gi, or become a chart value. The per-session mode
  removes this problem, since each user gets their own pod.
- Colors on the white theme. k9s's default skin assumes a dark terminal, and on
  white some of its text would be hard to read. k9s includes light skins
  (one-light, solarized-light, gruvbox-light, among 44), selected with the
  K9S_SKIN environment variable. The skin file has to be in k9s's data directory
  under $HOME. The login profile script can put it there, as it already does for
  the kubeconfig.
- Browser shortcuts. Some k9s keys are also browser shortcuts. The one to watch
  is Ctrl+W: it toggles wide columns in k9s but closes the tab in the browser.
  The "leave site?" prompt, which is on by default (disableLeaveAlert=false),
  catches this; keep it on if k9s is included. Most other k9s keys (:, /, ?,
  Esc, d, l, s) are fine.
- Writable directories. k9s writes its config, logs and screen dumps to standard
  folders under $HOME, which is already a writable emptyDir, so the read-only
  root filesystem isn't a problem. Those files disappear when the pod restarts,
  the same as shell history.
- License and air gap. k9s is Apache 2.0. The image is built where the internet
  is reachable, so the site's air gap doesn't matter.
- Consider two images - one with k9s and one without

## PKI

Helm chart needs an option to mount a CA from a ConfigMap (terraform might create the configmap.)

## Logging

- Have to enable control plane logging in EKS
- CloudWatch Logs, group /aws/eks/<cluster>/cluster, streams kube-apiserver-audit-*
- EKS's audit policy is fixed by AWS, so you can't change what it records.
  Writes are recorded with their request bodies. Example query (CloudWatch Logs
  Insights):
  ```text
  fields @timestamp, verb, objectRef.resource, objectRef.namespace, objectRef.name, responseStatus.code
  | filter user.username = "system:serviceaccount:kube-term:kube-term"
  | sort @timestamp desc
  ```
- The alert that covers the guardrails' blind spot. A ValidatingAdmissionPolicy
  can't protect itself; earlier we chose audit alerting to cover that. That's a
  CloudWatch metric filter or alarm on create, update or delete of
  validatingadmissionpolicies, validatingadmissionpolicybindings, and anything
  in the kube-term namespace, by anyone other than DevOps.


.
├── docs
│   ├──docs
│   │   ├── to-be-determined-1.md
│   │   ├── to-be-determined-n.md
│   │   └── etc.
│   └── mkdocs.yml
├── front
│   ├── bin
│   │   └── appns
│   ├── rootfs (from ./rootfs)
│   ├── tools.d
│   │   ├── 10-kubectl.sh
│   │   ├── 20-helm.sh
│   │   ├── 30-ttyd.sh
│   │   ├── 40-k9s.sh
│   │   └── _common.bash
│   ├── cmd (from ./front)
│   │   ├── config.go
│   │   ├── front_test.go
│   │   └── etc...
│   ├── entrypoint.sh
│   └── Dockerfile
├── charts
│   ├── kube-term
│   │   └── templates
│   │       ├── from ./deploy
│   │       └── ...
│   ├── Chart.yaml
│   ├── values.yaml
│   ├── README.md.gotmpl
│   └── .helmignore
├── Taskfile.md
├── LICENSE
├── README.md
├── test
│   └── verify-role.sh
├── release-notes
│   └── 1.0.0.md
└── CHANGELOG.md
