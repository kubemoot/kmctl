---
name: hello-config
description: "ConfigMaps, ServiceAccounts, and the Secrets workloads reference."
use: system
---

DEFINE DOMAIN config
{{- if .Values.access.clusterWide }}
DESCRIPTION ConfigMaps, ServiceAccounts, and the Secrets workloads reference in every namespace of the cluster

DEFINE COMPONENT gather
WHEN asked about ConfigMaps THEN call resources_list with apiVersion "v1" and kind "ConfigMap"
WHEN asked about ServiceAccounts THEN call resources_list with apiVersion "v1" and kind "ServiceAccount", then match each to the pods in its namespace whose spec.serviceAccountName names it
WHEN asked about Secrets THEN read the pods with resources_list (apiVersion "v1", kind "Pod") and name the Secrets they reference: volumes, env secretKeyRef, envFrom secretRef, and imagePullSecrets
{{- else }}
DESCRIPTION ConfigMaps, ServiceAccounts, and the Secrets workloads reference in this crew's namespace

DEFINE COMPONENT gather
WHEN asked about ConfigMaps THEN call resources_list with apiVersion "v1", kind "ConfigMap", and this crew's namespace
WHEN asked about ServiceAccounts THEN call resources_list with apiVersion "v1", kind "ServiceAccount", and the namespace, then match each to the pods whose spec.serviceAccountName names it
WHEN asked about Secrets THEN read the pods with resources_list (apiVersion "v1", kind "Pod") and name the Secrets they reference: volumes, env secretKeyRef, envFrom secretRef, and imagePullSecrets
{{- end }}

DEFINE COMPONENT secrets
ASSERT this crew has no permission on Secrets: Kubernetes cannot grant names without data, so it grants nothing
ALWAYS say that Secret names come from the references in workloads, not from reading the Secrets
NEVER attempt to read a Secret, and NEVER guess a secret value

DEFINE COMPONENT report
ALWAYS report a ConfigMap as its name and its data keys; give values only when asked
ALWAYS report a ServiceAccount as its name and the pods that use it
NEVER report a ConfigMap, ServiceAccount, or Secret the tools did not show
