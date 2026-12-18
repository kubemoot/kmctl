{{/*
Common labels. Includes kubemoot.ai/crew so the operator's namespace controller and the scheduler
group the chart's objects by crew.
*/}}
{{- define "team-health-guide.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
kubemoot.ai/crew: team-health-guide
{{- end }}
