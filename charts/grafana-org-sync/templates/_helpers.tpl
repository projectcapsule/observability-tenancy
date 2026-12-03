{{/*
Expand the name of the chart.
*/}}
{{- define "helm.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "helm.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "helm.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "helm.labels" -}}
helm.sh/chart: {{ include "helm.chart" . }}
{{ include "helm.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "helm.selectorLabels" -}}
app.kubernetes.io/name: {{ include "helm.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "helm.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "helm.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "grafana-org-sync.container" -}}
name: grafana-org-sync
image: "{{ .Values.image.registry | trimSuffix "/" }}/{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}"
imagePullPolicy: {{ .Values.image.pullPolicy }}
securityContext:
  {{- toYaml .Values.securityContext | nindent 2 }}
args:
  - {{ printf "--grafana-url=%s" .Values.grafana.url | quote }}
  - --grafana-credentials-file=/etc/grafana-org-sync/credentials/credentials.json
  - --provider-config-file=/etc/grafana-org-sync/provider/provider.yaml
  - {{ printf "--rolebinding-selector=%s" .Values.watch.roleBindingSelector | quote }}
  - {{ printf "--namespace-selector=%s" .Values.watch.namespaceSelector | quote }}
  - {{ printf "--watch-namespace=%s" .Values.watch.namespace | quote }}
  - {{ printf "--authorization-api-group=%s" .Values.watch.authorizationAPIGroup | quote }}
  - {{ printf "--authorization-resource=%s" .Values.watch.authorizationResource | quote }}
  - {{ printf "--oidc-username-claim=%s" .Values.identity.usernameClaim | quote }}
  - {{ printf "--oidc-groups-claim=%s" .Values.identity.groupsClaim | quote }}
  - {{ printf "--oidc-username-prefix=%s" .Values.identity.usernamePrefix | quote }}
  - {{ printf "--oidc-groups-prefix=%s" .Values.identity.groupsPrefix | quote }}
  - {{ printf "--sync-interval=%s" .Values.sync.interval | quote }}
  - {{ printf "--organization-cache-ttl=%s" .Values.sync.organizationCacheTTL | quote }}
  - {{ printf "--max-cached-organizations=%d" (.Values.sync.maxCachedOrganizations | int64) | quote }}
  - {{ printf "--request-timeout=%s" .Values.sync.requestTimeout | quote }}
  - {{ printf "--provider-refresh-interval=%s" .Values.sync.providerRefreshInterval | quote }}
  - --grafana-allow-insecure={{ .Values.grafana.allowInsecure }}
  - --leader-elect={{ .Values.leaderElection.enabled }}
  - {{ printf "--leader-election-id=%s" (.Values.leaderElection.id | default (include "helm.fullname" .)) | quote }}
  - {{ printf "--leader-election-namespace=%s" (.Values.leaderElection.namespace | default .Release.Namespace) | quote }}
  {{- if not .Values.monitoring.enabled }}
  - --metrics-bind-address=0
  {{- end }}
  {{- with .Values.args.extraArgs }}
  {{- toYaml . | nindent 2 }}
  {{- end }}
ports:
  - name: org-sync-health
    containerPort: 10081
  {{- if .Values.monitoring.enabled }}
  - name: org-sync-metric
    containerPort: 8082
  {{- end }}
readinessProbe:
  httpGet:
    path: /readyz
    port: org-sync-health
livenessProbe:
  httpGet:
    path: /healthz
    port: org-sync-health
volumeMounts:
  - name: grafana-org-sync-provider
    mountPath: /etc/grafana-org-sync/provider
    readOnly: true
  - name: grafana-org-sync-credentials
    mountPath: /etc/grafana-org-sync/credentials
    readOnly: true
  {{- with .Values.extraVolumeMounts }}
  {{- toYaml . | nindent 2 }}
  {{- end }}
resources:
  {{- toYaml .Values.resources | nindent 2 }}
{{- with .Values.extraEnv }}
env:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}

{{- define "grafana-org-sync.volumes" -}}
- name: grafana-org-sync-provider
  {{- if eq .Values.providerConfig.kind "Secret" }}
  secret:
    secretName: {{ .Values.providerConfig.name }}
  {{- else if eq .Values.providerConfig.kind "ConfigMap" }}
  configMap:
    name: {{ .Values.providerConfig.name }}
  {{- else }}
  {{- fail "providerConfig.kind must be Secret or ConfigMap" }}
  {{- end }}
    items:
      - key: {{ .Values.providerConfig.key }}
        path: provider.yaml
- name: grafana-org-sync-credentials
  secret:
    secretName: {{ .Values.grafana.credentialsSecret }}
{{- end }}
