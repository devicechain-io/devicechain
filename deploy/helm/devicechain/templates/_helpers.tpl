{{/*
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
*/}}

{{/*
devicechain.enabledAreas resolves the deployment selection (a named profile or an
explicit set, defaulting to the default profile) and validates it against the
ADR-022 decision-2 dependency rules, then returns the enabled functional areas as
a comma-joined string. It FAILS the render on an invalid selection.

The catalog below mirrors backend/k8s/functionalarea (the Go source of truth that
the operator uses); keep the two in sync. Soft dependencies are intentionally not
encoded — pub/sub (ADR-003) makes an absent peer safe, so only hard edges gate.
*/}}
{{/*
devicechain.areasWithoutPublicApi — functional areas that serve NO external API.

They serve metrics and probes only on the separate ops port, with no GraphQL schema.
A public API route to their otherwise unused GraphQL port serves no purpose.

🔴 This is a LIST rather than an inline name check because it was a name check, and
the second such area was added without it. Adding an area here is the one step that
keeps a probes-only service off the public router; if you add an ingest-style area
that serves no schema, add it here in the same commit.
*/}}
{{- define "devicechain.areasWithoutPublicApi" -}}
sparkplug-ingest,lwm2m-ingest
{{- end }}

{{/* Areas that open the secret store or derive credential keys from the instance root key.
dashboard-management derives the share-link signing key from it. It is listed whether or not
share links are on, because they can be switched on through extraEnv as well as
shareLinks.tenants. deploy/root_key_consumers_test.go fails when a service reads the key and is
not listed here. */}}
{{- define "devicechain.areasUsingRootKey" -}}
user-management,notification-management,outbound-connectors,ai-inference,update-management,device-management,event-sources,dashboard-management
{{- end }}

{{/*
devicechain.integrationsIngestPort — the port the public /api/integrations route forwards to,
or "" when there is none (event-sources is not enabled, or its http-ingest port is not listed
in functionalAreas.event-sources.extraPorts), in which case neither front end renders the route.

It is the event-sources HTTP listener's port, the one the Service publishes as http-ingest. The
route forwards ONLY the inbound-integration path to it (/integrations/{tenant}/{integration}),
never the general device-ingest /{instanceId}/{tenant}/events: that listener stays reachable from
inside the cluster only.
*/}}
{{- define "devicechain.integrationsIngestPort" -}}
{{- if eq (.Values.instance.id | default "") "integrations" -}}
{{- fail "instance.id \"integrations\" is reserved: the front end publishes the inbound-integration webhook under /api/integrations, and an instance with that name would make the device-ingest listener's own paths indistinguishable from it. Choose another instance name." -}}
{{- end -}}
{{- if has "event-sources" (splitList "," (include "devicechain.enabledAreas" .)) -}}
{{- $cfg := get (.Values.functionalAreas | default dict) "event-sources" | default dict -}}
{{- range $p := get $cfg "extraPorts" | default list -}}
{{- if eq $p.name "http-ingest" -}}{{ $p.port }}{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
devicechain.optionalStreams: the comma-joined streams that exist only while a feature is on, for the
features this release has on. Each entry maps a stream to its values key; core/streams declares the
same pair (Stream.Switch) and a test holds the two together.
*/}}
{{- define "devicechain.optionalStreams" -}}
  {{- $on := list -}}
  {{- range $stream, $key := dict
      "calculated-averages" "liveAveragesPreview"
      "gateway-desired" "gatewayConfigPreview"
  -}}
    {{- if (index $.Values $key | default dict).enabled -}}{{- $on = append $on $stream -}}{{- end -}}
  {{- end -}}
  {{- join "," $on -}}
{{- end }}

