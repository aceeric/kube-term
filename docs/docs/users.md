# Using kube-term

Users access Kube-term on a configurable path that defaults to `/terminal`. E.g.:

[https://my.cluster.org/terminal]

If OIDC integration is configured then users will be redirected to the IdP to
complete the login process. For basic auth users get a username / password browser
popup.

If only a single Kube-term role is assigned to the user then they go straight into
their terminal session. This is always the case in single-pod mode.

If the mode is per-session and if the user has >1 role they get a role chooser
page. Then, once into the terminal the URL is like `/terminal/<role>/` per tab.
Tabs are bookmarkable; several roles can be side-by-side in different tabs. In the
case where the IdP returns groups that the chart installer has not mapped to
Kube-term roles, users will see "Not authorized". In this case, contact the chart
installer.

## The terminal

The terminal login banner says who you are, your role, your rights, & your
namespaces. The shell prompt also has your role and namespace; red when the role
is cluster-admin. The tab title shows the role.

## Tools

The terminal container is configured with these tools, intended to support the
main use case of cluster and app administration:

- `kubectl` (aliased to `k`)
- `helm`
- `k9s`
- `curl`
- `openssl`
- `yq`
- `jq`

## Namespaces

The terminal ships with a utility script `kns` to set the namespace context.
(`kns <Tab>` completion.) For users in the appdev role, the included `appns` CLI
can create namespaces for which the user is namespace owner. E.g.:
`appns create | delete | list`. (Meaningless for cluster admins.) Appdev users
could create their namespaces by hand but the utility creates the namespace with
mandatory pod security labels that prevent privilege escalation for the appdev
role. (An admission policy enforces the labels.)

## Your RBAC

Cluster admin (_devops_ role) can do everything. Users mapped to the _appdev_ role
have limits. All users can check their identity and rights with
`kubectl auth whoami`, `kubectl auth can-i --list -n <ns>`. Note that `-A`
(`--all-namespaces`) will likely error for appdev because the role can't read all
things in all namespaces.

Appdev can't impersonate. (`--as` is disallowed.)

Each pod has a `$HOME` directory which is lost when the pod goes. But `$HOME` is
shared between tabs of the same user + role.

There is an idle timeout (only typing counts), and login session max length. There
is a limit to the number of open terminals at one time. The error is "Too many
terminals". If you run `k9s`, you can use it to get a shell into a pod. But not
all pods have a shell so you may observe K9s to just blink / flash the page in
this case. If you can't `kubectl exec` then you can't get a shell using K9s.

You can resize the terminal fonts with CTRL PLUS and CTRL MINUS, log out with
CTRL-W, copy/paste to and from the terminal, etc.

[https://my.cluster.org/terminal]: https://my.cluster.org/terminal
