# Operations and sizing

<!--
Stub. "To document" lists what this page should cover, as input for the
page's text. "Material from the old README" is the README's former text on
this subject, moved here as source material; delete it once the page is
written.
-->

## To document

- Sizing per session pod (requests, limits, `$HOME`, `/tmp`) and the front
- Capacity: `maxPods` × requests; the quota; `maxPodsPerUser`
- API server load: all session traffic through the front (API Priority and Fairness)
- Image pulls: first pull per node; pre-pulling; pinning versions
- Restarts and upgrades: every session ends; when the front restarts itself (config/secret checksums) and when it doesn't (`existingSecret`)
- Changing settings on a running install (`helm upgrade --reuse-values --set ...`)
- Single-pod sizing (shared memory limit)
- Monitoring: front logs, pod counts, session events
- Backup/restore: nothing to back up (no state); what is lost on restart
- Uninstall and cleanup

## Material from the old README

Session pods: requests 50m CPU and 128Mi, limit 1Gi (enough for k9s); `$HOME`
up to 1Gi (`sessionPod.*` in the chart); restricted Pod Security;
`restartPolicy: Never`.

### Sizing

Per-session mode, per session pod: requests 50m CPU and 128Mi memory, limit
1Gi (k9s on a busy cluster takes 100-300Mi; shells and kubectl little).
`$HOME` up to 1Gi and `/tmp` up to 256Mi, on the node's disk (emptyDir). A pod
starts in a few seconds once the image is on the node; the first pull of the
image on a node (k9s alone is about 140MB of it) takes longer, so pre-pull it
on large clusters.

- **Capacity:** `perSession.maxPods` × the requests must fit the
  nodes the pods may land on: 50 pods request 2.5 CPU and 6.4Gi. The
  ResourceQuota (`perSession.quota.pods`) must stay above the cap plus the
  front (the chart checks).
- **The front:** one replica (sessions are in its memory), requests 10m and
  32Mi, limit 128Mi; it proxies bytes and holds no terminal state, so 50
  sessions don't need more. A restart ends every session.
- **API traffic:** every kubectl call from a session goes through the front
  to the API server, as the front's ServiceAccount (API Priority and
  Fairness counts it as one client). k9s polls: many open k9s windows are a
  steady load; watch the API server's metrics for `kube-term-front` if
  sessions grow.

Single-pod mode: one pod, terminal container limit 2Gi shared by everyone
(`terminal.resources`; raise it for many concurrent k9s users; exceeding it
ends every session).
