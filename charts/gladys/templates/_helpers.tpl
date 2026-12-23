{{- define "gladys.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "gladys.selectorLabels" -}}
app.kubernetes.io/name: gladys
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "gladys.hookLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: gladys-pre-delete-cleanup
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "gladys.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "gladys.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "gladys.operatorSelectorLabels" -}}
app.kubernetes.io/name: gladys-operator
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "gladys.operatorLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "gladys.operatorSelectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "gladys.pvcName" -}}
{{- if .Values.gladys.persistence.existingClaim -}}
{{- .Values.gladys.persistence.existingClaim -}}
{{- else -}}
{{- include "gladys.fullname" . -}}
{{- end -}}
{{- end -}}

{{- define "gladys.integrationHostApiUrl" -}}
{{- if .Values.gladys.integrationHostApiUrl -}}
{{- .Values.gladys.integrationHostApiUrl -}}
{{- else -}}
{{- printf "http://%s.%s.svc.cluster.local:%v" (include "gladys.fullname" .) .Release.Namespace .Values.gladys.serverPort -}}
{{- end -}}
{{- end -}}
