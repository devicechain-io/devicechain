{{/*
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0

Named templates for the devicechain-fleet chart.

Every object this chart renders has a FIXED name rather than one derived from the
release name. The fleet manager is a per-cluster singleton: its FleetManager
resource must be named `cluster`, and its ClusterRole and ClusterRoleBinding are
cluster-scoped. Fixed names make a second release on the same cluster collide with
the first at install time, which Helm refuses, instead of quietly running a second
observer under another name.
*/}}

{{- define "dcfleet.name" -}}devicechain-fleet-manager{{- end -}}

{{- define "dcfleet.selectorLabels" -}}
app.kubernetes.io/name: devicechain-fleet
app.kubernetes.io/component: fleet-manager
{{- end -}}

{{- define "dcfleet.labels" -}}
{{- $version := .Chart.Version -}}
{{- with .Values.observerImage -}}
{{- $version = trimPrefix "v" .tag -}}
{{- end -}}
{{ include "dcfleet.selectorLabels" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: devicechain
helm.sh/chart: {{ printf "%s-%s" .Chart.Name $version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end -}}

{{/*
dcfleet.image is the operator image reference. The tag is required and never
defaults: an empty tag would fall back to the chart's appVersion, which in a source
checkout names no published image, and a floating tag would let a restart pull a
different binary from the one that was installed. The schema already restricts the
shape of each part; this refuses the one case a schema default cannot, an omitted tag.
*/}}
{{- define "dcfleet.image" -}}
{{- $img := .Values.observerImage | default .Values.image -}}
{{- if not $img.tag -}}
{{- fail "image.tag is required: set it to the release tag of the operator image, for example --set image.tag=v1.17.0" -}}
{{- end -}}
{{- $ref := printf "%s/operator:%s" (trimSuffix "/" $img.registry) $img.tag -}}
{{- if $img.digest -}}
{{- $ref = printf "%s@%s" $ref $img.digest -}}
{{- end -}}
{{- $ref -}}
{{- end -}}
