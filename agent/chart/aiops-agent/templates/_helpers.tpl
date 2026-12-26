{{- define "aiops-agent.labels" -}}
app.kubernetes.io/name: aiops-agent
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end }}

{{/* A hook before an install and an upgrade that leaves nothing behind once it has succeeded. */}}
{{- define "aiops-agent.hook" -}}
helm.sh/hook: pre-install,pre-upgrade
helm.sh/hook-weight: {{ . | quote }}
helm.sh/hook-delete-policy: before-hook-creation,hook-succeeded
{{- end }}

{{- define "aiops-agent.pod" -}}
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532
  seccompProfile: {type: RuntimeDefault}
{{- with .Values.ctl.pullSecrets }}
imagePullSecrets: {{ toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- define "aiops-agent.container" -}}
image: {{ .Values.ctl.image | quote }}
imagePullPolicy: {{ .Values.ctl.pullPolicy }}
env:
  - {name: AIOPS_HOME, value: /etc/aiops}
  - {name: HOME, value: /tmp}
  - {name: SSL_CERT_FILE, value: /tmp/authorities.pem}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities: {drop: [ALL]}
{{- end }}

{{/* The image aiopsctl holds no authorities of certificates (ADR-044 decision 17), so the public ones
come from the image of the agent, which each node pulls anyway. */}}
{{- define "aiops-agent.authorities" -}}
- name: authorities
  {{- $common := (index .Values "k8s-monitoring").collectorCommon.alloy.image }}
  image: {{ printf "%s@%s" .Values.ctl.authorities $common.digest | quote }}
  command: [cp, -L, /etc/ssl/certs/ca-certificates.crt, /tmp/authorities.pem]
  securityContext:
    allowPrivilegeEscalation: false
    readOnlyRootFilesystem: true
    capabilities: {drop: [ALL]}
  volumeMounts:
    - {name: tmp, mountPath: /tmp}
{{- end }}

{{/* The pods of the collectors: a DaemonSet has one on each node. */}}
{{- define "aiops-agent.pods" -}}
{{- if .Values.enrol.pods }}{{ int .Values.enrol.pods }}{{ else }}
{{- $nodes := len ((lookup "v1" "Node" "" "" | default dict).items | default list) | max 1 }}
{{- $pods := 0 }}
{{- range $name, $c := (index .Values "k8s-monitoring").collectors }}
{{- if has "daemonset" ($c.presets | default list) }}{{ $pods = add $pods $nodes }}{{ else }}{{ $pods = add $pods (dig "controller" "replicas" 1 $c) }}{{ end }}
{{- end }}
{{- $pods }}
{{- end }}
{{- end }}
