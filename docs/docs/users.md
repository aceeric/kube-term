# Using kube-term

Users access Kube-term on a configurable path that defaults to `/terminal`. E.g.:

[https://my.cluster.org/terminal]

If OIDC integration is configured then users will be redirected to the IdP to
complete the login process. For basic auth users get a username / password browser
popup.

If only a single Kube-term role is assigned to the user then they go straight into
their terminal session. This is always the case in single-pod mode.

With OIDC in per-session mode, each terminal's URL names its role:
`/terminal/<role>/`. A user with more than one role gets a role chooser page at
`/terminal/`; a user with one role is redirected straight to it. Tabs are
bookmarkable; several roles can be side-by-side in different tabs. With basic
auth, and in single-pod mode, the URL stays `/terminal/`. In the case where the
IdP returns groups that the chart installer has not mapped to Kube-term roles,
users will see "Not authorized". In this case, contact the chart installer.

## The terminal

The terminal login banner says who you are, your role, your rights, & your
namespaces. The shell prompt also has your role (`k8s` in single-pod mode) and
namespace; red when the role is cluster-admin. The tab title shows the role.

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
(`kns <Tab>` completion.) For users in the AppDev role, the included `appns` CLI
can create namespaces for which the user is namespace owner. E.g.:
`appns create | delete | list`. These CLI utils are really intended for the AppDev
role to simplify working with their namespaces. AppDev users could create their
namespaces by hand but the utility creates the namespace with mandatory pod
security labels that prevent privilege escalation for the AppDev role. (An
admission policy enforces the labels.)

## RBAC

Cluster admin (DevOps role) can do everything. Users mapped to the AppDev role
have limits. All users can check their identity and rights with
`kubectl auth whoami`, `kubectl auth can-i --list -n <ns>`. Note that `-A`
(`--all-namespaces`) will likely error for AppDev because the role can't read all
things in all namespaces to begin with.

In per-session mode no terminal can impersonate, whatever its role: kube-term
refuses `kubectl --as` and `--as-group`. To act in another role, open a terminal
in that role. In single-pod mode it's up to the shared role's RBAC: a DevOps
(cluster-admin) role can impersonate, an AppDev role cannot.

## `$HOME`

`$HOME` is lost when the pod goes. In per-session mode it's shared between the
tabs of the same user and role. In single-pod mode every user shares one `$HOME`
(because they share one terminal container.)

## Timeouts

There is an idle timeout (only typing counts), and with OIDC a maximum login
session length (values `sessionMax`), after which your terminals close. Basic auth
has no login session: the browser sends your password with every request.

In per-session mode your session pod still ends `sessionMax` plus a minute after
it started. You can reload the page to get a new session. In per-session mode
there's a limit on session pods, which is to say on roles open at once: per person
(`perSession.maxPodsPerUser`, default 3) and in total (`perSession.maxPods`,
default 50). Tabs in a role you already have open don't count. Past a limit the
page says "Too many terminals".

## K9s and `kubectl exec`

If you run `k9s`, you can use it to get a shell into a pod. But not all pods have
a shell so you may observe K9s to just blink / flash the page in this case. If you
can't `kubectl exec` then you can't get a shell using K9s.

## Misc

You can resize the terminal fonts with CTRL PLUS and CTRL MINUS, and copy/paste to
and from the terminal. CTRL-W closes the browser tab (the "leave site?" prompt
asks first); it doesn't log you out. With OIDC, log out at
`/terminal/oauth2/logout` (with the default base path). Basic auth has no logout:
close the browser.

[https://my.cluster.org/terminal]: https://my.cluster.org/terminal
