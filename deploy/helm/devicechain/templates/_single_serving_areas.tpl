{{/*
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
*/}}
{{/*
GENERATED from the functional-area catalog (backend/k8s/functionalarea, Manifest.Serving
and Manifest.ServingReason) — DO NOT EDIT. Change the catalog and regenerate:

  cd backend/k8s && go test ./functionalarea -run TestSingleServingTemplateIsGenerated -update-serving-template

devicechain.singleServingAreas: the areas that can only ever have ONE serving pod, whatever
the rollout strategy, as a JSON object of area → the reason for THAT area. deployment.yaml
refuses replicas above 1 for each, printing its reason: an operator who set replicas reads
exactly one of these, and it has to be about the area they named.
*/}}
{{- define "devicechain.singleServingAreas" -}}
{{- dict
    "lwm2m-ingest" `lwm2m-ingest binds one inbound CoAP/UDP socket, so a second pod silently drops the datagrams the Service sends it. The partition lease makes REPLACEMENT safe, so a rollout is fine — but it cannot warm-standby.`
    "mcp" `mcp keeps each client's protocol session in memory on the pod that created it. Sessions are not shared between pods and the Service does no session affinity, so with two pods roughly half of every client's requests land on a pod that has never heard of its session id and are answered "session not found" (HTTP 404) — a client that connected successfully then fails partway through, intermittently, with an error that does not mention scaling.`
    "sparkplug-ingest" `sparkplug-ingest owns one Sparkplug Host's session state and publishes STATE on the broker, so a second pod is a second Host. The partition lease makes REPLACEMENT safe, so a rollout is fine — but it cannot warm-standby.`
  | toJson -}}
{{- end -}}
