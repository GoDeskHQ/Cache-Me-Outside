{{- define "cmo.name" -}}
cache-me-outside
{{- end -}}

{{- define "cmo.fullname" -}}
{{- printf "%s-%s" .Release.Name "cmo" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "cmo.labels" -}}
app.kubernetes.io/name: {{ include "cmo.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: cache-me-outside
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "cmo.selector" -}}
app.kubernetes.io/name: {{ include "cmo.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "cmo.dataReplicas" -}}
{{- if eq .Values.topology "standalone" -}}
1
{{- else if eq .Values.topology "sentinel" -}}
{{ add .Values.sentinel.replicas 1 }}
{{- else if eq .Values.topology "cluster" -}}
{{ mul .Values.cluster.primaries (add .Values.cluster.replicasPerPrimary 1) }}
{{- else -}}
{{- fail "topology must be standalone, sentinel, or cluster" -}}
{{- end -}}
{{- end -}}

{{- define "cmo.headless" -}}
{{ include "cmo.fullname" . }}-data-headless
{{- end -}}

{{- define "cmo.dataPodPrefix" -}}
{{ include "cmo.fullname" . }}-data
{{- end -}}

{{- define "cmo.image" -}}
{{- printf "%s:%s" .repository .tag -}}{{- if .digest }}{{ printf "@%s" .digest }}{{- end -}}
{{- end -}}

{{/*
Credentials are mounted from the Secret as read-only files and handed to the
container by path (CMO_*_FILE). No password is placed in the pod environment.
Optional accounts whose key is absent from the Secret are skipped by the
entrypoint.
*/}}
{{- define "cmo.authFileEnv" -}}
{{- $m := dict "ADMIN_USER" .Values.auth.adminUserKey "ADMIN_PASSWORD" .Values.auth.adminPasswordKey "APP_USER" .Values.auth.appUserKey "APP_PASSWORD" .Values.auth.appPasswordKey "REPL_USER" .Values.auth.replUserKey "REPL_PASSWORD" .Values.auth.replPasswordKey "SENTINEL_USER" .Values.auth.sentinelUserKey "SENTINEL_PASSWORD" .Values.auth.sentinelPasswordKey "CLUSTER_USER" .Values.auth.clusterUserKey "CLUSTER_PASSWORD" .Values.auth.clusterPasswordKey }}
{{- range $name, $key := $m }}
- name: CMO_{{ $name }}_FILE
  value: {{ printf "/etc/cmo-auth/%s" $key | quote }}
{{- end }}
{{- end -}}

{{- define "cmo.authMount" -}}
- name: auth
  mountPath: /etc/cmo-auth
  readOnly: true
- name: tmp
  mountPath: /tmp
{{- end -}}

{{- define "cmo.authVolumes" -}}
- name: auth
  secret:
    secretName: {{ .Values.auth.existingSecret }}
    defaultMode: 0440
- name: tmp
  emptyDir:
    medium: Memory
    sizeLimit: 32Mi
{{- end -}}

{{- define "cmo.podSecurity" -}}
runAsNonRoot: true
runAsUser: 999
runAsGroup: 999
fsGroup: 999
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{- define "cmo.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end -}}

{{- define "cmo.spread" -}}
{{- if .Values.scheduling.spread }}
affinity:
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              app.kubernetes.io/name: {{ include "cmo.name" . }}
              app.kubernetes.io/instance: {{ .Release.Name }}
              app.kubernetes.io/component: {{ .component }}
topologySpreadConstraints:
  - maxSkew: 1
    topologyKey: kubernetes.io/hostname
    whenUnsatisfiable: ScheduleAnyway
    labelSelector:
      matchLabels:
        app.kubernetes.io/name: {{ include "cmo.name" . }}
        app.kubernetes.io/instance: {{ .Release.Name }}
        app.kubernetes.io/component: {{ .component }}
{{- end }}
{{- end -}}

{{/*
Three distinct probes. startup and liveness only check that the port accepts
TCP connections, so a node that is loading a large dataset or whose
credentials changed is never restarted for that. readiness runs an
authenticated PING and takes the pod out of the Service while it is loading
or unable to answer. The port name comes from .portName.
*/}}
{{- define "cmo.probes" -}}
{{- $port := .portName | default "client" }}
startupProbe:
  tcpSocket:
    port: {{ $port }}
  periodSeconds: {{ .Values.probes.startup.periodSeconds }}
  timeoutSeconds: {{ .Values.probes.startup.timeoutSeconds }}
  failureThreshold: {{ .Values.probes.startup.failureThreshold }}
readinessProbe:
  exec:
    command: ["/usr/local/bin/healthcheck.sh"]
  periodSeconds: {{ .Values.probes.readiness.periodSeconds }}
  timeoutSeconds: {{ .Values.probes.readiness.timeoutSeconds }}
  failureThreshold: {{ .Values.probes.readiness.failureThreshold }}
livenessProbe:
  tcpSocket:
    port: {{ $port }}
  periodSeconds: {{ .Values.probes.liveness.periodSeconds }}
  timeoutSeconds: {{ .Values.probes.liveness.timeoutSeconds }}
  failureThreshold: {{ .Values.probes.liveness.failureThreshold }}
{{- end -}}

{{- define "cmo.preStop" -}}
{{- if .Values.gracefulShutdown.enabled }}
lifecycle:
  preStop:
    exec:
      command:
        - /bin/sh
        - -c
        - 'u="$(cat "$CMO_ADMIN_USER_FILE")"; p="$(cat "$CMO_ADMIN_PASSWORD_FILE")"; valkey-cli -h 127.0.0.1 -p "$CMO_PORT" --user "$u" -a "$p" --no-auth-warning SHUTDOWN {{ .shutdownMode }}'
{{- end }}
{{- end -}}
