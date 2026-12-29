{{/* Labels of what is ours: (dict "root" $ "role" "gateway"). */}}
{{- define "aiops.labels" -}}
{{ include "aiops.selector" . }}
app.kubernetes.io/part-of: aiops
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .root.Chart.Name .root.Chart.Version }}
{{- end }}

{{- define "aiops.selector" -}}
app.kubernetes.io/name: {{ .role }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
{{- end }}

{{/* Annotations of a pod of ours: (dict "root" $ "own" (dict "aiops/patch" "…")). The site's
podAnnotations go on every pod; the chart's own win a clash, so a site cannot still the
rollout that a changed patch or configuration asks for. Nothing where both are empty. */}}
{{- define "aiops.podAnnotations" -}}
{{- $own := .own | default dict }}
{{- $all := mergeOverwrite (deepCopy (.root.Values.podAnnotations | default dict)) $own }}
{{- if $all }}
annotations: {{ toYaml $all | nindent 2 }}
{{- end }}
{{- end }}

{{- define "aiops.podSecurity" -}}
runAsNonRoot: true
runAsUser: {{ . }}
runAsGroup: {{ . }}
fsGroup: {{ . }}
seccompProfile: {type: RuntimeDefault}
{{- end }}

{{- define "aiops.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities: {drop: [ALL]}
{{- end }}

{{- define "aiops.placement" -}}
{{- with .nodeSelector }}
nodeSelector: {{ toYaml . | nindent 2 }}
{{- end }}
{{- with .tolerations }}
tolerations: {{ toYaml . | nindent 2 }}
{{- end }}
{{- with .affinity }}
affinity: {{ toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{/* The Secret of the site with the key of the model, empty where the values name none. The values of an
older release have no apiKey, and checks.yaml refuses what is no map. */}}
{{- define "aiops.modelSecret" -}}
{{- with .Values.kernel.model.apiKey }}{{ if kindIs "map" . }}{{ .secret }}{{ end }}{{ end }}
{{- end }}

{{- define "aiops.claim" -}}
accessModes: [ReadWriteOnce]
{{- with .storageClass }}
storageClassName: {{ . }}
{{- end }}
resources: {requests: {storage: {{ .size }}}}
{{- end }}

{{/* The peers that an egress fence always lets through: the names of the cluster. */}}
{{- define "aiops.dns" -}}
- to: [{namespaceSelector: {}, podSelector: {matchLabels: {k8s-app: kube-dns}}}]
  ports: [{protocol: UDP, port: 53}, {protocol: TCP, port: 53}]
{{- end }}

{{/* Any address outside of the cluster, and no link-local one. */}}
{{- define "aiops.outside" -}}
- to: [{ipBlock: {cidr: 0.0.0.0/0, except: {{ toJson (append .Values.networkPolicy.clusterRanges "169.254.0.0/16") }}}}]
{{- end }}

{{/* A quantity of memory in KiB, 0 for a form that this does not read. */}}
{{- define "aiops.kib" -}}
{{- $q := . | toString }}
{{- if hasSuffix "Gi" $q }}{{ mulf (trimSuffix "Gi" $q | float64) 1048576 | int64 }}
{{- else if hasSuffix "Mi" $q }}{{ mulf (trimSuffix "Mi" $q | float64) 1024 | int64 }}
{{- else }}0{{ end }}
{{- end }}

{{/* The configuration of the alert router for a tenant that has none of its own: the page path of the
platform goes to the operator, and nothing else goes anywhere. A receiver that names a Secret has the
whole of it there. */}}
{{- define "aiops.alertRouter" -}}
{{- $r := .Values.platformHealth.receiver -}}
route:
  receiver: nobody
  routes:
    - receiver: {{ ternary "nobody" "platform-health" (eq (toString $r) "none") }}
      matchers: ['rule_group="platform-page-path"']
      group_by: [alertname, key]
      group_wait: 30s
      group_interval: 5m
      repeat_interval: 1h
receivers:
  - name: nobody
  {{- if kindIs "map" $r }}
  - name: platform-health
    {{- with $r.webhook }}
    webhook_configs: [{url: {{ .url | quote }}, send_resolved: true, max_alerts: 50}]
    {{- end }}
    {{- with $r.email }}
    email_configs: [{to: {{ .to | quote }}, from: {{ .from | quote }}, smarthost: {{ .smarthost | quote }}, send_resolved: true{{ if .username }}, auth_username: {{ .username | quote }}, auth_password: {{ .password | quote }}{{ end }}}]
    {{- end }}
  {{- end }}
{{- end }}
