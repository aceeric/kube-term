# Terminal appearance and k9s

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- `clientOptions`: fonts, size, theme, cursor, scrollback, renderer, `extra`
- The default theme (black on white, WCAG contrast) and switching to dark (and k9s's skin with it)
- How the options reach ttyd; what happens on a mistake
- Per-browser overrides with URL query parameters
- Fonts are the user's machine's
- k9s
  - Config and skins; `K9S_SKIN`
  - Memory per k9s; sizing `terminal.resources` / `sessionPod.resources`
  - Browser shortcuts (Ctrl+W) and the leave-site prompt
  - Features the roles block (node shell); port-forwards inside the pod
  - No update check (air-gapped sites)
  - Image size

## Material from the old README

### Terminal appearance

The chart's `clientOptions` set the browser terminal's fonts and colors: ttyd
client options, which ttyd passes to xterm.js. The default is black text on a
white background, with ttyd's other defaults kept. The keys are `fontSize`,
`fontFamily`, `theme`, `fontWeight`, `fontWeightBold`, `lineHeight`,
`letterSpacing`, `cursorStyle`, `cursorBlink`, `scrollback`,
`disableLeaveAlert` and `rendererType` (values.yaml documents each one), plus
`extra` for any other ttyd client option.

- **How it gets to ttyd.** The chart renders them into its ConfigMap (key
  `client-options`, one `key=value` per line). In single-pod mode it's mounted
  in the terminal container; in per-session mode the front copies it into each
  session pod's Secret. `image/entrypoint.sh` turns each line into
  `--client-option key=value`.
- **Changing it.** Change the values and `helm upgrade`. The front restarts
  (the ConfigMap's checksum is on its pod), which ends open sessions. No image
  rebuild needed.
- **Mistakes** are refused when rendering: the schema checks types and
  enums, and the chart refuses a `theme` that isn't JSON. `entrypoint.sh` still
  stops the terminal with a message in its log for anything that gets past
  (an unknown key, an `=` inside a value, which ttyd would cut off).
- **Value types.** ttyd reads a value as JSON when it can (numbers,
  `true`/`false`, the `theme` object), otherwise as a string. A string that
  starts like a number needs JSON quotes: `fontFamily: '"0xProto,monospace"'`.
- **Fonts** must be installed on each user's machine: the browser draws the
  text.
- **The theme** sets the cursor, the selection color (xterm's default is
  invisible on white) and all 16 ANSI colors, because ttyd's palette is meant
  for a dark background. Every text color has at least 4.5:1 contrast on white.
- **Per user**, URL query parameters override the values for that browser, e.g.
  `https://dtk.io/terminal/?fontSize=18` or
  `?theme={"background":"#000000","foreground":"#ffffff"}`. Logging in drops
  the query string, so such a bookmark takes effect once you have a session.

### k9s

k9s (`k9s` in any terminal) is installed from its GitHub release, with the
skins (color schemes) from the same tag in `/usr/local/share/k9s/skins`. It
uses the same kubeconfig as kubectl, so it can see and do exactly what the
terminal's role allows; nothing more.

- **Config.** At the first login after the pod starts, the profile copies
  `k9s-config.yaml` to `~/.config/k9s/config.yaml` and the skins to
  `~/.config/k9s/skins/` (k9s reads skins only from there). The config picks
  the `one-light` skin, to match the white terminal, and turns off k9s's check
  for a newer version (a call to api.github.com). Like everything in `$HOME`,
  it's shared by all sessions and lost when the pod restarts.
- **Another skin** for one run: `K9S_SKIN=dracula k9s` (any file name in
  `~/.config/k9s/skins`, without `.yaml`). The profile sets
  `COLORTERM=truecolor` so skins show their exact colors.
- **Browser shortcuts.** Some k9s keys are also browser shortcuts. **Ctrl+W**
  toggles wide columns in k9s but closes the browser tab; the "leave site?"
  prompt (`disableLeaveAlert=false`, the default) catches it, so keep that
  setting if users run k9s.
- **Features the role blocks.** k9s's node shell (a privileged pod on a node)
  is off by default in k9s, and RBAC and Pod Security would refuse the pod
  anyway. Port-forwards listen inside the kube-term pod, so browsers can't
  reach them.
- **Memory.** Each running k9s keeps watches and caches, typically 100-300Mi
  on a busy cluster. In single-pod mode all sessions share the terminal
  container (`terminal.resources`, limit 2Gi): if it's exceeded the container
  is killed and every session ends. In per-session mode each pod has its own
  limit (`sessionPod.resources`, 1Gi).
- **Image size.** The k9s binary is about 140MB, more than kubectl and helm
  together; the image roughly doubles.

#### Installation considerations

- k9s adds about 140MB to the image: a one-time pull per node.
- Memory: size `terminal.resources` (single pod) for the number of concurrent
  k9s users (100-300Mi each on a busy cluster, plus the shells), or
  `sessionPod.resources` per session.
- Light terminal theme: k9s's default skin assumes a dark terminal; the image
  defaults to `one-light`. If the chart's terminal theme is changed to dark,
  change the k9s skin too.
- Keep `disableLeaveAlert=false` so Ctrl+W in k9s doesn't silently close the
  tab.
- k9s's update check is off, so air-gapped sites see no delays or errors from
  it.
- k9s's privileged features (node shell) stay blocked by appDev RBAC and
  Pod Security; port-forwards stay inside the pod.
- License: Apache 2.0 (the binary and the skins; `LICENSE` is installed next
  to the skins).
