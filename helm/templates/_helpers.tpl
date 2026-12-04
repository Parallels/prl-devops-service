{{/*
Expand the name of the chart.
*/}}
{{- define "helm.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "helm.namespace" -}}
{{- default .Values.namespace | trunc 63 | trimSuffix "-" }}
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

{{/*
Modules enabled in the container (ENABLED_MODULES).
config.enabledModules wins when set; otherwise it is derived from config.mode.
Only container-capable modules are listed: host, cache and reverse_proxy need
Parallels Desktop on macOS and are stripped by the service on Linux.
  catalog      -> api,cors,catalog (catalog_manager is dropped by the service on a pure catalog node)
  orchestrator -> api,cors,orchestrator,catalog_manager
  api/other    -> api,cors,catalog_manager
*/}}
{{- define "helm.enabledModules" -}}
{{- if .Values.config.enabledModules -}}
{{- .Values.config.enabledModules -}}
{{- else if eq (lower (default "api" .Values.config.mode)) "catalog" -}}
api,cors,catalog
{{- else if eq (lower (default "api" .Values.config.mode)) "orchestrator" -}}
api,cors,orchestrator,catalog_manager
{{- else -}}
api,cors,catalog_manager
{{- end -}}
{{- end }}

{{/*
True when the service runs on PostgreSQL, where the local PVC is not needed.
*/}}
{{- define "helm.postgresEnabled" -}}
{{- if eq (.Values.database.type | toString) "postgres" }}true{{- end }}
{{- end }}

{{/*
Mount the database PVC only when storage.databasePath is set and PostgreSQL is not in use.
*/}}
{{- define "helm.usePvc" -}}
{{- if and .Values.storage.databasePath (not (include "helm.postgresEnabled" .)) }}true{{- end }}
{{- end }}

{{/*
Keep rendering an already-existing PVC after switching to PostgreSQL so Helm does not delete it.
*/}}
{{- define "helm.keepExistingPvc" -}}
{{- if and .Values.storage.databasePath (include "helm.postgresEnabled" .) }}
{{- if lookup "v1" "PersistentVolumeClaim" (include "helm.namespace" .) (include "helm.fullname" .) }}true{{- end }}
{{- end }}
{{- end }}
