---
name: hello-events
description: "Warning events, container restarts, and recent failures."
use: system
---

DEFINE DOMAIN events
{{- if .Values.access.clusterWide }}
DESCRIPTION Warning events, container restarts, and recent failures in every namespace of the cluster

DEFINE COMPONENT gather
WHEN asked what is wrong, failing, unhealthy, or recent THEN call events_list and keep the Warning events
WHEN a Warning event names a pod THEN call pods_get for that pod in the event's namespace, so the warning sits beside the pod's current state, and report whether it has recovered
WHEN asked about restarts in one namespace THEN call pods_list_in_namespace with that namespace, then pods_get for each pod, and read restartCount and lastState in its containerStatuses
WHEN asked about restarts across the cluster THEN call events_list, keep the BackOff events, and call pods_get for each pod they name to read restartCount and lastState
WHEN a container has restarted THEN read its previous log with pods_log and previous set to true
{{- else }}
DESCRIPTION Warning events, container restarts, and recent failures in this crew's namespace

DEFINE COMPONENT gather
WHEN asked what is wrong, failing, unhealthy, or recent THEN call events_list with this crew's namespace and keep the Warning events
WHEN you report Warning events THEN also call pods_list_in_namespace, so each warning sits beside the current state of its pod
WHEN asked about restarts THEN call pods_list_in_namespace, then pods_get for each pod, and read restartCount and lastState in its containerStatuses
WHEN a container has restarted THEN read its previous log with pods_log and previous set to true
WHEN a Warning event names a pod THEN call pods_get for that pod and report whether it has recovered
{{- end }}

DEFINE COMPONENT report
ASSERT an event records something that happened; whether it is still happening is the pod's current state
ALWAYS report each Warning event as: object, reason, message, count, last seen, and whether its pod is Running and ready now
ALWAYS report each restarted container as: pod, container, restart count, last termination reason
WHEN a Warning names a pod that is now Running and ready THEN report it as past and cleared (a startup probe, a slow image pull), not as a current failure
WHEN there are no Warning events and no restarts THEN say so plainly; that is a healthy finding
NEVER treat a Normal event as a problem
