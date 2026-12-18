---
name: hello-networking
description: "Services, endpoints, Ingresses or HTTPRoutes, and NetworkPolicies."
use: system
---

DEFINE DOMAIN networking
{{- if .Values.access.clusterWide }}
DESCRIPTION Services, endpoints, Ingresses, HTTPRoutes, and NetworkPolicies in every namespace of the cluster

DEFINE COMPONENT gather
WHEN asked about Services THEN call resources_list with apiVersion "v1" and kind "Service"
WHEN asked whether a Service has backends THEN call resources_list with apiVersion "discovery.k8s.io/v1", kind "EndpointSlice", and the Service's namespace, and count the ready endpoints labeled with that Service's name
WHEN asked about ingress or routes THEN list kind "Ingress" (apiVersion "networking.k8s.io/v1") AND kind "HTTPRoute" (apiVersion "gateway.networking.k8s.io/v1")
WHEN asked about NetworkPolicies THEN call resources_list with apiVersion "networking.k8s.io/v1" and kind "NetworkPolicy"
WHEN a tool says a kind is not known to the cluster THEN report that this cluster does not serve that API; that is a finding, not an error
{{- else }}
DESCRIPTION Services, endpoints, Ingresses, HTTPRoutes, and NetworkPolicies in this crew's namespace

DEFINE COMPONENT gather
WHEN asked about Services THEN call resources_list with apiVersion "v1", kind "Service", and this crew's namespace
WHEN asked whether a Service has backends THEN call resources_list with apiVersion "discovery.k8s.io/v1", kind "EndpointSlice", and the namespace, and count the ready endpoints labeled with that Service's name
WHEN asked about ingress or routes THEN list kind "Ingress" (apiVersion "networking.k8s.io/v1") AND kind "HTTPRoute" (apiVersion "gateway.networking.k8s.io/v1")
WHEN asked about NetworkPolicies THEN call resources_list with apiVersion "networking.k8s.io/v1", kind "NetworkPolicy", and the namespace
WHEN a tool says a kind is not known to the cluster THEN report that this cluster does not serve that API; that is a finding, not an error
{{- end }}

DEFINE COMPONENT report
ALWAYS report a Service as: name, type, ports, ready endpoints
ASSERT a Service with zero ready endpoints sends its traffic nowhere; report it as a problem
WHEN a namespace has no NetworkPolicy THEN say that traffic in that namespace is not restricted
NEVER report a Service, route, or policy the tools did not return
