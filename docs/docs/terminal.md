# Terminal appearance and k9s

Kube-term uses [ttyd] to create a terminal in the browser.

## Terminal

The chart's `clientOptions` set the browser terminal's fonts and colors: [ttyd]
client options, which ttyd passes to [xterm.js]. The default is black text on a
white background, with ttyd's other defaults kept. The keys are listed below and
documented in `values.yaml`:

 - `fontSize`
 - `fontFamily`
 - `theme`
 - `fontWeight`
 - `fontWeightBold`
 - `lineHeight`
 - `letterSpacing`
 - `cursorStyle`
 - `cursorBlink`
 - `scrollback`
 - `disableLeaveAlert`
 - `rendererType`
 - `extra` (for any other ttyd client option)

The chart renders them into its ConfigMap (key `client-options`, one `key=value`
per line). In single-pod mode it's mounted in the terminal container; in
per-session mode the front copies it into each session pod's Secret.
`image/entrypoint.sh` turns each line into `--client-option key=value`.

To modify, change the values and `helm upgrade`. The front restarts (the
ConfigMap's checksum is on its pod), which ends open sessions. No image rebuild
needed.

Configuration mistakes are refused when rendering: the schema checks types and
enums, and the chart refuses a `theme` that isn't JSON. `entrypoint.sh` still
stops the terminal with a message in its log for anything that gets past (an
unknown key, an `=` inside a value, which ttyd would cut off).

[ttyd] reads a value as JSON when it can (numbers, `true`/`false`, the `theme`
object), otherwise as a string. A string that starts like a number needs JSON
quotes: `fontFamily: '"0xProto,monospace"'`.

Fonts must be installed on each user's machine: the browser draws the text.

The theme sets the cursor, the selection color (xterm's default is invisible on
white) and all 16 ANSI colors, because ttyd's palette is meant for a dark
background. Every text color has at least 4.5:1 contrast on white.

URL query parameters override the values for that browser, e.g.
`https://dtk.io/terminal/?fontSize=18` or
`?theme={"background":"#000000","foreground":"#ffffff"}`. With OIDC in per-session
mode, put them on the role's URL (`https://dtk.io/terminal/<role>/?fontSize=18`):
the redirect from `/terminal/` to the role drops the query string. Logging in
drops it too, so such a bookmark takes effect once you have a session.

CTRL-+ and CTRL-- (ctrl plus and minus) scale the terminal font in the browser
window.

## k9s

k9s (`k9s` in any terminal) is installed from its GitHub release, with the skins
(color schemes) from the same tag in `/usr/local/share/k9s/skins`. It uses the
same kubeconfig as kubectl, so it can see and do exactly what the terminal's role
allows.

- **Config.** At the first login after the pod starts, the profile copies
  `k9s-config.yaml` from `/usr/local/share/kube-term` to
  `~/.config/k9s/config.yaml` and the skins to `~/.config/k9s/skins/` (k9s reads
  skins only from there). The config picks the chart's `clientOptions.k9sSkin`
  (default `one-light`, to match the white terminal; an unknown name falls back to
  it, with a message at login), and turns off k9s's check for a newer version (a
  call to api.github.com). Like everything in `$HOME`, it's shared by all sessions
  and lost when the pod restarts.
- **Another skin** for one run: `K9S_SKIN=snazzy k9s` (any file name in
  `~/.config/k9s/skins`, without `.yaml`). The profile sets `COLORTERM=truecolor`
  so skins show their exact colors.
- **Browser shortcuts.** Some k9s keys are also browser shortcuts. **Ctrl+W**
  toggles wide columns in k9s but closes the browser tab; the "leave site?" prompt
  (`disableLeaveAlert=false`, the default) catches it, so keep that setting if
  users run k9s.
- **Features the role blocks.** k9s's node shell (a privileged pod on a node) is
  off by default in k9s, and RBAC and Pod Security would refuse the pod anyway.
  Port-forwards listen inside the kube-term pod, so browsers can't reach them.
- **Memory.** Each running k9s keeps watches and caches, typically 100-300Mi on a
  busy cluster. In single-pod mode all sessions share the terminal container
  (`terminal.resources`, limit 2Gi): if it's exceeded the container is killed and
  every session ends. In per-session mode each pod has its own limit
  (`sessionPod.resources`, 1Gi).
- **Image size.** The k9s binary is about 140MB, more than kubectl and helm
  together; the image roughly doubles.

### K9s considerations

Some other things to be aware of regarding k9s:

- k9s adds about 140MB to the image (over and above kubectl, helm, and alpine
  itself).
- Configure `terminal.resources` (single pod) for the number of concurrent k9s
  users (100-300Mi **each** on a busy cluster, plus the shells), or
  `sessionPod.resources` in per-session mode.
- k9s's default skin assumes a dark terminal; kube-term starts k9s with
  `one-light`. If the chart's terminal theme is changed to dark, set
  `clientOptions.k9sSkin` to a dark skin too (e.g. `dracula`).
- The values file has `disableLeaveAlert=false` so Ctrl+W in k9s doesn't silently
  close the tab.
- k9s's update check is disabled, so air-gapped sites see no delays or errors from
  it.
- k9s's privileged features (node shell) stay blocked by appdev RBAC and Pod
  Security; port-forwards stay inside the pod.
- License: Apache 2.0 (the binary and the skins; `LICENSE` is installed next to
  the skins).

[ttyd]: https://tsl0922.github.io/ttyd/
[xterm.js]: https://xtermjs.org/
