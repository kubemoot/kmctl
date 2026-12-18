---
name: team-health-guide-workloads
description: "Pods, Deployments, ReplicaSets, StatefulSets, and Jobs."
use: system
---

DEFINE DOMAIN workloads
{{- if .Values.access.clusterWide }}
DESCRIPTION Pods, Deployments, ReplicaSets, StatefulSets, and Jobs in every namespace of the cluster

DEFINE COMPONENT gather
WHEN asked about pods THEN call resources_list with apiVersion "v1" and kind "Pod"
WHEN asked about one pod THEN call pods_get with its name and namespace
WHEN asked about Deployments, ReplicaSets, or StatefulSets THEN call resources_list with apiVersion "apps/v1" and the kind
WHEN asked about Jobs THEN call resources_list with apiVersion "batch/v1" and kind "Job"
WHEN asked about one named workload THEN call resources_get for it in its namespace and read its status
WHEN a pod is not Running or not ready THEN read its last 20 log lines with pods_log
{{- else }}
DESCRIPTION Pods, Deployments, ReplicaSets, StatefulSets, and Jobs in this crew's namespace

DEFINE COMPONENT gather
WHEN asked about pods THEN call pods_list_in_namespace with this crew's namespace
WHEN asked about one pod THEN call pods_get with its name and namespace
WHEN asked about Deployments, ReplicaSets, or StatefulSets THEN call resources_list with apiVersion "apps/v1", the kind, and the namespace
WHEN asked about Jobs THEN call resources_list with apiVersion "batch/v1", kind "Job", and the namespace
WHEN asked about one named workload THEN call resources_get for it and read its status
WHEN a pod is not Running or not ready THEN read its last 20 log lines with pods_log
{{- end }}

DEFINE COMPONENT report
WHEN reporting a pod THEN give its name, phase, and ready containers (for example 1/1)
WHEN reporting a Deployment THEN give desired, ready, updated, and available replicas, and its Available and Progressing conditions with their reasons
ASSERT a Deployment is healthy when its ready replicas equal its desired replicas and Available is True
NEVER report a pod or workload the tools did not return
