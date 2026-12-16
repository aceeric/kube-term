{{/*
Names. One install per cluster: cluster-scoped objects are named after the
release too, but the Kubernetes groups (kube-term:<role>) and the session
user (kube-term:session) are fixed.
*/}}
{{- define "kube-term.name" -}}kube-term{{- end }}

{{- define "kube-term.fullname" -}}
{{- if contains "kube-term" .Release.Name -}}
{{- .Release.Name | trunc 45 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-kube-term" .Release.Name | trunc 45 | trimSuffix "-" -}}
{{- end -}}
{{- end }}

{{- define "kube-term.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "kube-term.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kube-term
{{- end }}

{{- define "kube-term.selectorLabels" -}}
app.kubernetes.io/name: {{ include "kube-term.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "kube-term.perSession" -}}
{{- if eq .Values.mode "perSessionPods" }}true{{ end -}}
{{- end }}

{{- define "kube-term.authType" -}}
{{- if .Values.auth.oidc.enabled }}oidc{{ else }}basic{{ end -}}
{{- end }}

{{- define "kube-term.image" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion | toString -}}
{{- if .Values.image.registry -}}
{{- printf "%s/%s:%s" .Values.image.registry .Values.image.repository $tag -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end -}}
{{- end }}

{{- define "kube-term.terminalSA" -}}{{ include "kube-term.fullname" . }}{{- end }}
{{- define "kube-term.frontSA" -}}{{ include "kube-term.fullname" . }}-front{{- end }}
{{- define "kube-term.sessionSA" -}}{{ include "kube-term.fullname" . }}-session{{- end }}
{{- define "kube-term.apiService" -}}{{ include "kube-term.fullname" . }}-api{{- end }}

{{/* The impersonated session user and the group prefix (fixed). */}}
{{- define "kube-term.sessionUser" -}}kube-term:session{{- end }}
{{- define "kube-term.groupPrefix" -}}kube-term:{{- end }}

{{/*
kube-term.roles: per-session mode's roles, as JSON {"roles": [...]}, each
{role, group, type, namespaces}:
  - OIDC: a role per group (its name without a leading "/").
  - basic: a role per user, "user-<username>".
devops and external roles have no namespaces.
*/}}
{{- define "kube-term.roles" -}}
{{- $roles := list -}}
{{- $prefix := include "kube-term.groupPrefix" . -}}
{{- if .Values.auth.oidc.enabled -}}
{{- range .Values.auth.oidc.groups -}}
{{- $role := trimPrefix "/" .name -}}
{{- $ns := list -}}
{{- if eq (.role | default "") "appDev" }}{{ $ns = .namespaces | default list }}{{ end -}}
{{- $roles = append $roles (dict "role" $role "group" (printf "%s%s" $prefix $role) "type" (.role | default "") "namespaces" $ns) -}}
{{- end -}}
{{- else -}}
{{- range .Values.auth.basic.users -}}
{{- $role := printf "user-%s" .username -}}
{{- $ns := list -}}
{{- if eq (.role | default "") "appDev" }}{{ $ns = .namespaces | default list }}{{ end -}}
{{- $roles = append $roles (dict "role" $role "group" (printf "%s%s" $prefix $role) "type" (.role | default "") "namespaces" $ns) -}}
{{- end -}}
{{- end -}}
{{- toJson (dict "roles" $roles) -}}
{{- end }}

{{/* The single-pod role: auth.<type>.singlePod (namespaces only for appDev). */}}
{{- define "kube-term.singlePod" -}}
{{- $sp := .Values.auth.basic.singlePod -}}
{{- if .Values.auth.oidc.enabled }}{{ $sp = .Values.auth.oidc.singlePod }}{{ end -}}
{{- $ns := list -}}
{{- if eq ($sp.role | default "") "appDev" }}{{ $ns = ($sp.namespaces | default list) | uniq }}{{ end -}}
{{- toJson (dict "role" ($sp.role | default "") "namespaces" $ns) -}}
{{- end }}

{{/*
kube-term.subjects: who holds each kind of role, as JSON
{"appDev": [{kind, name, identity, namespaces}], "devops": [...]}, where
identity is the name admission policies see (a group, or the ServiceAccount's
username in single-pod mode).
*/}}
{{- define "kube-term.subjects" -}}
{{- $out := dict "appDev" list "devops" list -}}
{{- if include "kube-term.perSession" . -}}
{{- range (include "kube-term.roles" . | fromJson).roles -}}
{{- if hasKey $out .type -}}
{{- $s := dict "kind" "Group" "name" .group "identity" .group "namespaces" .namespaces -}}
{{- $_ := set $out .type (append (get $out .type) $s) -}}
{{- end -}}
{{- end -}}
{{- else -}}
{{- $sp := include "kube-term.singlePod" . | fromJson -}}
{{- if hasKey $out $sp.role -}}
{{- $sa := include "kube-term.terminalSA" . -}}
{{- $ns := list -}}
{{- if eq $sp.role "appDev" }}{{ $ns = $sp.namespaces }}{{ end -}}
{{- $s := dict "kind" "ServiceAccount" "name" $sa "namespace" .Release.Namespace "identity" (printf "system:serviceaccount:%s:%s" .Release.Namespace $sa) "namespaces" $ns -}}
{{- $_ := set $out $sp.role (list $s) -}}
{{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/* RBAC subject entries for a list of subjects (JSON in, YAML out). */}}
{{- define "kube-term.rbacSubjects" -}}
{{- range . }}
- kind: {{ .kind }}
  {{- if eq .kind "Group" }}
  apiGroup: rbac.authorization.k8s.io
  {{- end }}
  name: {{ .name | quote }}
  {{- if .namespace }}
  namespace: {{ .namespace }}
  {{- end }}
{{- end }}
{{- end }}

{{/* A DNS-label-safe, unique name part for a subject. */}}
{{- define "kube-term.subjectSlug" -}}
{{- $base := regexReplaceAll "[^a-z0-9-]+" (.name | lower) "-" | trimPrefix "kube-term-" | trunc 20 | trimAll "-" -}}
{{- printf "%s-%s" $base (sha256sum .name | trunc 6) -}}
{{- end }}

{{/* The client options file (name=value lines), as entrypoint.sh reads it. */}}
{{- define "kube-term.clientOptions" -}}
{{- $o := .Values.clientOptions -}}
{{- range $k := list "fontSize" "fontFamily" "fontWeight" "fontWeightBold" "lineHeight" "letterSpacing" "cursorStyle" "cursorBlink" "scrollback" "disableLeaveAlert" "rendererType" }}
{{- if hasKey $o $k }}
{{ $k }}={{ get $o $k }}
{{- end }}
{{- end }}
{{- if $o.theme }}
theme={{ $o.theme | fromJson | toJson }}
{{- end }}
{{- range $k, $v := $o.extra }}
{{ $k }}={{ if kindIs "string" $v }}{{ $v }}{{ else }}{{ toJson $v }}{{ end }}
{{- end }}
{{- end }}

{{/* Read rules (a list of {apiGroups, resources, resourceNames}) with the read verbs only. */}}
{{- define "kube-term.readRules" -}}
{{- range . }}
- apiGroups: {{ toJson .apiGroups }}
  resources: {{ toJson .resources }}
  {{- with .resourceNames }}
  resourceNames: {{ toJson . }}
  {{- end }}
  verbs: ["get", "list", "watch"]
{{- end }}
{{- end }}

{{/*
kube-term.checkReadRules: fails unless every rule in .rules is read-only and
safe (see appDev.extraReadRules in values.yaml). .where names the rules in
messages.
*/}}
{{- define "kube-term.checkReadRules" -}}
{{- $where := .where -}}
{{- range $i, $r := .rules -}}
{{- $at := printf "%s[%d]" $where $i -}}
{{- if not (kindIs "map" $r) -}}
{{- fail (printf "%s: a rule is a map with apiGroups and resources" $at) -}}
{{- end -}}
{{- range $k, $_ := $r -}}
{{- if not (has $k (list "apiGroups" "resources" "resourceNames")) -}}
{{- fail (printf "%s: %q isn't allowed: rules have apiGroups, resources and resourceNames only; the chart adds the read verbs" $at $k) -}}
{{- end -}}
{{- end -}}
{{- if or (empty $r.apiGroups) (empty $r.resources) -}}
{{- fail (printf "%s: apiGroups and resources must both be non-empty" $at) -}}
{{- end -}}
{{- if has "*" $r.apiGroups -}}
{{- fail (printf "%s: apiGroups \"*\" would include the core group (Secrets, pods/exec): name the groups" $at) -}}
{{- end -}}
{{- if has "" $r.apiGroups -}}
{{- range $r.resources -}}
{{- if or (eq . "*") (eq . "secrets") (contains "/" .) -}}
{{- fail (printf "%s: %q in the core group (\"\") isn't allowed: no \"*\", Secrets or subresources (pods/exec, nodes/proxy, ... are reachable with read verbs)" $at .) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}
