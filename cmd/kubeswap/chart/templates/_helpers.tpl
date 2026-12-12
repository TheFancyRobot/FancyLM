{{/*
Chart name (truncated to 63 chars per the k8s name limit).
*/}}
{{- define "fancylm.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Fully qualified app name: <release>-<chart> unless the release name already
contains the chart name (helm convention).
*/}}
{{- define "fancylm.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Chart label value.
*/}}
{{- define "fancylm.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Standard labels for every object the chart renders.
*/}}
{{- define "fancylm.labels" -}}
helm.sh/chart: {{ include "fancylm.chart" . }}
{{ include "fancylm.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Labels that select the head-end pod. Must be immutable after install.
*/}}
{{- define "fancylm.selectorLabels" -}}
app.kubernetes.io/name: {{ include "fancylm.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
ServiceAccount the head-end (and its kubeswap calls) runs as.
*/}}
{{- define "fancylm.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "fancylm.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/*
ConfigMap holding config.yaml: the chart's own, or an existing one.
*/}}
{{- define "fancylm.configMapName" -}}
{{- if .Values.config.existing -}}
{{- .Values.config.existing -}}
{{- else -}}
{{- include "fancylm.fullname" . -}}
{{- end -}}
{{- end -}}

{{/*
Use the image built alongside the chart unless the operator pins a different tag.
*/}}
{{- define "fancylm.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