{{- define "devicechain.enabledAreas" -}}
  {{- $standard := list "user-management" "device-management" "event-sources" "event-management" "device-state" "dashboard-management" "command-delivery" "notification-management" "event-processing" "update-management" -}}
  {{- $profiles := dict
      "default"     $standard
      "full"        (concat $standard (list "ai-inference" "outbound-connectors" "mcp" "sparkplug-ingest" "lwm2m-ingest" "automation"))
      "telemetry"   (list "user-management" "device-management" "event-sources" "event-management" "device-state" "dashboard-management")
      "ingest-only" (list "user-management" "device-management" "event-sources")
  -}}
  {{- $core := list "user-management" "device-management" -}}
  {{- $hard := dict
      "event-sources"        (list "device-management")
      "event-management"     (list "device-management")
      "device-state"         (list "device-management")
      "dashboard-management" (list "device-management")
      "command-delivery"     (list "device-management")
      "notification-management" (list "device-management")
      "event-processing"     (list "device-management")
      "outbound-connectors"  (list "event-processing")
      "mcp"                  (list "device-management")
      "sparkplug-ingest"     (list "device-management")
      "lwm2m-ingest"         (list "device-management")
      "update-management"    (list "device-management")
      "automation"           (list "device-management")
  -}}
  {{- $known := list "user-management" "device-management" "event-sources" "event-management" "device-state" "dashboard-management" "command-delivery" "notification-management" "event-processing" "outbound-connectors" "mcp" "ai-inference" "sparkplug-ingest" "lwm2m-ingest" "update-management" "automation" -}}

  {{- $profile := .Values.profile | default "" -}}
  {{- $explicit := .Values.enabledFunctionalAreas | default (list) -}}
  {{- $enabled := list -}}
  {{- if and (ne $profile "") (gt (len $explicit) 0) -}}
    {{- fail "devicechain: set either profile or enabledFunctionalAreas, not both" -}}
  {{- else if ne $profile "" -}}
    {{- $enabled = index $profiles $profile -}}
    {{- if not $enabled -}}
      {{- fail (printf "devicechain: unknown profile %q (known: default, full, telemetry, ingest-only)" $profile) -}}
    {{- end -}}
  {{- else if gt (len $explicit) 0 -}}
    {{- $enabled = $explicit -}}
  {{- else -}}
    {{- $enabled = index $profiles "default" -}}
  {{- end -}}

  {{- range $a := $enabled -}}
    {{- if not (has $a $known) -}}
      {{- fail (printf "devicechain: unknown functional area %q" $a) -}}
    {{- end -}}
  {{- end -}}
  {{- range $c := $core -}}
    {{- if not (has $c $enabled) -}}
      {{- fail (printf "devicechain: required core functional area %q is not enabled" $c) -}}
    {{- end -}}
  {{- end -}}
  {{- range $a := $enabled -}}
    {{- range $d := (index $hard $a | default (list)) -}}
      {{- if not (has $d $enabled) -}}
        {{- fail (printf "devicechain: functional area %q requires %q, which is not enabled" $a $d) -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}

  {{- join "," $enabled -}}
{{- end -}}

{{/* The image reference for a functional area: per-area override or the default. */}}
{{- define "devicechain.image" -}}
  {{- $area := .area -}}
  {{- $root := .root -}}
  {{- $override := (get (.root.Values.functionalAreas | default dict) $area | default dict).image | default "" -}}
  {{- if $override -}}
    {{- $override -}}
  {{- else -}}
    {{- $tag := $root.Values.image.tag | default $root.Chart.AppVersion -}}
    {{- printf "%s/%s:%s" $root.Values.image.registry $area $tag -}}
  {{- end -}}
{{- end -}}

{{/*
The broker administrator's image: brokerAdmin.image when set, else
"{image.registry}/dc-broker-admin:{image.tag}" with the same registry and tag as the services, so a
release pins the whole deploy coherently. The name is also what the release publishes it under
(TestReleaseImageSetMatchesDeployAndVerifier holds the two together).
*/}}
{{- define "devicechain.brokerAdminImage" -}}
  {{- $override := (.Values.brokerAdmin | default dict).image | default "" -}}
  {{- if $override -}}
    {{- $override -}}
  {{- else -}}
    {{- printf "%s/dc-broker-admin:%s" .Values.image.registry (.Values.image.tag | default .Chart.AppVersion) -}}
  {{- end -}}
{{- end -}}

{{/*
The web console image reference: explicit frontend.image.repository:tag overrides,
otherwise "{image.registry}/frontend:{image.tag}" — same registry/tag the services
resolve through, so a release pins the whole deploy coherently.
*/}}
{{- define "devicechain.frontendImage" -}}
  {{- $fe := .Values.frontend | default dict -}}
  {{- $img := $fe.image | default dict -}}
  {{- $repo := $img.repository | default (printf "%s/frontend" .Values.image.registry) -}}
  {{- $tag := $img.tag | default .Values.image.tag | default .Chart.AppVersion -}}
  {{- printf "%s:%s" $repo $tag -}}
{{- end -}}

{{/*
THE namespace this instance's objects live in. Takes the ROOT context — several
templates call it from inside a `range`/`with`, so they pass the `$root` (or `$`)
they already hold rather than the dot in scope.

🔴 THIS IS THE ONLY PLACE THE INSTANCE'S NAMESPACE IS SPELLED. Every template
that needs it — every `metadata.namespace`, the Namespace object's own name, the
ServiceMonitor's namespaceSelector, the PodMonitor's in-namespace default, the
`namespace="…"` matcher in every alert expression, the dashboards' hidden
`namespace` constant — goes through here, and nothing writes it inline.

🔴 IT IS NOT THE INSTANCE ID, AND EVERY ONE OF THOSE SITES USED TO SAY THE ID.
The `dci-` prefix keeps an instance's namespace out of reach of the cluster's own
— monitoring, dc-system, cert-manager, cnpg-system, ingress-nginx — so an
instance named after one of them cannot be built into it. What a per-site
spelling would have left instead is a few dozen sites in which the ones that mean
something ELSE by the instance id are indistinguishable from the ones that mean
the namespace: the object names (`dci-<id>-config`, the `dc-<id>` ServiceAccount),
the `devicechain.io/instance` LABEL that is also a pod selector, the
`devicechain_instance` alert label that routing groups on, the Grafana uid, title,
ConfigMap name and folder, `DC_INSTANCE_ID` and everything the services derive
from it (database names, NATS subjects, MQTT topics). Those stay the id. Do not
route them through here, and do not write the namespace anywhere else.

🔴 THE `dci-` BELOW AND THE `dci-` IN `dci-<id>-config` ARE NOT THE SAME THING.
The second prefixes object NAMES and is older; `dci-acme-config` is not "the
namespace plus -config". dcctl spells this same prefix once, in
bootstrap/instancenamespace.go, and a test renders this chart and holds the two
answers equal — they are computed twice and must agree, because dcctl creates and
labels the namespace the chart then renders into.
*/}}
{{- define "devicechain.instanceNamespace" -}}
{{- printf "dci-%s" .Values.instance.id -}}
{{- end -}}

{{/*
The name of the Issuer that signs the host certificate when ingress.tls.selfSigned is on, and
so the value of every cert-manager.io/issuer annotation. Derived from ingress.tls.issuerName,
with a suffix, so that it is never the name an earlier release gave a self-signed Issuer: see
issuer.yaml.
*/}}
{{- define "devicechain.tlsSigningIssuer" -}}
{{- printf "%s-signer" .Values.ingress.tls.issuerName -}}
{{- end -}}

{{/*
The instance config Secret name. C2 (ADR-022 review): the instance config holds
persistence credentials, so it is rendered into a Secret (not a ConfigMap). When
instance.existingSecret is set, that name is used instead so an operator can point
at an External-Secrets-managed / pre-created Secret holding the `instance` key.
*/}}
{{- define "devicechain.instanceConfigSecret" -}}
{{- .Values.instance.existingSecret | default (printf "dci-%s-config" .Values.instance.id) -}}
{{- end -}}

{{/*
The Secret the pods MOUNT the instance documents from. It is the instance config Secret
unless instance.configMountSecret names a versioned copy dcctl staged beside an external
one: the same two entries with a key removed that a restarting pod of an older release
would refuse. The canonical Secret stays the one dcctl reads to find the instance, and the
one the root-key check reads; only the mounts move.
*/}}
{{- define "devicechain.instanceConfigMountSecret" -}}
{{- if and .Values.instance.existingSecret .Values.instance.configMountSecret -}}
{{- .Values.instance.configMountSecret -}}
{{- else -}}
{{- include "devicechain.instanceConfigSecret" . -}}
{{- end -}}
{{- end -}}

{{/*
"true" when the Secret named .name is known, from the values alone, to hold the instance
documents, the root key among them in the `instance` entry: the instance config Secret, or the
mount copy instance.configMountSecret selects. Any other versioned mount copy dcctl staged (one
an older ReplicaSet may still restart on) is known only by dcctl's
devicechain.io/instance-config-mount label on the live Secret: validate-root-key.yaml reads it
and refuses an extraSecrets entry that would write one (devicechain.mountCopyCandidates). The
name's shape alone does not make a copy: dci-<id>-config-mount-<16 hex> was an operator's to use
before the copies existed, and an operator Secret of that name in an earlier release must still
upgrade. Only a reference to the `instance` entry of a name of that shape is refused by the
shape (devicechain.validateRootKeyExtraEnv), since an offline render cannot read the label.
Called with (dict "root" $ "name" $name).
*/}}
{{- define "devicechain.isInstanceConfigSecret" -}}
{{- $root := .root -}}
{{- $name := .name | toString -}}
{{- if or (eq $name (include "devicechain.instanceConfigSecret" $root)) (eq $name (include "devicechain.instanceConfigMountSecret" $root)) -}}
true
{{- end -}}
{{- end -}}

{{/*
"true" when name has a versioned mount copy's shape, dci-<id>-config-mount-<16 hex>. Called with
(dict "root" $ "name" $name).
*/}}
{{- define "devicechain.isMountCopyShaped" -}}
{{- if regexMatch (printf "^dci-%s-config-mount-[0-9a-f]{16}$" (regexQuoteMeta .root.Values.instance.id)) (.name | toString) -}}
true
{{- end -}}
{{- end -}}

{{/*
The extraSecrets entries that have a versioned mount copy's shape (dci-<id>-config-mount-<16 hex>),
as a JSON list of {name, use}. validate-root-key.yaml looks each one up and refuses it when dcctl
staged it. An extraEnv reference to the `instance` entry of a name of this shape is not a
candidate: it is refused by its shape alone (devicechain.validateRootKeyExtraEnv), because an
offline render (helm template, Argo CD) cannot read whether the Secret is a staged copy, and a
reference let through there would project the root key into the area.
*/}}
{{- define "devicechain.mountCopyCandidates" -}}
{{- $root := . -}}
{{- $out := list -}}
{{- range $s := .Values.extraSecrets | default list -}}
  {{- if include "devicechain.isMountCopyShaped" (dict "root" $root "name" $s.name) -}}
    {{- $out = append $out (dict "name" ($s.name | toString) "use" "extraSecrets cannot write the reserved Secret") -}}
  {{- end -}}
{{- end -}}
{{- toJson $out -}}
{{- end -}}

{{- define "devicechain.rootKeySecret" -}}
{{- printf "dci-%s-root-key" .Values.instance.id -}}
{{- end -}}

{{/*
The Secret user-management reads its superuser's SEED password from (key `password`),
projected as DC_SUPERUSER_PASSWORD. dcctl bootstrap generates it per instance under
this default name; instance.superuserSecret overrides the name for an install that
manages the Secret itself.

It is deliberately a Secret of its own rather than a key in either config document:
the per-service document is a ConfigMap, and the instance document reaches every
service, while this value is one area's and is read only to seed an empty identity
table. The name is spelled in Go too (superuserSecretName in
backend/cli/bootstrap/superuser.go); TestTheChartReadsTheSuperuserSecretDcctlWrites
holds the two together.
*/}}
{{- define "devicechain.superuserSecret" -}}
{{- .Values.instance.superuserSecret | default (printf "dci-%s-superuser" .Values.instance.id) -}}
{{- end -}}

{{/*
The Secret holding the device auth callout's SEEDS (keys `issuerSeed` and `xkeySeed`),
projected as DC_CALLOUT_ISSUER_SEED / DC_CALLOUT_XKEY_SEED into device-management and no
other area. dcctl writes it under this default name; instance.calloutSecret overrides it for
an install that manages the Secret itself.

It is a Secret of its own, and not a key in the instance document, because that document is
mounted by every pod: a seed there is readable by every service. The name is spelled in Go too
(calloutSecretName in backend/cli/bootstrap/calloutsecret.go); TestTheChartReadsTheCalloutSecretDcctlWrites
holds the two together.
*/}}
{{- define "devicechain.calloutSecret" -}}
{{- .Values.instance.calloutSecret | default (printf "dci-%s-callout" .Values.instance.id) -}}
{{- end -}}

{{/*
The Secret holding the password for the broker's IDENTITY account (key `password`), projected as
DC_NATS_IDENTITY_PASSWORD into user-management and no other area. That account holds the sign-in
buckets (refresh tokens, OAuth and single sign-on codes), and the password is why no other pod can
open it. dcctl writes it under this default name; instance.identitySecret overrides it for an
install that manages the Secret itself.

It is a Secret of its own, and not a key in the instance document, for the reason the callout
Secret is: that document is mounted by every pod. The name is spelled in Go too
(identitySecretName in backend/cli/bootstrap/identitysecret.go);
TestTheChartReadsTheIdentitySecretDcctlWrites holds the two together.
*/}}
{{- define "devicechain.identitySecret" -}}
{{- .Values.instance.identitySecret | default (printf "dci-%s-identity" .Values.instance.id) -}}
{{- end -}}

{{/*
devicechain.areasWithoutNatsLogin — the functional areas that never open a broker connection, and so
hold no broker login and mount no login Secret: mcp fronts GraphQL over HTTP under the caller's own
token, ai-inference calls model providers over HTTP, automation reads its peers over HTTP with an
area-bound service token. Every other area mounts exactly its own login.

🔴 A LIST OF EXEMPTIONS, NOT OF GRANTS: an area added to the catalog gets a login by default, and has
to be named here to be let off. The Go side is config.NatsLoginAreas (backend/core/config); a test
renders the chart and holds the two together.
*/}}
{{- define "devicechain.areasWithoutNatsLogin" -}}
mcp,ai-inference,automation
{{- end -}}

{{/*
The Secret holding one area's OWN broker login (keys `user` and `password`), projected as
DC_NATS_USER / DC_NATS_PASSWORD into that area's Deployment and no other. Each area connecting as
itself is the point: a login every pod could read would be per-area in name only. dcctl writes
the Secrets under dci-<id>-nats-<area>; instance.natsLoginSecrets (area to name) overrides one for an
install that manages its Secrets itself.

Takes (dict "root" . "area" <area>). The name is spelled in Go too (natsLoginSecretName in
backend/cli/bootstrap/natsloginsecret.go); TestTheChartMountsEachAreaItsOwnBrokerLogin holds the two
together.
*/}}
{{- define "devicechain.natsLoginSecret" -}}
{{- get ((.root.Values.instance.natsLoginSecrets) | default dict) .area | default (printf "dci-%s-nats-%s" .root.Values.instance.id .area) -}}
{{- end -}}

{{/*
devicechain.areaBoundAreas — the functional areas that obtain service tokens ONLY through the
area-bound mint: each presents a credential of its own, the token's subject is that area and nothing
else, and user-management enforces the area's authority ceiling on every token minted that way.
Each of them mounts a REDUCED instance document (devicechain.areaDocument, from
devicechain.areaConfigSecret) in place of the instance document every other area mounts, so its pod
holds neither the shared service secret nor any other shared credential. The Go side is
auth.AreaBoundCallerNames (backend/core/auth); a test holds the two together.
*/}}
{{- define "devicechain.areaBoundAreas" -}}
automation
{{- end -}}

{{/*
devicechain.migrateDocumentAreas — the areas that are NOT area-bound and still mount a REDUCED
document for purpose "migrate" alone, in a pre-upgrade Job that applies the area's schema and needs
the relational store and nothing else: device-management's replacement preflight. Their serving
pods mount the instance document as before. The Go side is config.MigrateDocumentAreas
(backend/core/config/areadoc.go); a test holds the two together.
*/}}
{{- define "devicechain.migrateDocumentAreas" -}}
device-management
{{- end -}}

{{/*
The Secret holding a bound mint credential (key `credential`), mounted into the caller's
Deployment and user-management at /etc/dci-mint/<subject>. Device-management hosts fleet-ota and fleet-commands.
dcctl writes it under dci-<id>-mint-<subject>; instance.areaMintSecrets can name a Secret for
an install that manages its own credentials.

Takes (dict "root" . "area" <area>). The name is spelled in Go too (areaMintSecretName in
backend/cli/bootstrap/areamintsecret.go); TestTheChartMountsAreaMintCredentials holds the two together.
*/}}
{{- define "devicechain.areaMintSecret" -}}
{{- get ((.root.Values.instance.areaMintSecrets) | default dict) .area | default (printf "dci-%s-mint-%s" .root.Values.instance.id .area) -}}
{{- end -}}

{{/*
devicechain.areaDatabaseLoginAreas — the functional areas whose SERVING pods sign in to the
relational store as a login of their own (<instance>_<area>), which owns nothing and may only read
and write rows. Each such area's pods are given that login (DC_RDB_USER / DC_RDB_PASSWORD, from
devicechain.areaDatabaseSecret) and refuse to start without it, and its schema is migrated by its
own pre-install/pre-upgrade migration Job (area-migrate-job.yaml), signed in as the instance's
login. The Go side is config.AreaDatabaseLoginAreas (backend/core/config) and dcctl's
areaLoginWired; tests render the chart and hold all three together.
*/}}
{{- define "devicechain.areaDatabaseLoginAreas" -}}
automation
{{- end -}}

{{/*
devicechain.areaDatabaseLoginKey — the key of the login one area's SERVING pods sign in to the
relational store as, or empty when they use the instance's. device-management and command-delivery
sign in as a login that acts as the owner of their schema and migrate it themselves; dcctl creates
both. The Go side is config.SchemaOwnerLoginKey. Takes (dict "areas" <login areas> "area" <area>).
*/}}
{{- define "devicechain.areaDatabaseLoginKey" -}}
{{- $key := get (dict "device-management" "dm-serve" "command-delivery" "cd-serve") .area -}}
{{- if $key -}}{{ $key }}{{- else if has .area .areas -}}{{ .area }}{{- end -}}
{{- end -}}

{{- define "devicechain.claimReadinessCensusName" -}}
{{- printf "dc-%s-claim-readiness" .Values.instance.id -}}
{{- end -}}

{{- /* The census's release catalogue ConfigMap, named by the digest of its content: it is
immutable, a new catalogue is a new object, and the user-management pod template names it, so a
changed catalogue rolls user-management and no pod ever reads a catalogue it was not started with.
Empty when the census is off or dcctl supplied no catalogue. */}}
{{- define "devicechain.claimReadinessReleaseName" -}}
{{- $census := .Values.claimReadinessCensus | default dict }}
{{- if and $census.enabled $census.release }}
{{- printf "%s-release-%s" (include "devicechain.claimReadinessCensusName" .) ($census.release | sha256sum | trunc 20) -}}
{{- end }}
{{- end -}}

{{- /* Enrolment needs the optional census AND its dcctl-supplied image pins. */}}
{{- define "devicechain.ownerAccount" -}}
{{- if and (eq .area "device-management") ((.root.Values.fleetSnapshotScalePreview | default dict).enabled) -}}
{{- include "devicechain.snapshotScaleCensusName" .root -}}
{{- else -}}
{{- printf "dc-%s-owner-%s" .root.Values.instance.id .area -}}
{{- end -}}
{{- end -}}

{{- define "devicechain.ownerRPCPort" -}}
8445
{{- end -}}

{{- define "devicechain.usageReportsName" -}}
{{- printf "dc-%s-usage" .Values.instance.id -}}
{{- end -}}

{{- define "devicechain.snapshotScaleCensusName" -}}
{{- printf "dc-%s-snapshot-scale" .Values.instance.id -}}
{{- end -}}

{{/*
devicechain.deviceAffinityOn — "true" when device-state is enabled and its configuration says
projection.deviceAffinity is "on", and empty otherwise. Only then does the chart render the affinity
bootstrap Job (device-state-affinity-job.yaml) and give device-state's pods their own database login;
with it off (the default) neither exists and the render is byte-identical to a chart without them.

🔴 READ AS THE SERVICE READS IT. device-state decodes its configuration with encoding/json, which
matches keys case-insensitively and, given two spellings of one field, applies both in document order
(the ConfigMap's JSON is key-sorted, so in sorted order), the later winning — and two spellings of
`projection` merge into one struct. So every spelling is visited in sorted order and the last
deviceAffinity wins, exactly as the pod will decide. A value that is not the string "on" (an
unquoted YAML `on` is a boolean, which the service refuses) is not on.
*/}}
{{- define "devicechain.deviceAffinityOn" -}}
{{- $enabled := splitList "," (include "devicechain.enabledAreas" .) -}}
{{- if has "device-state" $enabled -}}
{{- $areaCfg := get (.Values.functionalAreas | default dict) "device-state" | default dict -}}
{{- $cfg := get $areaCfg "config" | default dict -}}
{{- $mode := "" -}}
{{- range $k := keys $cfg | sortAlpha -}}
{{- $p := get $cfg $k -}}
{{- if and (eq (lower $k) "projection") (kindIs "map" $p) -}}
{{- range $k2 := keys $p | sortAlpha -}}
{{- if eq (lower $k2) "deviceaffinity" -}}
{{- $v := get $p $k2 -}}
{{- $mode = ternary $v "" (kindIs "string" $v) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if eq $mode "on" -}}true{{- end -}}
{{- end -}}
{{- end -}}

{{/*
The Secret holding the device-state schema OWNER's login (keys `username` and `password`) on an
affinity instance (devicechain.deviceAffinityOn): <instance>_device-state-owner, which owns the
device-state schema and writes the affinity marker. Mounted into the affinity bootstrap Job ALONE,
never into a serving pod. dcctl writes it under dci-<id>-rdb-device-state-owner;
instance.areaDatabaseSecrets.device-state-owner overrides the name.
*/}}
{{- define "devicechain.deviceAffinityOwnerSecret" -}}
{{- get ((.Values.instance.areaDatabaseSecrets) | default dict) "device-state-owner" | default (printf "dci-%s-rdb-device-state-owner" .Values.instance.id) -}}
{{- end -}}

{{/*
The Secret holding one area's OWN relational-store login (keys `username` and `password`),
projected as DC_RDB_USER / DC_RDB_PASSWORD into that area's Deployment and into nothing else — not
even the area's migration Job, which signs in as the instance. dcctl writes it under
dci-<id>-rdb-<area>; instance.areaDatabaseSecrets (area to name) overrides one for an install that
manages its Secrets itself.

Takes (dict "root" . "area" <area>). The name is spelled in Go too (areaDatabaseSecretName in
backend/cli/bootstrap/areadbsecret.go); TestTheChartWiresEachLoginAreasDatabaseLogin holds the two
together.
*/}}
{{- define "devicechain.areaDatabaseSecret" -}}
{{- get ((.root.Values.instance.areaDatabaseSecrets) | default dict) .area | default (printf "dci-%s-rdb-%s" .root.Values.instance.id .area) -}}
{{- end -}}

{{/*
The migration Job of one area: <id>-<area>-migrate, or, when that does not fit the 63 bytes a Job
name may have (the Job controller puts it in a label value), its first 54 bytes, a hyphen and the
first 8 hex digits of the whole name's SHA-256, so two names that agree for 54 bytes stay two Jobs.
The rule is spelled in Go too (areaMigrateJobName in backend/cli/bootstrap/areamigratejob.go), which
is how dcctl finds the Job's log when it fails; a test holds the two together at the longest
instance name dcctl accepts.

Takes (dict "root" . "area" <area>).
*/}}
{{- define "devicechain.areaMigrateJobName" -}}
{{- $name := printf "%s-%s-migrate" .root.Values.instance.id .area -}}
{{- if le (len $name) 63 -}}
{{- $name -}}
{{- else -}}
{{- printf "%s-%s" (trunc 54 $name) (sha256sum $name | trunc 8) -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.areaConfigSecret — the Secret holding one area-bound area's REDUCED instance document
(key `instance`), mounted at /etc/dci-config in place of the instance document. Takes
(dict "root" . "area" <area> "purpose" "runtime"|"migrate"): runtime is dci-<id>-config-<area>, which
the area's pods mount; migrate is dci-<id>-config-<area>-migrate, which only the area's migration Job
mounts (it keeps the database configuration in full, owner credential included), and which no
Deployment may name. The names are spelled in Go too (areaConfigSecretName in
backend/cli/bootstrap/areaconfigsecret.go); a test holds the two together.
*/}}
{{- define "devicechain.areaConfigSecret" -}}
{{- if eq .purpose "runtime" -}}
{{- printf "dci-%s-config-%s" .root.Values.instance.id .area -}}
{{- else if eq .purpose "migrate" -}}
{{- printf "dci-%s-config-%s-migrate" .root.Values.instance.id .area -}}
{{- else -}}
{{- fail (printf "devicechain.areaConfigSecret: unknown purpose %q" .purpose) -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.areaDocumentPaths — the leaf allow-list of an area-bound area's reduced document, one
dotted path per line, for purpose "runtime" or "migrate". 🔴 THE SAME LISTS AS
config.AreaDocumentPaths (backend/core/config/areadoc.go, the emit lists): a test reads this body and
compares, and a second renders the reduction and compares it byte for byte with the Go reducer's.
A key added to the instance document reaches an area-bound area only once its path is added in
both places.
*/}}
{{- define "devicechain.areaDocumentPaths" -}}
{{- if eq . "runtime" -}}
infrastructure.deviceManagement.hostname
infrastructure.deviceManagement.port
infrastructure.graphql.maxSubscriptionMessageBytes
infrastructure.http.trustedProxies
infrastructure.logging.level
infrastructure.metrics.enabled
infrastructure.nats.hostname
infrastructure.nats.port
infrastructure.nats.tls.ca
infrastructure.nats.tls.enabled
infrastructure.shutdown.drainSeconds
infrastructure.shutdown.terminationGracePeriodSeconds
infrastructure.tokenAudience.areaBaseUrl
infrastructure.tokenAudience.enforcement
infrastructure.tokenAudience.externalResources
infrastructure.tokenAudience.mcpResources
infrastructure.tokenAudience.unscopedClientCredentials
infrastructure.tracing.enabled
infrastructure.tracing.endpoint
infrastructure.tracing.insecure
infrastructure.tracing.protocol
infrastructure.tracing.samplingRatio
infrastructure.userManagement.hostname
infrastructure.userManagement.internalPort
infrastructure.userManagement.port
persistence.rdb.configuration.hostname
persistence.rdb.configuration.maxConnections
persistence.rdb.configuration.port
persistence.rdb.configuration.sslMode
persistence.rdb.type
{{- else if eq . "migrate" -}}
persistence.rdb.configuration.hostname
persistence.rdb.configuration.maxConnections
persistence.rdb.configuration.password
persistence.rdb.configuration.port
persistence.rdb.configuration.shards.group
persistence.rdb.configuration.shards.hostname
persistence.rdb.configuration.shards.password
persistence.rdb.configuration.shards.port
persistence.rdb.configuration.shards.sslMode
persistence.rdb.configuration.shards.username
persistence.rdb.configuration.sslMode
persistence.rdb.configuration.username
persistence.rdb.type
{{- else -}}
{{- fail (printf "devicechain.areaDocumentPaths: unknown purpose %q" .) -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.areaDocument — the reduced instance document of one area-bound area, as JSON. Takes
(dict "root" . "area" <area> "purpose" "runtime"|"migrate"). The chart's copy of
config.AreaDocument, held to it byte for byte by a test: the instance document
(devicechain.instanceConfig) reduced to the leaves devicechain.areaDocumentPaths names, keys sorted,
written by toJson. Like the Go reducer it FAILS, never drops, on a key that matches an allowed key
only when case is ignored (the services' decoder would load it), on an object where a leaf is
expected, and on a result with no keys. Only for inline config: under instance.existingSecret the
chart cannot read the document, and dcctl (or whoever supplies the Secrets) writes the reduction.
*/}}
{{- define "devicechain.areaDocument" -}}
{{- $migrateOnly := and (eq .purpose "migrate") (has .area (splitList "," (include "devicechain.migrateDocumentAreas" .root))) -}}
{{- if not (or $migrateOnly (has .area (splitList "," (include "devicechain.areaBoundAreas" .root)))) -}}
  {{- fail (printf "devicechain.areaDocument: %q is not an area-bound area" .area) -}}
{{- end -}}
{{- $tree := dict -}}
{{- range $p := splitList "\n" (include "devicechain.areaDocumentPaths" .purpose) -}}
  {{- $n := $tree -}}
  {{- range $k := splitList "." (trim $p) -}}
    {{- if not (hasKey $n $k) -}}{{- $_ := set $n $k dict -}}{{- end -}}
    {{- $n = get $n $k -}}
  {{- end -}}
{{- end -}}
{{- $doc := include "devicechain.instanceConfig" .root | fromJson -}}
{{- $out := include "devicechain.areaDocumentObject" (dict "in" $doc "tree" $tree "path" "") | fromJson -}}
{{- if empty $out -}}
  {{- fail (printf "the reduced configuration document for area %s (%s) has no keys: the instance configuration carries none of the keys the area needs" .area .purpose) -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/* One object of devicechain.areaDocument, as JSON. Takes (dict "in" <object> "tree" <path tree> "path" <dotted path>). */}}
{{- define "devicechain.areaDocumentObject" -}}
{{- $tree := .tree -}}
{{- $path := .path -}}
{{- $in := .in -}}
{{- $out := dict -}}
{{- range $key := keys $in | sortAlpha -}}
  {{- $kp := $key -}}
  {{- if $path -}}{{- $kp = printf "%s.%s" $path $key -}}{{- end -}}
  {{- $v := get $in $key -}}
  {{- if not (hasKey $tree $key) -}}
    {{- range $allowed := keys $tree -}}
      {{- if eq (lower $allowed) (lower $key) -}}
        {{- fail (printf "the instance configuration key %s matches an allowed key of the area-bound area's document only when case is ignored; keys are matched exactly" $kp) -}}
      {{- end -}}
    {{- end -}}
  {{- else -}}
    {{- $child := get $tree $key -}}
    {{- if empty $child -}}
      {{- if kindIs "map" $v -}}
        {{- fail (printf "the instance configuration key %s holds an object where a value is expected" $kp) -}}
      {{- end -}}
      {{- if kindIs "slice" $v -}}
        {{- range $e := $v -}}
          {{- if or (kindIs "map" $e) (kindIs "slice" $e) -}}
            {{- fail (printf "the instance configuration key %s holds an object where a value is expected" $kp) -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
      {{- $_ := set $out $key $v -}}
    {{- else if kindIs "invalid" $v -}}
    {{- else if kindIs "map" $v -}}
      {{- $o := include "devicechain.areaDocumentObject" (dict "in" $v "tree" $child "path" $kp) | fromJson -}}
      {{- if $o -}}{{- $_ := set $out $key $o -}}{{- end -}}
    {{- else if kindIs "slice" $v -}}
      {{- $list := list -}}
      {{- range $e := $v -}}
        {{- if not (kindIs "map" $e) -}}
          {{- fail (printf "the instance configuration key %s holds an array element that is not an object" $kp) -}}
        {{- end -}}
        {{- $list = append $list (include "devicechain.areaDocumentObject" (dict "in" $e "tree" $child "path" $kp) | fromJson) -}}
      {{- end -}}
      {{- $_ := set $out $key $list -}}
    {{- else -}}
      {{- fail (printf "the instance configuration key %s holds a value where an object is expected" $kp) -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/*
devicechain.areaConfigChecksum — the checksum/instance-secret annotation of an area-bound area's pods:
the sha256 of the runtime document they mount. Takes (dict "root" . "area" <area>). Inline, the
chart hashes the reduction it renders; under instance.existingSecret it is
instance.areaConfigChecksums.<area>, required and shape-checked by
devicechain.validateAreaConfigSource. It is the RUNTIME document's digest and not the instance
document's: a broker CA change rolls the area, and a change to a credential the area never holds
(the database owner's password, the shared service secret, the root key) does not.
*/}}
{{- define "devicechain.areaConfigChecksum" -}}
{{- if .root.Values.instance.existingSecret | default "" -}}
{{- get (.root.Values.instance.areaConfigChecksums | default dict) .area -}}
{{- else -}}
{{- include "devicechain.areaDocument" (dict "root" .root "area" .area "purpose" "runtime") | sha256sum -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.validateAreaConfigSource — what an enabled area-bound area needs to render, checked on
both config paths (it is called beside devicechain.validateInstanceConfigSource, outside the inline
Secret's block):

  - under instance.existingSecret, instance.areaConfigChecksums.<area>, a sha256 shape-checked as
    instance.existingSecretChecksum is, for the same reason: it becomes a pod annotation;
  - inline, a broker that authenticates: an area-bound area holds no broker login, which is a
    boundary only while the broker refuses a connection that presents none;
  - on both, nothing in the pod that could hand the area a credential the reduced document withholds:
    no extraEnv entry with a valueFrom (a secretKeyRef there is how a shared Secret would come back),
    and no filesystem object-store mount (blobStorage.mountAreas).
*/}}
{{- define "devicechain.validateAreaConfigSource" -}}
{{- $root := . -}}
{{- $enabled := splitList "," (include "devicechain.enabledAreas" .) -}}
{{- range $area := splitList "," (include "devicechain.areaBoundAreas" .) -}}
{{- if has $area $enabled -}}
  {{- if $root.Values.instance.existingSecret | default "" -}}
    {{- $sum := get ($root.Values.instance.areaConfigChecksums | default dict) $area | default "" -}}
    {{- if not $sum -}}
      {{- fail (printf "instance.existingSecret is set and area %s is enabled, so instance.areaConfigChecksums.%s must be set too: the sha256 of the `instance` document in Secret %s, the reduced configuration the area mounts in place of the instance document. The chart cannot read that Secret, so without the digest a change to it would roll no pods." $area $area (include "devicechain.areaConfigSecret" (dict "root" $root "area" $area "purpose" "runtime"))) -}}
    {{- end -}}
    {{- if not (regexMatch "^[0-9a-f]{64}$" $sum) -}}
      {{- fail (printf "instance.areaConfigChecksums.%s must be a sha256 digest, 64 lowercase hex characters, and is %q. It becomes a pod annotation, so anything else would either render as a constant or corrupt the pod template." $area $sum) -}}
    {{- end -}}
  {{- else -}}
    {{- $auth := ((($root.Values.instance.config | default dict).infrastructure | default dict).nats | default dict).auth | default dict -}}
    {{- if not (or (get $auth "user") (get $auth "areaLogins") (get $auth "calloutIssuerPublic") (get $auth "calloutIssuerSeed")) -}}
      {{- fail (printf "area %s is enabled, but instance.config.infrastructure.nats.auth configures no broker authentication. An area-bound area holds no broker login, and that keeps it off the broker only while the broker refuses a connection presenting none. Configure broker authentication (dcctl bootstrap does), or leave %s disabled." $area $area) -}}
    {{- end -}}
  {{- end -}}
  {{- range $e := (get ($root.Values.functionalAreas | default dict) $area | default dict).extraEnv | default list -}}
    {{- if hasKey $e "valueFrom" -}}
      {{- fail (printf "functionalAreas.%s.extraEnv entry %q has a valueFrom. Area %s is area-bound: its pod mounts a reduced configuration document so that it holds no shared credential, and a valueFrom (a secretKeyRef in particular) is how one would come back. Give it a literal value, or remove it." $area (toString (get $e "name")) $area) -}}
    {{- end -}}
  {{- end -}}
  {{- if has $area (include "devicechain.blobMountAreas" $root | fromJsonArray) -}}
    {{- fail (printf "blobStorage.mountAreas names %s, an area-bound area. Its pod holds no shared store or credential; remove it from the list." $area) -}}
  {{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The per-service config ConfigMap name. */}}
{{- define "devicechain.microserviceConfigMap" -}}
{{- printf "dct-%s-config" .Values.instance.id -}}
{{- end -}}

{{/*
The object-store backend config block (instance.config.infrastructure.blob, ADR-058),
resolved safely to an empty dict when absent — e.g. under instance.existingSecret, where
the config is managed out-of-band and not visible to the chart. Returned as JSON for the
caller to fromJson. Shared by the blob PVC template and the deployment mount so both read
the exact same backend + directory.
*/}}
{{- define "devicechain.blobBackendConfig" -}}
{{- ((.Values.instance.config | default dict).infrastructure | default dict).blob | default dict | toJson -}}
{{- end -}}

{{/*
The filesystem object-store PVC name: blobStorage.persistence.existingClaim when supplied,
else the chart-created default. Shared by the PVC template and the deployment volume so a
rendered claim and its mount always agree.
*/}}
{{- define "devicechain.blobClaimName" -}}
{{- $p := (.Values.blobStorage | default dict).persistence | default dict -}}
{{- $p.existingClaim | default (printf "dci-%s-blob" .Values.instance.id) -}}
{{- end -}}

{{/*
devicechain.foldedKeyOnce fails the render when a map holds the same key twice under different
capitalisation (sources and Sources). The service decodes like encoding/json, which keeps only the
last one it reads, and Go map order is not that order, so the chart could not say which one is
live. Takes {map, key (lower case), where}.
*/}}
{{- define "devicechain.foldedKeyOnce" -}}
{{- $key := .key -}}
{{- $where := .where -}}
{{- $n := 0 -}}
{{- range $k, $_ := .map -}}{{- if eq (lower $k) $key -}}{{- $n = add1 $n -}}{{- end -}}{{- end -}}
{{- if gt $n 1 -}}
{{- fail (printf "%s sets the key %q more than once under different capitalisation. The service keeps only the last one it reads and the chart cannot tell which that is, so keep one." $where $key) -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.sparkplugCommandsEnabled renders "true" when some Sparkplug source of this install
turns the command downlink on (functionalAreas.sparkplug-ingest.config.sources[].commands.enabled),
and "" otherwise. It is the one place that fact is read, so the flag command-delivery receives
and the refusals below cannot disagree about it.

The service decodes its configuration the way encoding/json does, which matches keys without
regard to case, so every key is found the same way here: a block spelled Commands/Enabled turns
the downlink on in the service, and a chart that missed it would leave command-delivery refusing
every Sparkplug command while the adapter was ready to send them.

It fails the render, rather than leaving the pod to find out, when the downlink is on but
  - command-delivery is not among the enabled areas (the adapter claims, parks and answers every
    command through it, so with the area absent each command would sit unclaimed), or
  - infrastructure.commandDelivery has no hostname or port (the adapter has nowhere to reach it), or
  - enabled is not a boolean (a string "true" would be refused by the service at start).
*/}}
{{- define "devicechain.sparkplugCommandsEnabled" -}}
{{- $areas := splitList "," (include "devicechain.enabledAreas" .) -}}
{{- $on := false -}}
{{- if has "sparkplug-ingest" $areas -}}
{{- $cfg := get (get (.Values.functionalAreas | default dict) "sparkplug-ingest" | default dict) "config" | default dict -}}
{{- $_ := include "devicechain.foldedKeyOnce" (dict "map" $cfg "key" "sources" "where" "functionalAreas.sparkplug-ingest.config") -}}
{{- range $k, $sources := $cfg -}}
{{- if eq (lower $k) "sources" -}}
{{- range $src := ($sources | default list) -}}
{{- $_ := include "devicechain.foldedKeyOnce" (dict "map" $src "key" "commands" "where" "A Sparkplug source") -}}
{{- range $sk, $sv := $src -}}
{{- if eq (lower $sk) "commands" -}}
{{- $_ := include "devicechain.foldedKeyOnce" (dict "map" ($sv | default dict) "key" "enabled" "where" "A Sparkplug source's commands block") -}}
{{- range $ck, $cv := ($sv | default dict) -}}
{{- if eq (lower $ck) "enabled" -}}
{{- if not (kindIs "bool" $cv) -}}
{{- fail (printf "functionalAreas.sparkplug-ingest.config.sources[].commands.enabled must be true or false (got %v)" $cv) -}}
{{- end -}}
{{- if $cv -}}{{- $on = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $on -}}
{{- if not (has "command-delivery" $areas) -}}
{{- fail "a Sparkplug source has commands.enabled, which needs command-delivery: the adapter claims, parks and answers every command through it. Enable the area (it is part of every profile except ingest-only and telemetry), or turn commands off on the source." -}}
{{- end -}}
{{- $cd := (((.Values.instance.config | default dict).infrastructure | default dict).commandDelivery | default dict) -}}
{{- if or (not $cd.hostname) (not $cd.port) -}}
{{- fail "a Sparkplug source has commands.enabled, but instance.config.infrastructure.commandDelivery has no hostname and port, so sparkplug-ingest could not reach command-delivery. Restore the chart default (hostname command-delivery, port 8080) or turn commands off on the source." -}}
{{- end -}}
true
{{- end -}}
{{- end -}}

{{/*
devicechain.lpwanDownlinkEnabled renders "true" when the outbound-connectors area turns the LoRaWAN
command downlink on (functionalAreas.outbound-connectors.config.lpwanDownlink.enabled), and "" otherwise.
It is the one place that fact is read, so the flag command-delivery receives and the refusals below
cannot disagree about it. Keys are matched without regard to case, as the service decodes them.

It fails the render, rather than leaving the pod to find out, when the downlink is on but
  - enabled is not a boolean (a string "true" would be refused by the service at start), or
  - outbound-connectors is not among the enabled areas (the flag would then say commands are
    deliverable while nothing reads them), or
  - command-delivery or device-management is not among the enabled areas (the adapter claims and
    answers each command through the first and reads the device's DevEUI from the second), or
  - infrastructure.commandDelivery or infrastructure.deviceManagement has no hostname or port.
*/}}
{{- define "devicechain.lpwanDownlinkEnabled" -}}
{{- $areas := splitList "," (include "devicechain.enabledAreas" .) -}}
{{- $cfg := get (get (.Values.functionalAreas | default dict) "outbound-connectors" | default dict) "config" | default dict -}}
{{- $on := false -}}
{{- range $k, $block := $cfg -}}
{{- if eq (lower $k) "lpwandownlink" -}}
{{- range $bk, $bv := ($block | default dict) -}}
{{- if eq (lower $bk) "enabled" -}}
{{- if not (kindIs "bool" $bv) -}}
{{- fail (printf "functionalAreas.outbound-connectors.config.lpwanDownlink.enabled must be true or false (got %v)" $bv) -}}
{{- end -}}
{{- if $bv -}}{{- $on = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $on -}}
{{- if not (has "outbound-connectors" $areas) -}}
{{- fail "functionalAreas.outbound-connectors.config.lpwanDownlink.enabled is set, but outbound-connectors is not an enabled area, so nothing would send the downlinks. Enable the area or turn the downlink off." -}}
{{- end -}}
{{- if not (has "command-delivery" $areas) -}}
{{- fail "the LoRaWAN command downlink is enabled, which needs command-delivery: the adapter claims and answers every command through it. Enable the area or turn the downlink off." -}}
{{- end -}}
{{- if not (has "device-management" $areas) -}}
{{- fail "the LoRaWAN command downlink is enabled, which needs device-management: the adapter reads each device's DevEUI from it. Enable the area or turn the downlink off." -}}
{{- end -}}
{{- $infra := ((.Values.instance.config | default dict).infrastructure | default dict) -}}
{{- $cd := ($infra.commandDelivery | default dict) -}}
{{- if or (not $cd.hostname) (not $cd.port) -}}
{{- fail "the LoRaWAN command downlink is enabled, but instance.config.infrastructure.commandDelivery has no hostname and port, so outbound-connectors could not reach command-delivery. Restore the chart default or turn the downlink off." -}}
{{- end -}}
{{- $dm := ($infra.deviceManagement | default dict) -}}
{{- if or (not $dm.hostname) (not $dm.port) -}}
{{- fail "the LoRaWAN command downlink is enabled, but instance.config.infrastructure.deviceManagement has no hostname and port, so outbound-connectors could not reach device-management. Restore the chart default or turn the downlink off." -}}
{{- end -}}
true
{{- end -}}
{{- end -}}

{{/*
devicechain.commandDeliveryMergedConfig is the config command-delivery actually receives, as JSON:
the operator's explicit value with sparkplugCommands set to true exactly when
devicechain.sparkplugCommandsEnabled says some source sends commands. Nobody authors that key. A
hand-set copy, in any spelling, fails the render: a value that can be written independently of the
sources is a value that can say "Sparkplug commands are deliverable" while no source sends them, or
the reverse, and command-delivery's verdict for every Sparkplug device follows it.

The explicit config is COPIED first -- `set` on a dict from .Values would edit the values
themselves, and every later template would see the edit.
*/}}
{{- define "devicechain.commandDeliveryMergedConfig" -}}
{{- $cfg := deepCopy (get (get (.Values.functionalAreas | default dict) "command-delivery" | default dict) "config" | default dict) -}}
{{- range $k, $_ := $cfg -}}
{{- if eq (lower $k) "sparkplugcommands" -}}
{{- fail "functionalAreas.command-delivery.config.sparkplugCommands is derived by the chart from the Sparkplug sources' commands.enabled and cannot be set by hand. Set commands.enabled on the source in functionalAreas.sparkplug-ingest.config.sources instead." -}}
{{- end -}}
{{- end -}}
{{- range $k, $_ := $cfg -}}
{{- if eq (lower $k) "lpwandownlink" -}}
{{- fail "functionalAreas.command-delivery.config.lpwanDownlink is derived by the chart from functionalAreas.outbound-connectors.config.lpwanDownlink.enabled and cannot be set by hand. Set lpwanDownlink.enabled on the outbound-connectors area instead." -}}
{{- end -}}
{{- end -}}
{{- if include "devicechain.sparkplugCommandsEnabled" . -}}
{{- $_ := set $cfg "sparkplugCommands" true -}}
{{- end -}}
{{- if include "devicechain.lpwanDownlinkEnabled" . -}}
{{- $_ := set $cfg "lpwanDownlink" true -}}
{{- end -}}
{{- $cfg | toJson -}}
{{- end -}}

{{/*
devicechain.eventSourcesMergedConfig is the config event-sources actually receives, as JSON: the
operator's explicit value with lpwanDownlink set to true exactly when
devicechain.lpwanDownlinkEnabled says the LoRaWAN downlink is on. Nobody authors that key. It tells the
inbound-integration route to carry a network server's reports about downlinks (a ChirpStack ack or
txack) to the adapter that settles confirmed downlinks, and a value that could be written independently
of the outbound-connectors area could make the route take reports nothing reads, or ignore reports
something waits for. A hand-set copy, in any spelling, fails the render.

The explicit config is COPIED first -- `set` on a dict from .Values would edit the values themselves.
*/}}
{{- define "devicechain.eventSourcesMergedConfig" -}}
{{- $cfg := deepCopy (get (get (.Values.functionalAreas | default dict) "event-sources" | default dict) "config" | default dict) -}}
{{- range $k, $_ := $cfg -}}
{{- if eq (lower $k) "lpwandownlink" -}}
{{- fail "functionalAreas.event-sources.config.lpwanDownlink is derived by the chart from functionalAreas.outbound-connectors.config.lpwanDownlink.enabled and cannot be set by hand. Set lpwanDownlink.enabled on the outbound-connectors area instead." -}}
{{- end -}}
{{- end -}}
{{- if include "devicechain.lpwanDownlinkEnabled" . -}}
{{- $_ := set $cfg "lpwanDownlink" true -}}
{{- end -}}
{{- $cfg | toJson -}}
{{- end -}}

{{/*
The per-service config ConfigMap `data` block: one key per enabled area. Factored
out so the rendered ConfigMap and the E8 checksum annotation are computed from the
exact same source. Takes the root context.
*/}}
{{- define "devicechain.microserviceConfig" -}}
{{- $root := . -}}
{{- /* Evaluated here, not only where command-delivery's config is built: the refusals inside it
       are about command-delivery being ABSENT, and that branch never runs then. */ -}}
{{- $_ := include "devicechain.sparkplugCommandsEnabled" $root -}}
{{- $_ := include "devicechain.lpwanDownlinkEnabled" $root -}}
{{- range $area := splitList "," (include "devicechain.enabledAreas" $root) }}
{{- $areaCfg := get ($root.Values.functionalAreas | default dict) $area | default dict }}
{{- $cfg := get $areaCfg "config" | default dict }}
{{- if eq $area "mcp" }}
{{- $cfg = include "devicechain.mcpMergedConfig" $root | fromJson }}
{{- include "devicechain.validateMcpConfig" (dict "root" $root "cfg" $cfg) }}
{{- else if eq $area "user-management" }}
{{- $cfg = include "devicechain.userManagementMergedConfig" $root | fromJson }}
{{- else if eq $area "update-management" }}
{{- $cfg = include "devicechain.updateManagementMergedConfig" $root | fromJson }}
{{- else if eq $area "command-delivery" }}
{{- $cfg = include "devicechain.commandDeliveryMergedConfig" $root | fromJson }}
{{- else if eq $area "event-sources" }}
{{- $cfg = include "devicechain.eventSourcesMergedConfig" $root | fromJson }}
{{- end }}
{{ $area }}: {{ $cfg | toJson | quote }}
{{- end }}
{{- end -}}

{{/*
devicechain.publicOrigin is the external origin this instance is reachable on
(scheme + ingress host) — the base every externally-meaningful URL derives from.
Lowercased: an OAuth issuer must be lowercase or user-management's validateIssuerUrl
rejects it and the service CrashLoops. Empty when there is no ingress, since then
there is no external origin to speak of.
*/}}
{{- define "devicechain.publicOrigin" -}}
{{- if and .Values.ingress.enabled .Values.ingress.host -}}
{{- $scheme := "http" -}}
{{- if .Values.ingress.tls.enabled -}}{{- $scheme = "https" -}}{{- end -}}
{{- printf "%s://%s" $scheme (.Values.ingress.host | lower) -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.mcpDerivedConfig supplies mcp's two REQUIRED urls (ADR-047) from the
ingress, as JSON, so the area comes up on a profile that ships it rather than
CrashLooping on config the operator had no way to know it owed. An explicit
functionalAreas.mcp.config value always wins over these.

The /api/<area> prefix is the ingress convention (see gateway.yaml), and issuerUrl
MUST equal user-management's auth.issuerUrl byte-for-byte — an RFC 8414 issuer is
compared exactly, not parsed — so both derive from the one origin above rather than
being spelled out twice. Renders {} with no ingress: there is no origin to derive
from, and mcp then fails startup closed on its own required-field check, which is
the honest outcome for an externally-facing OAuth resource server with no external
address.
*/}}
{{- define "devicechain.mcpDerivedConfig" -}}
{{- $origin := include "devicechain.publicOrigin" . -}}
{{- if $origin -}}
{{- dict "resourceUrl" (printf "%s/api/mcp" $origin) "issuerUrl" (printf "%s/api/user-management" $origin) | toJson -}}
{{- else -}}
{{- dict | toJson -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.validateMcpConfig fails the render when mcp's required URLs are absent or
unusable, rather than letting the pod CrashLoop on its own config check where the
reason is a log line away. Takes a dict {root, cfg} of the FINAL merged config.

The http case is the sharp one: mcp accepts http only for a loopback host, so a
no-TLS ingress on a real hostname derives a URL it will reject at startup. dcctl
guards the same combination for Grafana SSO; this is the chart-side equivalent.

🔴 The loopback test reads the host out of THE URL BEING VALIDATED, not out of
ingress.host, and that is the whole point of the check. It used to read ingress.host,
which is only the same string while the URL was derived from the ingress. An operator
who set functionalAreas.mcp.config.resourceUrl explicitly — the documented escape hatch,
and the only way to point mcp at a host the chart does not own — had it validated
against a completely different host: http://localhost:8080 on an instance whose ingress
host is iot.example.com failed the render for "not a loopback host" while being exactly
what the service accepts (its own check parses the URL and compares its hostname). It
errs toward refusing, so nothing shipped broken, but the reason it gave was about a
host that had nothing to do with the value.

Port included or not makes no difference here: urlParse's `hostname` drops it, which is
also what the service's own url.Hostname() comparison does.
*/}}
{{- define "devicechain.validateMcpConfig" -}}
{{- $cfg := .cfg -}}
{{- range $field := list "resourceUrl" "issuerUrl" -}}
  {{- $v := get $cfg $field | default "" -}}
  {{- if not $v -}}
    {{- fail (printf "mcp: %s is required and could not be derived — the area is enabled (profile \"full\" ships it) but no ingress is configured to derive it from. Set ingress.enabled + ingress.host, or set functionalAreas.mcp.config.%s explicitly." $field $field) -}}
  {{- end -}}
  {{- $host := (urlParse $v).hostname | default "" | lower -}}
  {{- $loopback := or (eq $host "localhost") (eq $host "127.0.0.1") (eq $host "::1") -}}
  {{- if and (hasPrefix "http://" $v) (not $loopback) -}}
    {{- fail (printf "mcp: %s would be %q, whose host %q is not a loopback address — mcp rejects that at startup, because it allows http only for localhost, 127.0.0.1 or ::1. Set ingress.tls.enabled=true, use ingress.host=localhost, or set functionalAreas.mcp.config.%s to an https URL." $field $v $host $field) -}}
  {{- end -}}
  {{- if hasSuffix "/" $v -}}
    {{- fail (printf "mcp: %s is %q, which ends with a trailing slash. mcp refuses that at startup: the identifier is compared byte-for-byte as the token audience and as the `resource` field of its metadata document, so it must have exactly one spelling. Drop the trailing slash." $field $v) -}}
  {{- end -}}
{{- end -}}

{{/*
🔴 AN OVERRIDE THE INGRESS CANNOT ROUTE IS REFUSED, RATHER THAN RENDERED AND LEFT TO
FAIL AS A CLIENT PROBLEM. The identifier is not only a name: it is the URL a client
POSTs to, and the origin it derives the metadata location from. Under an ingress, the
only identifier this chart actually routes is the derived one — the /api/mcp rule is
keyed on the area name and every rule is keyed on ingress.host. An override pointing
anywhere else rendered cleanly and produced an instance whose tokens are bound to an
identifier no route delivers and whose metadata document sits on a different host. The
chart could see that and said nothing.

The loopback exception is the reason the override exists at all: a port-forwarded or
locally-run mcp is reached at http://localhost:<port>, which no ingress rule serves and
none needs to.
*/}}
{{- if .root.Values.ingress.enabled -}}
  {{- $v := get $cfg "resourceUrl" | default "" -}}
  {{- $host := (urlParse $v).hostname | default "" | lower -}}
  {{- $loopback := or (eq $host "localhost") (eq $host "127.0.0.1") (eq $host "::1") -}}
  {{- $derived := get (include "devicechain.mcpDerivedConfig" .root | fromJson) "resourceUrl" | default "" -}}
  {{- if and (not $loopback) (ne $v $derived) -}}
    {{- fail (printf "mcp: resourceUrl is %q, but this instance's ingress only routes %q. That identifier is the URL a client POSTs to as well as the name its token is bound to, so an unrouted one yields tokens for an address that answers nothing and a metadata document on the wrong host. Either leave it unset (it is derived from the ingress), set it to %q, or point it at a loopback address if you are reaching mcp by port-forward rather than through the ingress." $v $derived $derived) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.mcpMergedConfig is the config mcp actually receives, as JSON: the explicit
functionalAreas.mcp.config merged over the ingress-derived defaults. Merged into a FRESH
dict, so the explicit config wins and .Values is never mutated.

🔴 It is ONE definition because two templates now depend on it and they must not
disagree. microserviceConfig hands resourceUrl to the service as its token audience and
as the `resource` field of its metadata document; gateway.yaml routes the path that
document is fetched at, which is derived from the same identifier. Two derivations would
let the routed path drift away from the identifier with nothing to notice — and a
metadata document reachable at a path that does not match its own `resource` field is
rejected by the client rather than used.
*/}}
{{- define "devicechain.mcpMergedConfig" -}}
{{- $explicit := get (get (.Values.functionalAreas | default dict) "mcp" | default dict) "config" | default dict -}}
{{- merge (dict) $explicit (include "devicechain.mcpDerivedConfig" . | fromJson) | toJson -}}
{{- end -}}

{{/*
devicechain.mcpResourceUrl is mcp's FINAL resource identifier. Empty when there is
neither an explicit value nor an ingress to derive one from, which is the state
validateMcpConfig fails the render on.
*/}}
{{- define "devicechain.mcpResourceUrl" -}}
{{- get (include "devicechain.mcpMergedConfig" . | fromJson) "resourceUrl" | default "" -}}
{{- end -}}

{{/*
devicechain.userManagementDerivedIssuerUrl is the issuer user-management gets when the
operator sets none: the ingress origin plus /api/user-management, the SAME value mcp
derives for itself (devicechain.mcpDerivedConfig), so the two agree byte for byte because
they come from one place.

It is derived ONLY WHEN IT WOULD BE ACCEPTED. user-management's configuration validator
refuses an http issuer on anything but a loopback host, and a rendered value it refuses
would not be a default, it would be a service that CrashLoops. So the origin must be https
(ingress.tls.enabled) or a loopback host (localhost, 127.0.0.1, ::1). Otherwise this renders
empty and the OAuth authorization server and single sign-on stay off -- which
templates/NOTES.txt says out loud, rather than leaving the operator to infer it from a
missing login button.

WHY DERIVE AT ALL. Single sign-on, and the OAuth authorization server MCP depends on, both
need the instance's public address (a sign-in has to return to somewhere) and both used to
be off by default behind a switch nobody was told to throw. Setting the issuer changes the
`iss` claim of every token minted afterwards, but nothing pins `iss` -- the platform's
validators select keys by `kid` -- so tokens already issued keep working until they expire.
*/}}
{{- define "devicechain.userManagementDerivedIssuerUrl" -}}
{{- $origin := include "devicechain.publicOriginServable" . -}}
{{- if $origin -}}
{{- printf "%s/api/user-management" $origin -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.publicOriginServable is the public origin ONLY WHEN a service would accept an
identifier built from it: https, or a loopback host (localhost, 127.0.0.1, ::1). A plain-http
ingress on a real host renders empty. It is the one guard the OAuth issuer and the
token-audience base URL share, so the two cannot disagree about when an instance has a public
identity at all: both are validated at startup by a rule that refuses http on a real host, and
a rendered value it refuses is not a default but a pod that crash-loops.
*/}}
{{- define "devicechain.publicOriginServable" -}}
{{- $origin := include "devicechain.publicOrigin" . -}}
{{- if $origin -}}
{{- $host := .Values.ingress.host | lower -}}
{{- $loopback := or (eq $host "localhost") (eq $host "127.0.0.1") (eq $host "::1") -}}
{{- if or (hasPrefix "https://" $origin) $loopback -}}
{{- $origin -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.tokenAudienceBaseUrl is <origin>/api, the base each area's token audience is
built from (infrastructure.tokenAudience.areaBaseUrl), or empty when the origin is not
servable (no ingress, or http on a real host). Empty means no area audience is issuable or
matched, which matches that instance having no OAuth issuer either.

It is also empty when the origin is not a URL the services' validator would accept: a bare
IPv6 address ("::1" renders http://::1), or a host carrying a query, fragment or userinfo.
A rendered value the validator refuses is a crash loop, so the shape is checked here with a
pattern rather than parsed (urlParse aborts the render on exactly the input being guarded).
*/}}
{{- define "devicechain.tokenAudienceBaseUrl" -}}
{{- $origin := include "devicechain.publicOriginServable" . -}}
{{- if $origin -}}
{{- $loopback := has $origin (list "http://localhost" "http://127.0.0.1") -}}
{{- if or (hasPrefix "https://" $origin) $loopback -}}
{{- $base := printf "%s/api" $origin -}}
{{- if regexMatch "^https?://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[^?#@[:space:]]*)?$" $base -}}{{- $base -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.tokenAudienceAreaNames is the platform areas whose resource identifier is an AREA
audience (every area except mcp), as a JSON array. It mirrors the roster in
devicechain.enabledAreas (`$known`).
*/}}
{{- define "devicechain.tokenAudienceAreaNames" -}}
{{- list "user-management" "device-management" "event-sources" "event-management" "device-state" "dashboard-management" "command-delivery" "notification-management" "event-processing" "outbound-connectors" "ai-inference" "sparkplug-ingest" "lwm2m-ingest" "update-management" "automation" | toJson -}}
{{- end -}}

{{/*
devicechain.tokenAudienceEnforced renders "true" when the token-audience check refuses: when
tokenAudience.enforcement is enforce OR unset (the release default is enforce), else nothing.
Only an explicit observe turns it off. It mirrors config.TokenAudienceReleaseDefault, which a
dcctl render test pins.
*/}}
{{- define "devicechain.tokenAudienceEnforced" -}}
{{- $infra := ((.Values.instance.config | default dict).infrastructure | default dict) -}}
{{- if ne (get (get $infra "tokenAudience" | default dict) "enforcement" | default "") "observe" -}}true{{- end -}}
{{- end -}}

{{/*
devicechain.tokenAudienceMcpResources is the MCP resource identifiers tokens may be bound to,
as a JSON array (decode with fromJsonArray): mcp's FINAL resourceUrl (the very value mcp is
handed, devicechain.mcpResourceUrl) when mcp is deployed, else []. Without it every
MCP-forwarded call would be counted a would-reject, and refused once enforcement is on.

The entry is left out, rather than rendered, when the services' validator would refuse it:
the tokenAudience fields additionally require a lowercase scheme and host (which mcp's own
resourceUrl does not), and an mcp override that is a platform area's identifier
(<areaBaseUrl>/<area>) collides with the area set. Leaving it out keeps a value that starts
today from becoming a crash loop. In observe mode the consequence is only that mcp's calls are
counted as carrying an unregistered audience; under enforce (the default) they would be refused,
so the render FAILS instead of dropping the entry silently.
*/}}
{{- define "devicechain.tokenAudienceMcpResources" -}}
{{- $out := list -}}
{{- if has "mcp" (splitList "," (include "devicechain.enabledAreas" .)) -}}
{{- $v := include "devicechain.mcpResourceUrl" . -}}
{{- if $v -}}
{{- /* Scheme and authority as WRITTEN (urlParse normalises the scheme, which would hide an
uppercase one from a comparison of its fields). */ -}}
{{- $head := regexFind "^[^/]*//[^/]*" $v -}}
{{- $base := include "devicechain.tokenAudienceBaseUrl" . -}}
{{- $clash := false -}}
{{- if and $base (hasPrefix (printf "%s/" $base) $v) -}}
{{- $clash = has (trimPrefix (printf "%s/" $base) $v) (include "devicechain.tokenAudienceAreaNames" . | fromJsonArray) -}}
{{- end -}}
{{- if and (eq $head (lower $head)) (not $clash) -}}
{{- $out = append $out $v -}}
{{- else if include "devicechain.tokenAudienceEnforced" . -}}
{{- fail (printf "mcp: resourceUrl %q cannot be registered as a token audience while token audiences are enforced (the default), so every call MCP forwards would be refused. The scheme and host must be lowercase, and the URL must not be one of the platform areas' identifiers (%s/<area>). Lowercase it or move it off those identifiers." $v $base) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/*
The chart-side check on tokenAudience.externalResources: an entry that repeats mcp's resource,
repeats another entry, or sits at or under the platform's own API address (<areaBaseUrl>, so
including every area's identifier) is refused by the services at startup, which is every pod
crash-looping. Refused here with the reason instead. The shape (https, lowercase, no query,
fragment, userinfo or trailing slash) is the values schema's pattern.
*/}}
{{- define "devicechain.validateTokenAudienceExternal" -}}
{{- $infra := ((.Values.instance.config | default dict).infrastructure | default dict) -}}
{{- $ext := (get (get $infra "tokenAudience" | default dict) "externalResources" | default list) -}}
{{- if $ext -}}
{{- $base := include "devicechain.tokenAudienceBaseUrl" . -}}
{{- $mcp := include "devicechain.tokenAudienceMcpResources" . | fromJsonArray -}}
{{- $seen := list -}}
{{- range $e := $ext -}}
  {{- if has $e $seen -}}
    {{- fail (printf "instance.config.infrastructure.tokenAudience.externalResources lists %q twice; a resource may appear once." $e) -}}
  {{- end -}}
  {{- $seen = append $seen $e -}}
  {{- if has $e $mcp -}}
    {{- fail (printf "instance.config.infrastructure.tokenAudience.externalResources lists %q, which is this instance's own MCP resource. Remove it: the MCP resource is registered by the chart." $e) -}}
  {{- end -}}
  {{- if and $base (or (eq $e $base) (hasPrefix (printf "%s/" $base) $e)) -}}
    {{- fail (printf "instance.config.infrastructure.tokenAudience.externalResources lists %q, which is at or under this instance's own API address %q, so it would re-label a platform area as external. Use an address outside it." $e $base) -}}
  {{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.userManagementIssuerUrl is user-management's FINAL issuer, or empty when the
OAuth authorization server and single sign-on are off.

AN EXPLICIT VALUE ALWAYS WINS, an explicit empty string included: setting
functionalAreas.user-management.config.auth.issuerUrl to "" is the way to keep the
authorization server and single sign-on off on an instance that would otherwise derive one.
That is why this checks whether the key is PRESENT rather than whether it is non-empty.
Otherwise the issuer is derived from the ingress (see
devicechain.userManagementDerivedIssuerUrl).

The ingress uses it to decide whether to route the AS metadata document -- with no issuer
there is no AS, and a route to one would be a route to a 404.
*/}}
{{- define "devicechain.userManagementIssuerUrl" -}}
{{- $cfg := get (get (.Values.functionalAreas | default dict) "user-management" | default dict) "config" | default dict -}}
{{- $auth := get $cfg "auth" | default dict -}}
{{- if hasKey $auth "issuerUrl" -}}
{{- get $auth "issuerUrl" | default "" -}}
{{- else -}}
{{- include "devicechain.userManagementDerivedIssuerUrl" . -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.userManagementMergedConfig is the config user-management actually receives, as
JSON: the operator's explicit value with auth.issuerUrl filled in from the ingress when the
operator set none. The explicit config is COPIED first -- `set` on a dict from .Values
would edit the values themselves, and every later template would see the edit.
*/}}
{{- define "devicechain.userManagementMergedConfig" -}}
{{- $cfg := deepCopy (get (get (.Values.functionalAreas | default dict) "user-management" | default dict) "config" | default dict) -}}
{{- $issuer := include "devicechain.userManagementIssuerUrl" . -}}
{{- if $issuer -}}
{{- $auth := get $cfg "auth" | default dict -}}
{{- $_ := set $auth "issuerUrl" $issuer -}}
{{- $_ := set $cfg "auth" $auth -}}
{{- end -}}
{{- $cfg | toJson -}}
{{- end -}}

{{/*
devicechain.updateManagementMergedConfig is the config update-management actually receives, as
JSON: the operator's explicit value with updates.downloadBaseUrl filled in from the public origin
when the operator set none. It is the URL a device is sent to fetch an assigned image from, so it
is derived from the same host the download route is served on (gateway.yaml for the
Ingress front end; the update-management rule of the API route for the Gateway front end, which
share ingress.host and the /api/<area> prefix): <origin>/api/update-management.

An explicit updates.downloadBaseUrl (any key spelling, even "") wins. With no ingress there is no external origin to speak
of, so nothing is derived and the service reports that downloads are not configured (its WARN
at start, and downloadsConfigured=false on updateManagementInfo, which the console surfaces).

Under ingress.tls.enabled=false the derived base is plain http. That is deliberate: a compact lab
needs no TLS, the service WARNs about an http base on a non-loopback host, and a device
refuses an http grant unless told otherwise.

The explicit config is COPIED first -- `set` on a dict from .Values would edit the values
themselves, and every later template would see the edit.
*/}}
{{- define "devicechain.updateManagementMergedConfig" -}}
{{- $cfg := deepCopy (get (get (.Values.functionalAreas | default dict) "update-management" | default dict) "config" | default dict) -}}
{{- $origin := include "devicechain.publicOrigin" . -}}
{{- if $origin -}}
{{- /* The service decodes with encoding/json, which matches keys case-insensitively, so the
       operator's key may be spelled downloadBaseURL (as dcctl's overlay refusal spells it).
       Find both the block and the key the same way, or two spellings render and the derived
       one silently wins. KEY PRESENCE IS INTENT: any spelling, even set to "", is the operator's
       and is left alone ("" disables downloads). */ -}}
{{- $updatesKey := "updates" -}}
{{- range $k, $_ := $cfg -}}{{- if eq (lower $k) "updates" -}}{{- $updatesKey = $k -}}{{- end -}}{{- end -}}
{{- $updates := get $cfg $updatesKey | default dict -}}
{{- $present := false -}}
{{- range $k, $_ := $updates -}}{{- if eq (lower $k) "downloadbaseurl" -}}{{- $present = true -}}{{- end -}}{{- end -}}
{{- if not $present -}}
{{- $_ := set $updates "downloadBaseUrl" (printf "%s/api/update-management" $origin) -}}
{{- $_ := set $cfg $updatesKey $updates -}}
{{- end -}}
{{- end -}}
{{- $cfg | toJson -}}
{{- end -}}

{{/*
devicechain.updateObjectStore is how update-management uses the instance object store: "instance"
(the default; artifact content lives in the store) or "none" (it runs with no store and refuses
artifact uploads loudly). It reads the same merged config the service receives, so the chart and the
service cannot disagree. "none" takes update-management out of the pods that mount the filesystem
volume (devicechain.blobMountAreas / blobConsumers): that is how an instance whose store is a
ReadWriteOnce volume already held by another area can still run the area. Any other value fails the
render rather than being read as the default.
*/}}
{{- define "devicechain.updateObjectStore" -}}
{{- $cfg := include "devicechain.updateManagementMergedConfig" . | fromJson -}}
{{- $mode := "instance" -}}
{{- range $k, $v := $cfg -}}{{- if eq (lower $k) "updates" -}}
{{- range $k2, $v2 := $v -}}{{- if eq (lower $k2) "objectstore" -}}{{- $mode = $v2 -}}{{- end -}}{{- end -}}
{{- end -}}{{- end -}}
{{- if not (has $mode (list "instance" "none")) -}}
{{- fail (printf "functionalAreas.update-management.config.updates.objectStore must be \"instance\" or \"none\" (got %v)" $mode) -}}
{{- end -}}
{{- $mode -}}
{{- end -}}

{{/*
Every profile needs a root key because user-management seals the JWT signing key
under it. The chart can create the dedicated Secret from the inline key. The
full config document needs the same key even when the dedicated Secret is external.
*/}}
{{- define "devicechain.validateSecretsRootKey" -}}
{{- $name := include "devicechain.rootKeySecret" . -}}
{{- $existing := .Values.instance.existingRootKeySecret | default "" -}}
{{- if or $existing .Values.instance.existingSecret -}}
  {{- if ne $existing $name -}}
    {{- fail (printf "Create Secret %s in namespace %s with a rootKey entry containing the instance's base64-encoded 256-bit key, and set instance.existingRootKeySecret=%s. On upgrade copy the existing key." $name (include "devicechain.instanceNamespace" .) $name) -}}
  {{- end -}}
{{- end -}}
{{- if not .Values.instance.existingSecret -}}
{{- $rootKey := "" -}}
{{- with .Values.instance -}}{{- with .config -}}{{- with .infrastructure -}}{{- with .secrets -}}
{{- $rootKey = .rootKey | default "" -}}
{{- end -}}{{- end -}}{{- end -}}{{- end -}}
{{- if not $rootKey -}}
  {{- fail (printf "instance.config.infrastructure.secrets.rootKey is required when Helm writes Secret %s entry instance. Supply a base64-encoded 256-bit key there so v1.11 pods can start, and keep the deployed key unchanged on upgrade." (include "devicechain.instanceConfigSecret" .)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Compare decoded bytes using canonical base64, without echoing key material. */}}
{{- define "devicechain.canonicalRootKey" -}}
{{- $encoded := "" -}}
{{- if kindIs "string" .key -}}
  {{- $encoded = .key | replace "\r" "" | replace "\n" "" -}}
{{- end -}}
{{- if not (regexMatch "^[A-Za-z0-9+/]{43}=$" $encoded) -}}
  {{- fail (printf "%s must contain a base64-encoded 256-bit root key. Use the original key and keep the deployed key unchanged." .location) -}}
{{- end -}}
{{- $encoded | b64dec | b64enc -}}
{{- end -}}

{{/* The runtime decoder (encoding/json) matches JSON field names by Unicode case folding.
Check each spelling: lower folds the Kelvin sign (U+212A) to k, and the long s (U+017F), which
lower leaves alone, is folded to s first. */}}
{{- define "devicechain.configRootKeys" -}}
{{- $keys := list -}}
{{- range $infrastructure, $infra := .config -}}
  {{- if eq (lower (replace "\u017f" "s" $infrastructure)) "infrastructure" -}}
    {{- if not (kindIs "map" $infra) -}}
      {{- fail (printf "%s: infrastructure must be a JSON object" $.where) -}}
    {{- end -}}
    {{- range $secrets, $entries := $infra -}}
      {{- if eq (lower (replace "\u017f" "s" $secrets)) "secrets" -}}
        {{- if not (kindIs "map" $entries) -}}
          {{- fail (printf "%s: infrastructure.secrets must be a JSON object" $.where) -}}
        {{- end -}}
        {{- range $key, $value := $entries -}}
          {{- if eq (lower (replace "\u017f" "s" $key)) "rootkey" -}}
            {{- $keys = append $keys $value -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- $keys | toJson -}}
{{- end -}}

{{/* Run on valid JSON. fromJson keeps only the last value of a repeated member.
Walk the original string tokens and braces to match dcctl's duplicate-member check.
Decode each member name so an escaped spelling counts as the same name. */}}
{{- define "devicechain.refuseRepeatedConfigKeys" -}}
{{- $objects := list -}}
{{- range $token := regexFindAll `"(?:[^"\\]|\\.)*"[ \t\r\n]*:?|\{|\}` .document -1 -}}
  {{- if eq $token "{" -}}
    {{- $objects = append $objects (dict) -}}
  {{- else if eq $token "}" -}}
    {{- $objects = initial $objects -}}
  {{- else if hasSuffix ":" $token -}}
    {{- $key := printf "[%s]" (trimSuffix ":" $token) | fromJsonArray | first -}}
    {{- $object := last $objects -}}
    {{- if hasKey $object $key -}}
      {{- fail (printf "%s has a repeated JSON member. Remove the duplicate key and keep the deployed key unchanged." $.where) -}}
    {{- end -}}
    {{- $_ := set $object $key true -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{- define "devicechain.validateRootKeyExtraEnv" -}}
{{- $keyAreas := splitList "," (include "devicechain.areasUsingRootKey" .) -}}
{{- $rootSecret := include "devicechain.rootKeySecret" . -}}
{{- $root := . -}}
{{- range $area, $values := .Values.functionalAreas -}}
  {{- if not (has $area $keyAreas) -}}
    {{- range $entry := $values.extraEnv | default list -}}
      {{- $ref := (($entry.valueFrom | default dict).secretKeyRef | default dict) -}}
      {{- if or (eq $ref.name $rootSecret) (and (include "devicechain.isInstanceConfigSecret" (dict "root" $root "name" ($ref.name | default ""))) (eq $ref.key "instance")) -}}
        {{- fail (printf "functionalAreas.%s.extraEnv entry %q references Secret %s entry %s, which can expose the instance root key. Remove the reference." $area $entry.name $ref.name $ref.key) -}}
      {{- end -}}
      {{- /* Every versioned mount copy holds the instance entry, root key included, and a render
      that cannot read the cluster cannot tell a copy from an operator's Secret of the same shape:
      the shape is refused, in every render. */ -}}
      {{- if and (eq ($ref.key | toString) "instance") (include "devicechain.isMountCopyShaped" (dict "root" $root "name" $ref.name)) -}}
        {{- fail (printf "functionalAreas.%s.extraEnv entry %q references the instance entry of Secret %s, whose name has the shape of the copies dcctl stages of the instance configuration, which hold the instance root key. Remove the reference, or rename the Secret and the reference." $area ($entry.name | toString) $ref.name) -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/*
The hand-set shutdown refusal, split out of devicechain.instanceConfig so it runs
on BOTH config sources.

🔴 IT WAS INSIDE THE DOCUMENT RENDERER, AND THAT IS EXACTLY THE PLACE IT COULD
STOP RUNNING. Under instance.existingSecret the chart writes no document, so
every check living inside the renderer leaves with it — silently, because a
template that is not rendered raises nothing. Splitting the refusal out lets
devicechain.validateInstanceConfigSource invoke it unconditionally, and the
renderer still invokes it too, so the inline path is unchanged.
*/}}
{{- define "devicechain.validateShutdownNotHandSet" -}}
{{- $infra := ((.Values.instance.config | default dict).infrastructure | default dict) -}}
{{- if hasKey $infra "shutdown" -}}
  {{- fail "instance.config.infrastructure.shutdown is set by the chart, not by hand: it is written from the top-level shutdownDrainSeconds and terminationGracePeriodSeconds values so the drain window and the pod's grace period cannot disagree. Remove the block and set those two values instead." -}}
{{- end -}}
{{- end -}}

{{/*
The hand-set refusal for the two token-audience values the chart derives. Like the shutdown
refusal it runs on BOTH config sources (devicechain.validateInstanceConfigSource), because a
derived value that can be overridden into disagreement with the ingress is a token audience
no client can obtain or no plane will accept.
*/}}
{{- define "devicechain.validateTokenAudienceNotHandSet" -}}
{{- $infra := ((.Values.instance.config | default dict).infrastructure | default dict) -}}
{{- $ta := (get $infra "tokenAudience" | default dict) -}}
{{- range $key := list "areaBaseUrl" "mcpResources" -}}
  {{- if hasKey $ta $key -}}
    {{- fail (printf "instance.config.infrastructure.tokenAudience.%s is set by the chart, not by hand: it is derived from the ingress host and TLS setting and from the MCP area's resource URL, so the audiences the authorization server issues and the planes accept cannot disagree with where the instance is actually reached. Remove the key. To declare a resource server outside the platform use tokenAudience.externalResources; to move MCP's identifier set functionalAreas.mcp.config.resourceUrl." $key) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/*
🔴 THE GATE THAT SURVIVES BOTH CONFIG SOURCES. Invoked unconditionally from
instance-config.yaml — outside the block that renders the Secret, so it runs on
the path where no Secret is rendered at all.

The chart has two config sources and they are not symmetrical. With inline
config the chart is the AUTHOR: it can read the root key, refuse a hand-set
shutdown block, drop the ai-inference coordinates a disabled area must not see,
and hash the exact bytes it is about to write. Under instance.existingSecret the
chart is only the MOUNTER — the document is opaque to it — so every one of those
checks becomes something it cannot do.

Which is fine, and is not what this gate is about. The danger is that they
disappear with nothing said: one value switches five checks off, the templates
still render, the install still succeeds, and the tests that covered them keep
passing against an inline-config fixture no deployment uses any more. That is the
shape this project keeps finding, and it does not need a fourteenth instance.

So the gate makes the handover EXPLICIT. Whoever supplies the Secret must also
supply instance.existingSecretChecksum — a digest of the document they wrote. It
is not decoration:

  - It is what keeps pods rolling when the config changes. The checksum annotation
    hashes the rendered document, which under an external Secret is empty and
    therefore constant: a credential rotation would apply cleanly, roll nothing,
    and report success.
What it does NOT do, stated here because the first draft of this comment claimed
otherwise: it does not prove the supplier holds the document, and it does not
make the document valid. A digest is 64 hex characters; anyone can type 64 hex
characters. The requirement buys one specific thing — a rollout trigger the
supplier declares and is responsible for changing — and the checks the chart lost
are closed elsewhere, in the pre-flight that strict-loads the authored bytes
(backend/cli/bootstrap/instance_config.go). Reading more into it than that is how
a gate ends up trusted for something it never checked.
*/}}
{{- define "devicechain.validateInstanceConfigSource" -}}
{{- include "devicechain.lockFailedEventReplay" (dict "config" .Values.instance.config "enabled" .Values.failedEventReplayEnabled) -}}
{{- include "devicechain.validateShutdownNotHandSet" . -}}
{{- include "devicechain.validateTokenAudienceNotHandSet" . -}}
{{- include "devicechain.validateTokenAudienceExternal" . -}}
{{- $external := .Values.instance.existingSecret | default "" -}}
{{- $mount := .Values.instance.configMountSecret | default "" -}}
{{- if and $mount (not $external) -}}
  {{- fail "instance.configMountSecret is set without instance.existingSecret. It names a versioned copy of an externally supplied instance config Secret; with inline config the chart writes the documents itself. Remove the value." -}}
{{- end -}}
{{- if $external -}}
  {{/* The versioned copy dcctl stages: dci-<id>-config-mount- and 16 lowercase hex
  characters of its content digest. Anything else would let the mounts point at a Secret
  nobody checked, while the canonical one, which is checked, sits unused. */}}
  {{- if $mount -}}
    {{- if not (regexMatch (printf "^dci-%s-config-mount-[0-9a-f]{16}$" (regexQuoteMeta .Values.instance.id)) $mount) -}}
      {{- fail (printf "instance.configMountSecret must be dci-%s-config-mount- followed by 16 lowercase hex characters, the versioned copy dcctl stages, and is %q. Set the name dcctl printed, or remove the value to mount %s itself." .Values.instance.id $mount $external) -}}
    {{- end -}}
  {{- end -}}
  {{/* 🔴 THE NAME IS NOT FREE, AND LETTING IT BE FREE COSTS EVERY CREDENTIAL.
  dcctl reads this Secret back by the name the chart would have given it — see
  DeployedInstanceConfig — and a NotFound there does not mean "cannot tell", it
  means "fresh install, mint everything". So an external Secret under any other
  name does not fail: the next bootstrap re-run reads nothing, decides the
  instance is new, and rotates the root key, both database passwords and every
  broker credential out from under a live instance. This project has already had
  that incident once from a different cause. The chart offered the flexibility;
  nothing anywhere enforced the constraint it depends on. */}}
  {{- $want := printf "dci-%s-config" .Values.instance.id -}}
  {{- if ne $external $want -}}
    {{- fail (printf "instance.existingSecret must be named %q and is %q. dcctl reads the instance config back by that exact name to decide whether this instance already exists, and reads a missing Secret as a FRESH INSTALL — so a differently-named Secret would make the next bootstrap re-run mint a new root key and new database and broker credentials over a live instance. Rename the Secret, or supply the config inline." $want $external) -}}
  {{- end -}}
  {{- $sum := .Values.instance.existingSecretChecksum | default "" -}}
  {{- if not $sum -}}
    {{- fail (printf "instance.existingSecret is set to %q, so instance.existingSecretChecksum must be set too. The chart cannot read that Secret, so it cannot hash what the pods will actually mount: without a digest supplied by whoever wrote it, changing the instance config would apply cleanly, roll no pods, and report success. Set it to the sha256 of the `instance-runtime` document in that Secret. Supplying the config inline instead leaves the chart to compute it." $external) -}}
  {{- end -}}
  {{/* 🔴 SHAPE-CHECKED, NOT MERELY NON-EMPTY, and the difference is the whole
  guard. This value is interpolated into a pod annotation, so anything that is
  not a digest is one of two failures and both defeat the check: a whitespace or
  YAML-null string ("&nbsp;", "~", "null") renders as a NULL annotation — the
  constant this gate exists to prevent, reached through a gate that passed — and
  a value carrying a newline or a colon either breaks the manifest or injects
  further annotation keys. values.schema.json carries the same pattern, but a
  schema can be skipped (--skip-schema-validation) and this cannot. */}}
  {{- if not (regexMatch "^[0-9a-f]{64}$" $sum) -}}
    {{- fail (printf "instance.existingSecretChecksum must be a sha256 digest — 64 lowercase hex characters — and is %q. It becomes a pod annotation, so a value that is blank, YAML-null, or carries a colon or newline would either render as a constant (rolling no pods when the config changes, which is the failure this value exists to prevent) or corrupt the pod template." $sum) -}}
  {{- end -}}
  {{/* 🔴 TEMPLATES THAT READ instance.config CANNOT SEE THE MOUNTED DOCUMENT.
  values.schema.json makes instance.config REQUIRED, so under an external Secret
  that block is not absent — it is the chart's defaults, and every template
  reading it renders happily from coordinates the pods may not be using. Two do
  so in ways nothing downstream would notice: the NetworkPolicy takes its egress
  ports from the config, and the NATS PodMonitor takes its namespace from the
  broker hostname. A wrong port silently blocks outbound egress; a wrong
  namespace silently monitors nothing. Both are refused here rather than
  rendered from a guess, because a guess that happens to match the default is
  indistinguishable from a correct one until it does not. */}}
  {{/* Each takes the same escape hatch blobStorage.persistence.mountPath already
  uses: restate the coordinate as a top-level value, where the supplier of the
  document can set it to what the document actually says. Refusing outright was
  the first draft and was wrong — metrics.natsPodMonitor is ON by default, so it
  would have made the external path fail out of the box for a monitoring
  nicety. */}}
  {{- if and .Values.networkPolicy.enabled (not .Values.networkPolicy.externalConfigPorts) -}}
    {{- fail "networkPolicy.enabled with instance.existingSecret needs networkPolicy.externalConfigPorts set (keys `nats` and `rdb`). The egress ports are normally read from instance.config, which under an external Secret is the chart's DEFAULTS rather than the document the pods mount — and a port that does not match silently blocks the services' own egress, which looks like a broker or database outage. Restate them, or set networkPolicy.enabled=false." -}}
  {{- end -}}
  {{- if and .Values.metrics.enabled .Values.metrics.natsPodMonitor (not .Values.metrics.natsBrokerHost) -}}
    {{- fail "metrics.natsPodMonitor with instance.existingSecret needs metrics.natsBrokerHost set (the broker's hostname: the short Service name for a broker in this instance's namespace, or <service>.<namespace> for one elsewhere). The PodMonitor's target namespace is normally derived from instance.config.infrastructure.nats.hostname, which under an external Secret is the chart's DEFAULT rather than the broker the pods use — and a wrong namespace monitors nothing, silently. Restate it, or set metrics.natsPodMonitor=false." -}}
  {{- end -}}
{{- end -}}
{{- include "devicechain.validateSecretsRootKey" . -}}
{{- end -}}

{{/*
The value of the checksum/instance-secret pod annotation: what must change when
the mounted instance config changes.

Both shared documents differ only by the immutable root key, so the runtime
digest tracks changes for both. Under instance.existingSecret the chart uses
the runtime digest its supplier declared.
*/}}
{{- define "devicechain.instanceConfigChecksum" -}}
{{- if .Values.instance.existingSecret | default "" -}}
{{- .Values.instance.existingSecretChecksum -}}
{{- else -}}
{{- include "devicechain.runtimeInstanceConfig" . | sha256sum -}}
{{- end -}}
{{- end -}}

{{/* The dedicated ServiceAccount name (E7). */}}
{{- define "devicechain.serviceAccountName" -}}
{{- .Values.serviceAccount.name | default (printf "dc-%s" .Values.instance.id) -}}
{{- end -}}

{{/*
The node-loss eviction fuse, as a `tolerations:` block, or nothing when the value
is unset. Takes the ROOT context. Emits at the pod-spec indent (6 spaces).

🔴 A HELPER RATHER THAN AN INLINE COPY PER TEMPLATE, and the reason is not
tidiness. The first version of this WAS two inline copies, and it shipped as one:
deployment.yaml got the block, frontend.yaml did not, and the chart rendered ten
Deployments of which nine carried the fuse. Nothing failed — the tenth simply kept
Kubernetes' 300s default, which is invisible precisely because an unset toleration
is not an absent one. A cross-check of "Deployments rendered" against "tolerations
rendered" is what caught it. Anything that grows a new pod-spec template inherits
the fix from here instead of needing to remember it.

`if not (kindIs "invalid" ...)` rather than `with`: 0 is a legitimate value here —
"evict the moment the taint lands" — and `with` is falsy on 0, so the most
aggressive request in the values file would render nothing and silently deliver
the least aggressive behaviour. Only unset means "leave Kubernetes' default".
*/}}
{{- define "devicechain.nodeLossTolerations" -}}
{{- if not (kindIs "invalid" .Values.nodeLossTolerationSeconds) }}
{{- $tol := .Values.nodeLossTolerationSeconds | int }}
tolerations:
  - key: node.kubernetes.io/not-ready
    operator: Exists
    effect: NoExecute
    tolerationSeconds: {{ $tol }}
  - key: node.kubernetes.io/unreachable
    operator: Exists
    effect: NoExecute
    tolerationSeconds: {{ $tol }}
{{- end }}
{{- end -}}

{{/*
devicechain.podAntiAffinity: the pod's PREFERRED anti-affinity, composed from every rule
that wants one, because a pod spec has one affinity block and two helpers each rendering
`affinity:` would collide. Two terms, each rendered only when its rule applies, in this
order:

1. Against this instance's event-store primary, for an area whose values set
avoidEventStorePrimary.

The selector is the label CloudNativePG puts on a primary pod and moves on promotion
(cnpg.io/instanceRole: primary, the label dcctl's own database checks read). No
namespace is named, so the term matches only pods in this pod's own namespace: the
instance namespace, whose only CloudNativePG cluster is the event store (the
relational store runs in the cluster's infrastructure namespace). That is also why no
cluster name appears here: the namespace makes the distinction, and there is no name
to keep in step with the OpenTofu root. An install whose event store is not a
CloudNativePG cluster has no pod with that label, so the term matches nothing.

Preferred, never required: a required term would leave the pod Pending on a cluster
with fewer nodes than busy services. IgnoredDuringExecution: a failover that promotes
a standby on this pod's node does not move the pod; the next reschedule of either does.

Measured on GKE (values.yaml, device-management): with every area requesting the same
CPU, the scheduler put the event-store primary, event-management and replicas of
device-management and event-sources on one node.

2. Against the area's OWN pods, for an area with eventPathSpread above one replica. A
pod that sets a topology spread of its own loses the scheduler's DEFAULT spread (one
Deployment's replicas across nodes and zones), and the event-path spread alone lets one
area's replicas share a node: both event-management pods on one node and two other
event-path pods on each of the others has skew 0 and satisfies it. Two pods that share
a node share its CPU and are lost together, which is what running two was for. The
selector is the area's labels (the Deployment's selector, rendered by the same helper),
so a rollout's old pods count too, which is right while they still occupy their nodes.

This is NOT a second topology spread constraint, and must not become one. The API
server allows one constraint per (topologyKey, whenUnsatisfiable) pair whatever the
selectors, so a second hostname/ScheduleAnyway entry makes the Deployment invalid on
create; and a strategic-merge patch keys that list on topologyKey ALONE, so a Helm
upgrade merges two hostname entries into one constraint counting only this area's pods,
which silently drops the event-path spread. A second entry with DoNotSchedule is legal
on create but required, which would leave a rollout's surge pod Pending on a small
cluster, and it shares the merge key all the same. The zone half of the default spread
is not restored.

Both weight 100: neither preference was measured against the other. The list has no
patch strategy, so an upgrade replaces it whole: a change of replica count or of either
switch takes effect in one upgrade.
Parameters: areaCfg, replicas (the area's resolved count), areaLabels (its labels).
*/}}
{{- define "devicechain.podAntiAffinity" -}}
{{- $primary := get .areaCfg "avoidEventStorePrimary" -}}
{{- $own := and (include "devicechain.eventPathLabel" (dict "areaCfg" .areaCfg)) (gt (int .replicas) 1) -}}
{{- $colocate := .colocate | default false -}}
{{- if or $primary $own $colocate -}}
affinity:
{{- if $colocate }}
  {{/* 3. Together with every other pod that mounts the ReadWriteOnce object-store claim
  (blobStorage.persistence.colocate): REQUIRED, because a pod on another node cannot attach
  the volume at all. The pods carry devicechain.io/blob-store=mounted and no namespace is
  named, so the term counts this instance's own. The first pod matches itself and is
  admitted. This is a podAffinity, beside the preferred anti-affinity below, in the same
  affinity block. */}}
  podAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      - topologyKey: kubernetes.io/hostname
        labelSelector:
          matchLabels:
            devicechain.io/blob-store: mounted
{{- end }}
{{- if or $primary $own }}
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
{{- end }}
{{- if $primary }}
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              cnpg.io/instanceRole: primary
{{- end }}
{{- if $own }}
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              {{- .areaLabels | nindent 14 }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
devicechain.eventPathLabel: the pod label the event-path spread counts, for an area
whose values set eventPathSpread. Rendered into the pod TEMPLATE's labels only, never
into the Deployment selector: a selector is immutable, so adding a key to it would make
every upgrade of an existing instance fail.
devicechain.eventPathSpread builds its selector by calling this helper, so the label a
pod carries and the label the constraint counts cannot be spelled two ways; and
devicechain.podAntiAffinity calls it as the gate for the term over the area's own pods,
which exists only where this spread does.
Parameters: areaCfg.
*/}}
{{- define "devicechain.eventPathLabel" -}}
{{- if get .areaCfg "eventPathSpread" -}}
devicechain.io/event-path: "true"
{{- end -}}
{{- end -}}

{{/*
devicechain.eventPathSpread: a PREFERRED topology spread over nodes among this
instance's event-path pods (every area whose values set eventPathSpread).

The pods belong to different Deployments, so the selector is a label they share rather
than any one Deployment's own labels. No instance label: a topology spread counts only
pods in the pod's own namespace, which is the instance namespace, so the namespace makes
the distinction (as for devicechain.podAntiAffinity above). No
matchLabelKeys: pod-template-hash there would narrow the count to the pod's own
Deployment revision, and the spread would separate nothing.

ScheduleAnyway, never DoNotSchedule: on a cluster with fewer nodes than these pods (kind,
one node, --compact) every pod still schedules. It is a score the scheduler weighs with
others (free CPU, the anti-affinity above), so on three nodes it usually, not always,
keeps them to two per node: what it guards against is three or more of the five on one
node. It does not explain or fix the placement measured on GKE at shipped defaults
(event-sources + event-processing, event-management alone, device-management +
device-state; two service nodes at about 80% CPU and the third at 55% at 6,000 events/s):
that 2/1/2 split already satisfies maxSkew 1. It came from requests far below use, and
the measured requests in values.yaml are what address it.

Which NATS server leads a stream is NATS's choice, so no rule here can keep a service
off the busiest broker's node. What this does is cap how many of these pods share one.

A pod that sets a spread of its own loses the scheduler's DEFAULT spread. Above one
replica the area's own pods get their node preference back from
devicechain.podAntiAffinity, not from a second constraint here: see that helper for why
a second hostname/ScheduleAnyway constraint is refused on create and merged on upgrade.
Parameters: areaCfg.
*/}}
{{- define "devicechain.eventPathSpread" -}}
{{- with include "devicechain.eventPathLabel" (dict "areaCfg" .areaCfg) -}}
topologySpreadConstraints:
  - maxSkew: 1
    topologyKey: kubernetes.io/hostname
    whenUnsatisfiable: ScheduleAnyway
    labelSelector:
      matchLabels:
        {{- . | nindent 8 }}
{{- end }}
{{- end -}}

{{/* Identifying labels for an instance-scoped resource (namespace, ConfigMaps). */}}
{{- define "devicechain.instanceLabels" -}}
devicechain.io/instance: {{ .Values.instance.id }}
{{- end -}}

{{/*
Identifying labels for a per-functional-area resource (Deployment/Service).
Takes a dict {root, area}. These are stable (instance + area only), so the same
set is safe for both metadata labels and selector matchLabels.
*/}}
{{- define "devicechain.areaLabels" -}}
devicechain.io/instance: {{ .root.Values.instance.id }}
devicechain.io/functional-area: {{ .area }}
{{- end -}}

{{/*
devicechain.authInternalPort is the port user-management serves its INTERNAL endpoints on:
the service-token mint and the platform JWKS.

🔴 IT IS A CONSTANT, NOT A READ OF THE INSTANCE CONFIG. dcctl strips instance.config and
mounts its own document (instance.existingSecret), so the chart cannot see the installed
value; a read would silently fall back to the chart default while the pods and the callers
used the document's. It equals config.DefaultUserManagementInternalPort in the Go code and
the instance config's userManagement.internalPort, and hack/check-oauth-discovery-routing.sh
fails a render in which the Service port and that document disagree.

It is exposed on the ClusterIP Service and on the pod, and NO Ingress, HTTPRoute or
LoadBalancer ever names it. That is what keeps the mint off the public host; there is no
edge rule to configure and none for a bring-your-own controller to replicate.
*/}}
{{- define "devicechain.authInternalPort" -}}
{{- 8082 -}}
{{- end -}}

{{/*
devicechain.memoryQuantityMiB converts a Kubernetes memory quantity to a whole
number of MiB (rounded down). Parameters: q (the quantity), area (for messages).

The conversion has to happen BEFORE any percentage is applied, and that ordering
is the entire reason this helper exists. Helm arithmetic is integer, so taking a
percentage of a MAGNITUDE and reattaching the unit turns a "1Gi" limit into
floor(1 * 0.75) = "0Gi" — the identical trap that made sizing the JetStream PV as
(sum / 0.9) unsafe, where flooring 90% of the magnitude silently produced a
ceiling below the sum it was meant to cover. Normalising to MiB first means 1Gi
becomes 1024, and 75% of it is 768.

It does not parse the quantity itself: devicechain.quantityScalar does, for this
and for the request/limit comparison, so the chart has one reading of a memory
quantity rather than two that disagree. What it adds is a POLICY: only the binary
suffixes are accepted. A limit written as 1G or 500M is a valid Kubernetes
quantity, but a GOMEMLIMIT derived from it is off by the factor between 1G and 1Gi
from what an operator who wrote "G" most likely meant, and that error would not
fail, only mislead. So a decimal or unitless limit is refused here.
*/}}
{{- define "devicechain.memoryQuantityMiB" -}}
{{- $q := .q | toString -}}
{{- if not (regexMatch "(Ki|Mi|Gi)$" $q) -}}
  {{- fail (printf "memory quantity %q must use a binary suffix (Ki/Mi/Gi) so GOMEMLIMIT can be derived from it; a decimal or unitless limit is refused rather than read as the binary size it most likely meant" $q) -}}
{{- end -}}
{{- $bytes := include "devicechain.quantityScalar" (dict "dim" "memory" "q" $q "area" .area) | float64 -}}
{{- divf $bytes 1048576.0 | floor | int64 -}}
{{- end -}}

{{/*
devicechain.areaResources renders one area's container resources from three
layers, each merged over the one before it KEY BY KEY:

  1. the top-level `resources` map;
  2. the area's `functionalAreas.<area>.measuredRequests` (CPU requests: each
     area's use at 6,000 events/s, values.yaml), over the requests only, and only while
     `useMeasuredRequests` is true;
  3. the area's own `functionalAreas.<area>.resources`, which wins over both.

The measured requests are a layer of their own, with a switch, rather than values
under the area's `resources`, because `dcctl install --compact` lowers requests by
writing ONE top-level map and must reach every area. Were they under `resources`,
they would win over compact's top-level requests, and the only repair would be for
dcctl to write per-area requests: a second list, in dcctl, of which areas the chart
sizes. Compact sets `useMeasuredRequests: false` instead, and dcctl stays ignorant
of the list.

It is a merge and not a replacement because the top-level map is written by more
than one hand. `dcctl install --compact` lowers the top-level REQUESTS; the chart
raises some areas' CPU LIMITS (the event-path areas, values.yaml).
Under replacement, an area with a block of its own lost whichever half it did not
restate: raising one limit rendered that area with no requests at all, which took
it out of the compact preset, and the only repair was for dcctl to know which areas
the chart overrides.

Both call sites read this one helper (the pod's resources in deployment.yaml and
the memory limit GOMEMLIMIT is derived from, below). A second expression for "this
area's resources" is how the two would come to describe different pods. The
console (frontend.yaml) is not a functional area and keeps its own block.

deepCopy on BOTH sides is load-bearing: mergeOverwrite writes into its first
argument, and without the copy the first area with a block of its own would be
merged INTO .Values.resources, handing its limits (or its measured request) to every
area rendered after it. The measured layer needs no copy of its own: it merges into
$base's requests, which the copy of .Values.resources already owns, and is only
ever read.

An area cannot REMOVE a key the top-level map sets (Helm deletes a null before any
template sees it, so it arrives here as "not set" and the default fills it). To
run an area without a limit, remove it from the top-level map and set it on the
areas that want one.

A request above its limit is refused here, naming the area and which map each of
the two came from: a top-level request can be refused against an area's own limit
that the operator never wrote (the chart sets the event-path areas' CPU limits),
and an operator's own lowered limit can be refused against a measured request they
never wrote either; a message naming only the area would send them looking for a
key that is not in their values. The API server would
refuse the pod anyway, but only when the ReplicaSet creates it, where `helm
upgrade` merely times out; and the merge makes it reachable from a values file
that used to be valid (an area that set only requests.memory above the top-level
limit used to get no limits at all).

Parameters: area (the name, for messages), areaCfg, root.
*/}}
{{- define "devicechain.areaResources" -}}
{{- $base := deepCopy (.root.Values.resources | default dict) -}}
{{- $measured := dict -}}
{{- if .root.Values.useMeasuredRequests -}}
{{- $measured = get .areaCfg "measuredRequests" | default dict -}}
{{- end -}}
{{- if $measured -}}
{{- $_ := set $base "requests" (mergeOverwrite (get $base "requests" | default dict) $measured) -}}
{{- end -}}
{{- $own := deepCopy (get .areaCfg "resources" | default dict) -}}
{{- $res := mergeOverwrite $base $own -}}
{{- /* memoryLimitFloor: the chart's own default for a service that needs more than the
top-level limit, applied only when the operator set no memory limit on the area itself and
only when there is a merged limit and it is LOWER (no limit stays no limit). A raised top-level limit therefore still reaches the
area (a plain area-level default would silently beat it), and an area's own limit is the
operator's word and is never changed. */ -}}
{{- $floor := get .areaCfg "memoryLimitFloor" | default "" | toString -}}
{{- /* memoryLimitFloorWithEnvelopes: a higher floor that replaces memoryLimitFloor while either
event-envelope switch is on (instance.config.infrastructure.messaging.envelopes.resolved or
.inbound). With either on, event-processing keeps its duplicate guard (the identity of every
event applied over about ten minutes), which measured 265 to 269 MiB resident at 4,500 to 6,000
events/s and 388 MiB at 12,000, against 68 to 85 MiB with the switches off. Same rules as the
floor: it never lowers a limit and never overrides one the operator set on the area. Under
instance.existingSecret instance.config is not the mounted document, so eventEnvelopesEnabled
(set by dcctl from the document it wrote) stands in for it. */ -}}
{{- $envCfg := dig "infrastructure" "messaging" "envelopes" dict (.root.Values.instance.config | default dict) -}}
{{- if and (or .root.Values.eventEnvelopesEnabled (get $envCfg "resolved") (get $envCfg "inbound")) (get .areaCfg "memoryLimitFloorWithEnvelopes") -}}
{{- $floor = get .areaCfg "memoryLimitFloorWithEnvelopes" | toString -}}
{{- end -}}
{{- if and $floor (not (hasKey (dig "limits" dict $own) "memory")) -}}
{{- $cur := dig "limits" "memory" "" $res | toString -}}
{{- if and $cur (lt (include "devicechain.quantityScalar" (dict "dim" "memory" "q" $cur "area" $.area) | float64) (include "devicechain.quantityScalar" (dict "dim" "memory" "q" $floor "area" $.area) | float64)) -}}
{{- $lims := get $res "limits" | default dict -}}
{{- $_ := set $lims "memory" $floor -}}
{{- $_ := set $res "limits" $lims -}}
{{- end -}}
{{- end -}}
{{- range $dim := list "cpu" "memory" -}}
{{- $req := dig "requests" $dim "" $res | toString -}}
{{- $lim := dig "limits" $dim "" $res | toString -}}
{{- if and $req $lim -}}
{{- $r := include "devicechain.quantityScalar" (dict "dim" $dim "q" $req "area" $.area) | float64 -}}
{{- $l := include "devicechain.quantityScalar" (dict "dim" $dim "q" $lim "area" $.area) | float64 -}}
{{- if gt $r $l -}}
{{- $area := printf "functionalAreas.%s.resources" $.area -}}
{{- $reqAt := printf "the top-level resources.requests.%s" $dim -}}
{{- if hasKey $measured $dim -}}
{{- $reqAt = printf "functionalAreas.%s.measuredRequests.%s, the chart's measured default for this service (set useMeasuredRequests: false to turn the measured requests off, or set %s.requests.%s)" $.area $dim $area $dim -}}
{{- end -}}
{{- if hasKey (dig "requests" dict $own) $dim -}}
{{- $reqAt = printf "%s.requests.%s" $area $dim -}}
{{- end -}}
{{- $limAt := printf "the top-level resources.limits.%s" $dim -}}
{{- $fix := "Raise the limit or lower the request." -}}
{{- if hasKey (dig "limits" dict $own) $dim -}}
{{- $limAt = printf "%s.limits.%s, which is set by your values or by the chart's own default for this service" $area $dim -}}
{{- $fix = printf "A service's own limit is not replaced by a top-level one, so raise %s.limits.%s as well, or lower the request." $area $dim -}}
{{- end -}}
  {{- fail (printf "%s: the %s request %s is above the %s limit, and Kubernetes refuses such a pod. The request comes from %s and the limit from %s. %s" $area $dim $req $lim $reqAt $limAt $fix) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toYaml $res -}}
{{- end -}}

{{/*
devicechain.quantityScalar converts a Kubernetes quantity to a comparable number:
millicores for dim "cpu", bytes for dim "memory". It is the chart's one reader of a
quantity: devicechain.areaResources uses it to compare a request with its limit
across units (1Gi against 256Mi, 1 against 750m), and devicechain.memoryQuantityMiB
to derive GOMEMLIMIT.

A form it does not recognise is an error, not a zero: a zero would make every
request look below its limit, which is the one answer the comparison exists to
withhold. It reads the forms a values file uses (a decimal number with an optional
exponent, then "m" for cpu or a binary or decimal suffix for memory), not every
form Kubernetes accepts; the rest (memory in millibytes, cpu with a decimal
suffix) are refused rather than guessed.

Parameters: dim, q, area (for messages).
*/}}
{{- define "devicechain.quantityScalar" -}}
{{- $q := .q | toString -}}
{{- $number := "^([0-9]+(\\.[0-9]*)?|\\.[0-9]+)([eE][+-]?[0-9]+)?" -}}
{{- if eq .dim "cpu" -}}
{{- if not (regexMatch (printf "%sm?$" $number) $q) -}}
  {{- fail (printf "functionalAreas.%s.resources: cpu quantity %q is not a form the chart reads: write cores (\"2\", \"1.5\") or millicores (\"500m\")" .area $q) -}}
{{- end -}}
{{- if hasSuffix "m" $q -}}
{{- trimSuffix "m" $q | float64 -}}
{{- else -}}
{{- mulf (float64 $q) 1000 -}}
{{- end -}}
{{- else -}}
{{- if not (regexMatch (printf "%s(Ki|Mi|Gi|Ti|Pi|Ei|k|M|G|T|P|E)?$" $number) $q) -}}
  {{- fail (printf "functionalAreas.%s.resources: memory quantity %q is not a form the chart reads: write a number of bytes with an optional unit (Ki, Mi, Gi, Ti, k, M, G, T)" .area $q) -}}
{{- end -}}
{{- $num := regexFind $number $q -}}
{{- $mag := float64 $num -}}
{{- $unit := trimPrefix $num $q -}}
{{- $scale := get (dict "" 1.0 "k" 1e3 "M" 1e6 "G" 1e9 "T" 1e12 "P" 1e15 "E" 1e18 "Ki" 1024.0 "Mi" 1048576.0 "Gi" 1073741824.0 "Ti" 1099511627776.0 "Pi" 1125899906842624.0 "Ei" 1152921504606846976.0) $unit -}}
{{- mulf $mag $scale -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.goMemLimit resolves the GOMEMLIMIT for one functional area, or "" to
leave it unset.

Go does not read the container's memory limit. Measured on Go 1.26: a process in a
container limited to 128m reports GOMEMLIMIT as math.MaxInt64 — no soft limit at
all — while GOMAXPROCS IS derived from the cgroup CPU limit. That asymmetry is why
this helper exists and why there is deliberately no GOMAXPROCS counterpart:
setting one would override the runtime's own container awareness with a worse
guess, while memory is genuinely unmanaged.

Note what this does NOT do. It does not shrink a service's footprint: measurement
across four workload shapes in a limited container found no reduction in heap_sys
and a GC CPU cost, because steady-state memory is governed by the live set and a
soft limit cannot go below it. What it offers is a CEILING — during a spike in live
heap the collector works harder instead of the heap doubling past the cgroup limit
and the pod being OOMKilled. Death versus degradation. That is why the default is
off (goMemLimitPercent: 0) and why this must never be quoted as part of a published
footprint number.

It is DERIVED from the area's own memory limit rather than configured
independently, because the two must move together. A hardcoded value keeps
throttling a service whose limit an operator later raises, and the symptom is GC
thrash with no visible cause: nothing connects the latency to a number set once
in a values file. Deriving it means there is one number.

The percentage leaves room for what the limit covers but GOMEMLIMIT does not —
goroutine stacks, mmap'd regions, and the runtime's own bookkeeping all count
against the cgroup while sitting outside the Go heap the limit governs. Aiming
GOMEMLIMIT at 100% of the container limit would OOMKill rather than collect.

Resolution order: an explicit per-area goMemLimit, then an explicit global one,
then the derivation, whose percentage is the area's own goMemLimitPercent when it
sets one and the top-level one otherwise. Setting the percentage to 0 (on an area,
or at the top level for the areas that set none) restores Go's default behaviour,
which is the escape hatch for a service that turns out to want an unbounded heap
more than a small one. The five event-path areas ship 75; every other area ships
nothing and so follows the top level, which is 0.
*/}}
{{- define "devicechain.goMemLimit" -}}
{{- $root := .root -}}
{{- $areaCfg := .areaCfg -}}
{{- $explicit := get $areaCfg "goMemLimit" | default $root.Values.goMemLimit -}}
{{- if $explicit -}}
{{- $explicit -}}
{{- else -}}
{{- /* An area's own percentage wins, a 0 included: that is how an event-path area (which
ships 75) turns it off. Otherwise the top-level one applies. */ -}}
{{- $pct := $root.Values.goMemLimitPercent | default 0 | int -}}
{{- if hasKey $areaCfg "goMemLimitPercent" -}}
{{- $pct = get $areaCfg "goMemLimitPercent" | default 0 | int -}}
{{- end -}}
{{- $res := include "devicechain.areaResources" (dict "area" .area "areaCfg" $areaCfg "root" $root) | fromYaml -}}
{{- $limit := dig "limits" "memory" "" $res -}}
{{- if and (gt $pct 0) $limit -}}
{{- $mib := include "devicechain.memoryQuantityMiB" (dict "q" $limit "area" .area) | int64 -}}
{{- $derived := div (mul $mib $pct) 100 -}}
{{- if lt $derived 1 -}}
  {{- fail (printf "GOMEMLIMIT derived from a %s memory limit at %d%% rounds to zero; raise the limit or set goMemLimit explicitly" $limit $pct) -}}
{{- end -}}
{{- printf "%dMiB" $derived -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.goGc resolves GOGC for one functional area, or "" to leave Go's default (100).
The area's own gogc wins, a 0 included (which turns the setting off for that area);
otherwise the top-level gogc applies. The five event-path areas ship 400, measured with the
GOMEMLIMIT that devicechain.goMemLimit derives, which is what keeps a larger heap target
from passing the container limit: do not raise one without the other.
*/}}
{{- define "devicechain.goGc" -}}
{{- $gc := .root.Values.gogc | default 0 | int -}}
{{- if hasKey .areaCfg "gogc" -}}
{{- $gc = get .areaCfg "gogc" | default 0 | int -}}
{{- end -}}
{{- if gt $gc 0 -}}
{{- $gc -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.profilerAddress is the address one functional area's opt-in profiling
listener binds, or "" when that area's listener is off (the default). deployment.yaml
writes a non-empty answer into DC_PROFILER_ADDRESS, which is the service's only
switch for it.

It is a per-area POD setting rather than a key in the instance configuration, and
that is deliberate. The instance document is one Secret shared by every area, so a
key there restarts every service when it changes — which disturbs exactly the steady
state a profile is taken to measure — and under instance.existingSecret (every dcctl
install) the chart cannot write it at all. An environment variable on one Deployment
restarts that service alone, and works whichever way the document is supplied. The
service still fails closed on it: a value it cannot use refuses startup.

The default is the pod's loopback address, reachable only through kubectl
port-forward. The listener is never a container port or a Service port; nothing here
renders one.

A TCP port the area's own pod already serves is refused HERE, because the service
would otherwise bind the profiler first and then fail its own listener with an error
that names the wrong one. The service refuses its own HTTP port too; this also covers
the area's TCP extraPorts, which only the chart knows. A UDP extraPort (lwm2m-ingest's
CoAPS) is a different port space and does not collide with the TCP profiler, so it is
not refused. The address's syntax is judged by the service, which is the one reader
that has to be right about it.
*/}}
{{- define "devicechain.profilerAddress" -}}
{{- $root := .root -}}
{{- $p := get .areaCfg "profiler" | default dict -}}
{{- if $p.enabled -}}
{{- $addr := $p.address | default "127.0.0.1:6060" -}}
{{- $port := regexFind "[0-9]+$" $addr -}}
{{- $taken := list (toString $root.Values.service.port) (include "devicechain.opsPort" $root) -}}
{{- range $x := get .areaCfg "extraPorts" | default list -}}
{{- if eq (upper ($x.protocol | default "TCP")) "TCP" -}}
{{- $taken = append $taken (toString $x.port) -}}
{{- end -}}
{{- end -}}
{{- if and $port (has $port $taken) -}}
{{- fail (printf "functionalAreas.%s.profiler.address %q uses port %s, which the %s pod already serves over TCP (its TCP ports: %s). Choose another port for the profiling listener." .area $addr $port .area (join ", " $taken)) -}}
{{- end -}}
{{- $addr -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.profilerSampling answers, as YAML, the contention-sampling settings of one
area's profiling listener: blockRate (nanoseconds blocked per sampled event) and
mutexFraction (1 in N contended events). Empty when the listener is off or neither is
set. Setting either without profiler.enabled is refused at render: the samples would have
no endpoint, so the service itself would refuse to start on them and this says so first.
*/}}
{{- define "devicechain.profilerSampling" -}}
{{- $p := get .areaCfg "profiler" | default dict -}}
{{- $b := $p.blockRate | default 0 | int -}}
{{- $m := $p.mutexFraction | default 0 | int -}}
{{- if and (or (gt $b 0) (gt $m 0)) (not $p.enabled) -}}
{{- fail (printf "functionalAreas.%s.profiler.blockRate/mutexFraction is set but profiler.enabled is not: the samples would have no endpoint to be read from. Enable the profiler, or remove the setting." .area) -}}
{{- end -}}
{{- if $p.enabled -}}
blockRate: {{ $b }}
mutexFraction: {{ $m }}
{{- end -}}
{{- end -}}

{{/*
devicechain.validateProfilerAreas refuses a profiling listener turned on for an area
this release does not deploy. Such a setting renders nothing, so without this it
would be accepted and do nothing, and the first sign would be a refused port-forward.
*/}}
{{- define "devicechain.validateProfilerAreas" -}}
{{- $enabled := splitList "," (include "devicechain.enabledAreas" .) -}}
{{- range $area, $cfg := .Values.functionalAreas | default dict -}}
{{- $p := get ($cfg | default dict) "profiler" | default dict -}}
{{- if and $p.enabled (not (has $area $enabled)) -}}
{{- fail (printf "functionalAreas.%s.profiler.enabled is true, but %s is not deployed by this release, so it would turn nothing on. Deploy the area, or remove the setting." $area $area) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
devicechain.instanceConfig renders the instance-wide configuration document, with
coordinates for areas this deployment did not enable removed.

It exists as a helper rather than inline in instance-config.yaml because TWO
templates must see the same bytes: the Secret that carries the config, and the
`checksum/instance-secret` pod annotation that rolls pods when it changes
(templates/deployment.yaml). Computing the filter in only one of them makes the
annotation describe a document nobody is served — an operator who enables
ai-inference would get the new Secret with no pod roll, so the coordinate would
sit unread until some unrelated change restarted the pod, and the feature would
stay dead. Same reasoning as devicechain.microserviceConfig on the next line of
that annotation block.

The annotation now reads devicechain.instanceConfigChecksum rather than this
helper directly, and only because a second config source exists: under
instance.existingSecret this renders a document nothing mounts, so hashing it
would produce a value that never moves. The two paths are the same requirement —
the annotation must change when the mounted config does — reached differently.

WHY ANYTHING IS FILTERED. values.yaml ships
infrastructure.aiInference.hostname non-empty by default and the whole
instance.config rides through verbatim, so a profile that never deploys
ai-inference still handed every service a hostname for it. The effect was not a
missing feature but a MISLEADING one: event-processing saw a non-empty hostname,
built its natural-language rule drafter, failed at DNS, and told the user "the
inference provider is unavailable, or this tenant has not enabled external AI
routing" — blaming tenant consent for a service the operator never deployed. The
honest message ("not enabled on this deployment") fires only when the drafter is
nil, so it could never appear on the profile that needed it. Unsetting the key
restores that path.

WHY AN EMPTY devAllowedDestinations IS LEFT OUT. v1.3.0 services decode this
document strictly, so a key they do not know stops a pod of that release that
restarts mid-upgrade. A setting added after a release is therefore written into
the document only when it is set.

WHY tracing IS LEFT OUT UNLESS IT IS ENABLED. The same rule, for a block a v1.4
service does not know: values.yaml ships infrastructure.tracing with enabled: false,
and written as-is it would stop every v1.4 pod that restarts during the upgrade to
the release that added it. Disabled, the block configures nothing (the service's
defaults are the same values), so it is written only when tracing is enabled, and
enabling it belongs in an upgrade of its own once the rollout has finished.

WHY THE SHUTDOWN BUDGET IS INJECTED RATHER THAN WRITTEN. The graceful-shutdown
window and the pod's grace period are ONE budget checked against itself: a service
refuses to start if its drain window does not leave room, inside the grace period,
for the teardown that closes in-flight connections, the broker consumers and the
database pool. So the two numbers cannot be allowed to come from two places. The
operator writes shutdownDrainSeconds and terminationGracePeriodSeconds once, at the
top level; the pod spec reads the second of them and this helper writes both into
the document the services validate, so the config and the pod are the same budget
by construction. Setting the block by hand under instance.config is refused rather
than silently overwritten.

deepCopy keeps .Values untouched, so nothing else that reads instance.config sees
the filtered document by accident.
*/}}
{{- define "devicechain.instanceConfig" -}}
{{- include "devicechain.instanceConfigDocument" (dict "root" . "runtime" false) -}}
{{- end -}}

{{/* The shared config entry for areas that do not use the key. */}}
{{- define "devicechain.runtimeInstanceConfig" -}}
{{- include "devicechain.instanceConfigDocument" (dict "root" . "runtime" true) -}}
{{- end -}}

{{/* The instance decoder folds case at every level. Check every matching block,
including aliases beside the canonical map, and strip the key from both documents
so a restarting v1.11 pod can still read them during the roll. */}}
{{- define "devicechain.lockFailedEventReplay" -}}
{{- $requested := .enabled | default false -}}
{{- range $infraKey, $infra := .config | default dict -}}
  {{- if and (regexMatch "(?i)^infrastructure$" $infraKey) (kindIs "map" $infra) -}}
    {{- range $msgKey, $messaging := $infra -}}
      {{- if and (regexMatch "(?i)^messaging$" $msgKey) (kindIs "map" $messaging) -}}
        {{- range $key, $value := $messaging -}}
          {{- if regexMatch "(?i)^failedEventReplay$" $key -}}
            {{- $requested = or $requested (eq (toJson $value) "true") -}}
            {{- if $.strip -}}{{- $_ := unset $messaging $key -}}{{- end -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- if $requested -}}
  {{- fail "Failed-event replay cannot be set in the configuration document, Helm values or a values overlay. Switch it on with dcctl upgrade --failed-event-replay." -}}
{{- end -}}
{{- end -}}

{{/* Refuse an instance document that asks for the OAuth scope rule. Every pod mounts the
document, and a v1.17 pod refuses to start on tokenAudience.unscopedClientCredentials=enforce. The
decoder folds case at every level, so every spelling of the path is checked. The schema refuses the
exact spelling only, and not at all when schema validation is skipped. Called with config (the
document) and where (what holds it). */}}
{{- define "devicechain.refuseScopeRuleInDocument" -}}
{{- $where := .where -}}
{{- range $infraKey, $infra := .config | default dict -}}
  {{- if and (regexMatch "(?i)^infrastructure$" $infraKey) (kindIs "map" $infra) -}}
    {{- range $taKey, $ta := $infra -}}
      {{- if and (regexMatch "(?i)^tokenAudience$" $taKey) (kindIs "map" $ta) -}}
        {{- range $key, $value := $ta -}}
          {{- if and (regexMatch "(?i)^unscopedClientCredentials$" $key) (not (has (toJson $value) (list "null" "\"\"" "\"observe\""))) -}}
            {{- fail (printf "%s sets %s.%s.%s to %s. Every pod reads that document, and a v1.17 pod does not start on any value but observe. Remove it, and set functionalAreas.user-management.unscopedClientCredentials to enforce instead." $where $infraKey $taKey $key (toJson $value)) -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{/* The OAuth scope rule, functionalAreas.user-management.unscopedClientCredentials. Anywhere else
it would leave the rule off and say nothing: under another area, under a misspelled one, in another
case, inside an area's config, in instance.config (which instance.existingSecret leaves unrendered),
or as a null. An absent key is the default: a values file reused from an earlier release does
not have it. values.yaml sets no default for it on purpose, because Helm drops a null that has a
chart default before this template could see it. */}}
{{- define "devicechain.validateScopeRule" -}}
{{- $path := "functionalAreas.user-management.unscopedClientCredentials" -}}
{{- include "devicechain.refuseScopeRuleInDocument" (dict "config" .Values.instance.config "where" "instance.config") -}}
{{- range $area, $cfg := .Values.functionalAreas | default dict -}}
  {{- if kindIs "map" $cfg -}}
    {{- range $key, $value := $cfg -}}
      {{- if and (regexMatch "(?i)^config$" $key) (kindIs "map" $value) -}}
        {{- range $inner, $_ := $value -}}
          {{- if regexMatch "(?i)^unscopedClientCredentials$" $inner -}}
            {{- fail (printf "functionalAreas.%s.%s.%s is not a setting: no area's configuration has it. Set %s and remove this one." $area $key $inner $path) -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
      {{- if regexMatch "(?i)^unscopedClientCredentials$" $key -}}
        {{- if or (ne $area "user-management") (ne $key "unscopedClientCredentials") -}}
          {{- fail (printf "functionalAreas.%s.%s has no effect. Only user-management reads this setting: set %s and remove this one." $area $key $path) -}}
        {{- end -}}
        {{- if not (has (toJson $value) (list "\"observe\"" "\"enforce\"")) -}}
          {{- fail (printf "%s must be observe or enforce, not %s. Remove the key for the default, observe." $path (toJson $value)) -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{- define "devicechain.instanceConfigDocument" -}}
{{- $runtime := .runtime -}}
{{- with .root -}}
{{- $cfg := deepCopy .Values.instance.config -}}
{{- if not (has "ai-inference" (splitList "," (include "devicechain.enabledAreas" .))) -}}
  {{- if hasKey $cfg "infrastructure" -}}
    {{- $_ := unset (index $cfg "infrastructure") "aiInference" -}}
  {{- end -}}
{{- end -}}
{{- if not (hasKey $cfg "infrastructure") -}}
  {{- $_ := set $cfg "infrastructure" dict -}}
{{- end -}}
{{- $infra := index $cfg "infrastructure" -}}
{{- include "devicechain.lockFailedEventReplay" (dict "config" $cfg "strip" true) -}}
{{- $nats := get $infra "nats" | default dict -}}
{{- if hasKey $nats "shardGroups" -}}
  {{- $shards := get $nats "shardGroups" -}}
  {{- $areas := splitList "," (include "devicechain.enabledAreas" .) -}}
  {{- /* resolved-events may be sharded with event-processing deployed, but only when the
  instance is first installed. The chart cannot tell an install from an upgrade without
  reading the cluster, which it deliberately never does (every render must match
  `helm template`), so that rule is enforced by dcctl upgrade, which compares against the
  deployed configuration, and by event-processing at startup. */ -}}
  {{- if ne (int (get $nats "streamReplicas" | default 1)) 1 -}}
    {{- fail "shardGroups placement requires streamReplicas=1" -}}
  {{- end -}}
  {{- $tags := get $shards "placementTags" | default dict -}}
  {{- range $key, $value := $tags -}}
    {{- if or (not (regexMatch "^[0-4]$" $key)) (ge (int $key) (int $shards.count)) -}}
      {{- fail "shardGroups placementTags key must name a configured group" -}}
    {{- end -}}
  {{- end -}}
  {{- range $g := until (int $shards.count) -}}
    {{- $key := toString $g -}}
    {{- $want := list (printf "dc-nats-%d" $g) -}}
    {{- if and (hasKey $tags $key) (ne (toJson (get $tags $key)) (toJson $want)) -}}
      {{- fail "shardGroups placementTags must select the corresponding dc-nats pod" -}}
    {{- end -}}
    {{- $_ := set $tags $key $want -}}
  {{- end -}}
  {{- $_ := set $shards "placementTags" $tags -}}
  {{- /* The placement seed is set by dcctl for a sharding level. Held to its block here too, so a
  raw render with a seed that cannot lay out the 64-vpartition table fails at the template rather
  than as a user-management that refuses to start. */ -}}
  {{- if hasKey $shards "seed" -}}
    {{- $weights := get (get $shards "seed") "weights" -}}
    {{- if ne (len $weights) (int $shards.count) -}}
      {{- fail "shardGroups.seed.weights must have one weight per group (shardGroups.count)" -}}
    {{- end -}}
    {{- $sum := 0 -}}
    {{- range $w := $weights -}}
      {{- $sum = add $sum (int $w) -}}
    {{- end -}}
    {{- if ne (int $sum) 64 -}}
      {{- fail "shardGroups.seed.weights must sum to the placement table's 64 vpartitions" -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- if hasKey $infra "egress" -}}
  {{- $egress := index $infra "egress" -}}
  {{- if and $egress (empty (get $egress "devAllowedDestinations")) -}}
    {{- $_ := unset $egress "devAllowedDestinations" -}}
  {{- end -}}
{{- end -}}
{{- if hasKey $infra "tracing" -}}
  {{- $tracing := index $infra "tracing" -}}
  {{- if not (and (kindIs "map" $tracing) (eq (get $tracing "enabled" | toString) "true")) -}}
    {{- $_ := unset $infra "tracing" -}}
  {{- end -}}
{{- end -}}
{{- include "devicechain.validateShutdownNotHandSet" . -}}
{{- $_ := set $infra "shutdown" (dict
    "drainSeconds" (int .Values.shutdownDrainSeconds)
    "terminationGracePeriodSeconds" (int .Values.terminationGracePeriodSeconds)) -}}
{{- /* The token-audience block: areaBaseUrl and mcpResources are DERIVED (and a hand-set one is
refused); enforcement, unscopedClientCredentials and externalResources pass through from the
operator's own block. Without this block every MCP-forwarded call would be counted as a
would-reject. Empty values are left out, so an instance with no servable origin carries no
area audiences. */ -}}
{{- include "devicechain.validateTokenAudienceNotHandSet" . -}}
{{- include "devicechain.validateTokenAudienceExternal" . -}}
{{- $ta := deepCopy (get $infra "tokenAudience" | default dict) -}}
{{- $base := include "devicechain.tokenAudienceBaseUrl" . -}}
{{- if $base -}}{{- $_ := set $ta "areaBaseUrl" $base -}}{{- end -}}
{{- $mcp := include "devicechain.tokenAudienceMcpResources" . | fromJsonArray -}}
{{- if $mcp -}}{{- $_ := set $ta "mcpResources" $mcp -}}{{- end -}}
{{- if $ta -}}{{- $_ := set $infra "tokenAudience" $ta -}}{{- end -}}
{{- if $runtime -}}
{{- range $infraKey, $infra := $cfg -}}
  {{- if and (regexMatch "(?i)^infrastructure$" $infraKey) (kindIs "map" $infra) -}}
    {{- range $secretsKey, $secrets := $infra -}}
      {{- if and (regexMatch "(?i)^secrets$" $secretsKey) (kindIs "map" $secrets) -}}
        {{- range $key := keys $secrets -}}
          {{- if regexMatch "(?i)^rootKey$" $key -}}
            {{- $_ := unset $secrets $key -}}
          {{- end -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}
{{- $cfg | toJson -}}
{{- end -}}
{{- end -}}

{{/*
"true" when buildings are switched on (buildingsPreview.enabled), else empty. A building write is
taken only while the pod census of fleetSnapshotScalePreview finds every device-management pod on
one image, so with that switch off every write would be refused: refuse to render instead.
*/}}
{{- define "devicechain.buildingsPreview" -}}
{{- if and (.Values.buildingsPreview | default dict).v2Writes (not (.Values.buildingsPreview | default dict).enabled) -}}
{{- fail "buildingsPreview.v2Writes needs buildingsPreview.enabled" -}}
{{- end -}}
{{- if and (.Values.buildingsPreview | default dict).v3Writes (not (.Values.buildingsPreview | default dict).v2Writes) -}}
{{- fail "buildingsPreview.v3Writes needs buildingsPreview.v2Writes" -}}
{{- end -}}
{{- if (.Values.buildingsPreview | default dict).roomFences -}}
{{- if not .Values.buildingsPreview.v3Writes -}}
{{- fail "buildingsPreview.roomFences needs buildingsPreview.v3Writes" -}}
{{- end -}}
{{- if not (.Values.zones3dPreview | default dict).enabled -}}
{{- fail "buildingsPreview.roomFences needs zones3dPreview.enabled" -}}
{{- end -}}
{{- end -}}
{{- if (.Values.buildingsPreview | default dict).enabled -}}
{{- if not (.Values.fleetSnapshotScalePreview | default dict).enabled -}}
{{- fail "buildingsPreview.enabled needs fleetSnapshotScalePreview.enabled: building changes and floor picture uploads are accepted only while that switch's pod census finds every device-management pod on one image. Turn fleetSnapshotScalePreview.enabled on too, or leave buildingsPreview.enabled off." -}}
{{- end -}}
true
{{- end -}}
{{- end -}}

{{/*
The areas that mount the filesystem object-store volume, as a JSON array: blobStorage.mountAreas
when set, else the default, plus device-management while buildings are on. ONE definition, used by deployment.yaml (to mount) and
blob-pvc.yaml (to validate), so an override that drops an area is judged against the same
default the mount uses and the two cannot disagree. Decode with fromJsonArray.
*/}}
{{- define "devicechain.blobMountAreas" -}}
{{- $areas := (.Values.blobStorage | default dict).mountAreas | default (list "user-management" "update-management") -}}
{{- if eq (include "devicechain.updateObjectStore" .) "none" -}}{{- $areas = without $areas "update-management" -}}{{- end -}}
{{- if include "devicechain.buildingsPreview" . -}}{{- $areas = append $areas "device-management" | uniq -}}{{- end -}}
{{- $areas | toJson -}}
{{- end -}}

{{/*
The Go services that build an object store and so need the volume mounted: mirrors the code
(user-management for branding logos, update-management for update artifacts, device-management for
floor pictures while buildings are on) the way the
hard-dependency catalog above mirrors backend/k8s/functionalarea. Keep it in sync as consumers
land. As a JSON array; decode with fromJsonArray.
*/}}
{{- define "devicechain.blobConsumers" -}}
{{- $consumers := list "user-management" -}}
{{- if ne (include "devicechain.updateObjectStore" .) "none" -}}{{- $consumers = append $consumers "update-management" -}}{{- end -}}
{{- if include "devicechain.buildingsPreview" . -}}{{- $consumers = append $consumers "device-management" -}}{{- end -}}
{{- $consumers | toJson -}}
{{- end -}}

{{/*
devicechain.gatewayTlsSecret is the certificate Secret the Gateway's https listener names:
ingress.gateway.tlsSecretName when set, else the instance's own (ingress.tls.secretName).
*/}}
{{- define "devicechain.gatewayTlsSecret" -}}
{{- .Values.ingress.gateway.tlsSecretName | default .Values.ingress.tls.secretName -}}
{{- end -}}

{{/*
The MQTT exposure settings, validated, as JSON for the caller to fromJson: mode (none, gateway or
loadbalancer), host, and brokerService (the broker Service's name). Every refusal here is a
render-time failure rather than a Service or route that quietly leaves the broker reachable some
other way than the one asked for.

Both transports use the same in-namespace broker. WebSocket TLS terminates at the Gateway.
For native MQTT, plaintext is never exposed off-cluster, so it refuses unless the broker's own
TLS is known to be on, and it fails CLOSED when that is not known. Where the answer comes from
depends on who composes the instance config:
  - the chart does (no instance.existingSecret): the inline instance.config must say
    infrastructure.nats.tls.enabled; an absent or false value refuses.
  - the operator's tooling does (instance.existingSecret): the config lives in a Secret this chart
    cannot read, so the tooling must state what it observed in mqttExposure.brokerTLSConfirmed.
    Absent or false refuses. dcctl sets it from the broker's own infrastructure outputs on every
    run and refuses an exposure itself when the broker's TLS is off or unknown.
*/}}
{{- define "devicechain.mqttExposure" -}}
{{- $m := .Values.mqttExposure | default dict -}}
{{- $mode := $m.mode | default "none" -}}
{{- if not (has $mode (list "none" "gateway" "loadbalancer")) -}}
{{- fail (printf "mqttExposure.mode %q is not one of none, gateway or loadbalancer" $mode) -}}
{{- end -}}
{{- $host := $m.host | default "" -}}
{{- $svc := "" -}}
{{- $ws := (.Values.mqttWebSocket | default dict).enabled -}}
{{- $dnsName := "^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\\.)+[a-z]([-a-z0-9]{0,61}[a-z0-9])?$" -}}
{{- if $ws -}}
{{- $ing := .Values.ingress | default dict -}}
{{- if not (and $ing.enabled (eq $ing.controller "gateway") ($ing.tls | default dict).enabled (regexMatch $dnsName ($ing.host | default ""))) -}}
{{- fail "mqttWebSocket.enabled needs an HTTPS Gateway. Set ingress.enabled and ingress.tls.enabled to true and give ingress.host the instance's full DNS name." -}}
{{- end -}}
{{- end -}}
{{- if or $ws (ne $mode "none") -}}
{{- $cfg := .Values.instance.config | default dict -}}
{{- $infra := $cfg.infrastructure | default dict -}}
{{- $nats := $infra.nats | default dict -}}
{{- if ne $mode "none" -}}
{{- if not (regexMatch $dnsName $host) -}}
{{- fail (printf "mqttExposure.host %q is not a fully-qualified lower-case DNS name. Devices verify the broker's certificate against the name they dial, and the Gateway routes by that name, so it is required whenever mqttExposure.mode is not none." $host) -}}
{{- end -}}
{{- if .Values.instance.existingSecret -}}
{{- if not (and (kindIs "bool" $m.brokerTLSConfirmed) $m.brokerTLSConfirmed) -}}
{{- fail "mqttExposure.mode is not none, but nothing states that the broker's TLS is on: this release's instance configuration lives in the Secret named by instance.existingSecret, which the chart cannot read. Plaintext MQTT is never exposed outside the cluster. Set mqttExposure.brokerTLSConfirmed=true only if the broker terminates TLS, or leave mqttExposure.mode at none." -}}
{{- end -}}
{{- else if not (and (kindIs "bool" ($nats.tls | default dict).enabled) ($nats.tls | default dict).enabled) -}}
{{- fail "mqttExposure.mode is not none, but the broker's TLS is not on in instance.config.infrastructure.nats.tls.enabled. Plaintext MQTT is never exposed outside the cluster; turn the broker's TLS on or leave mqttExposure.mode at none." -}}
{{- end -}}
{{- end -}}
{{- $parts := splitList "." ($nats.hostname | default "dc-nats") -}}
{{- $svc = first $parts -}}
{{- if and (gt (len $parts) 1) (ne (index $parts 1) (include "devicechain.instanceNamespace" .)) -}}
{{- if eq $mode "none" -}}
{{- fail (printf "mqttWebSocket.enabled needs a broker in the instance namespace %q." (include "devicechain.instanceNamespace" .)) -}}
{{- end -}}
{{- fail (printf "mqttExposure.mode is not none, but the broker runs in namespace %q and this instance's routes live in %q. A route cannot reach a Service in another namespace without a grant, and this chart renders none; expose a broker that runs in the instance's own namespace." (index $parts 1) (include "devicechain.instanceNamespace" .)) -}}
{{- end -}}
{{- end -}}
{{- if and (eq $mode "gateway") (not (and .Values.ingress.enabled (eq .Values.ingress.controller "gateway"))) -}}
{{- fail "mqttExposure.mode gateway needs the Gateway the instance already ships: set ingress.enabled and ingress.controller gateway, or use mqttExposure.mode loadbalancer." -}}
{{- end -}}
{{- dict "mode" $mode "host" $host "brokerService" $svc | toJson -}}
{{- end -}}

{{/* Must equal core.OpsPort. Cluster-only; never target this port from a public route. */}}
{{- define "devicechain.opsPort" -}}
{{- if eq (int .Values.service.port) 8083 -}}
{{- fail "service.port: 8083 is reserved for operations; public routes must use the API port." -}}
{{- end -}}
{{- range $area, $cfg := .Values.functionalAreas -}}
{{- range $p := $cfg.extraPorts -}}
{{- if or (eq $p.name "ops") (eq (int $p.port) 8083) -}}
{{- fail (printf "functionalAreas.%s.extraPorts: ops and port 8083 are reserved for operations." $area) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- 8083 -}}
{{- end -}}
