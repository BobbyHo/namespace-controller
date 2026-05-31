{{/*
Expand the chart name.
*/}}
{{- define "namespace-controller.name" -}}
{{- "namespace-controller" -}}
{{- end }}

{{/*
Common labels applied to every resource in the chart.
*/}}
{{- define "namespace-controller.labels" -}}
app.kubernetes.io/name: {{ include "namespace-controller.name" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | quote }}
{{- end }}

{{/*
Selector labels used by Deployment and Service to identify pods.
*/}}
{{- define "namespace-controller.selectorLabels" -}}
app.kubernetes.io/name: {{ include "namespace-controller.name" . }}
{{- end }}

{{/*
Image reference — uses .Values.image.tag when set, otherwise falls back to Chart.AppVersion.
*/}}
{{- define "namespace-controller.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end }}
