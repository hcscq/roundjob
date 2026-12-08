{{- define "roundjob.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "roundjob.fullname" -}}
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

{{- define "roundjob.labels" -}}
app.kubernetes.io/name: {{ include "roundjob.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "roundjob.selectorLabels" -}}
app.kubernetes.io/name: {{ include "roundjob.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "roundjob.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "roundjob.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "roundjob.cronjobRoleName" -}}
{{- printf "%s-cronjobs" (include "roundjob.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "roundjob.secretName" -}}
{{- default (include "roundjob.fullname" .) .Values.secret.existingSecret }}
{{- end }}
