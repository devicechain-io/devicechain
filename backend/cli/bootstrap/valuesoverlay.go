// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

// The operator tuning path: `dcctl bootstrap|upgrade --values <file.yaml>`.
//
// An operator tunes an instance (replica counts, resources, an area's own configuration)
// by handing dcctl a values overlay. dcctl merges it OVER the values it computes, and
// RECORDS it on the instance's declaration so the next `dcctl upgrade` re-applies it
// without being asked. Without that record every upgrade rebuilds the release's values
// from the declaration alone and the tuning is reverted -- silently, and on the very
// verb an operator runs to be safe.
//
// 🔴 THREE DECISIONS, EACH OF WHICH HAS A REVISIT-IF IN THE PULL REQUEST THAT SHIPPED IT.
//
//  1. WHERE IT LIVES: an annotation on the Instance declaration (AnnotationValuesOverlay).
//     Not the Helm release (the release holds dcctl's computed values and the overlay merged
//     together, and an upgrade cannot tell which keys were the operator's), not a file on this
//     machine (an upgrade from another machine would revert it), and not a Secret (the
//     overlay holds no credentials -- the allowlist below has no room for one). The
//     declaration is what every other fact about the instance's shape already lives in, it
//     is read by every upgrade before anything else, and it goes when the instance goes.
//
//  2. WHAT IT MAY SET: an ALLOWLIST of tunable subtrees, not a denylist of owned ones. A
//     denylist is correct on the day it is written and wrong the first time the chart grows
//     a key: a new credential, projection or security switch would be operator-settable
//     until somebody remembered to list it. An allowlist fails the other way -- a new tunable
//     is refused until it is added -- and that failure is loud, named and fixed in one line.
//     What dcctl OWNS (images, credentials, broker and database coordinates, ingress host and
//     TLS, the area set, what a flag already decides) is therefore refused by omission, and
//     TestTunableValuesNeverCollideWithWhatDcctlSets holds that by GENERATING the set dcctl
//     writes from helmValues and checking the allowlist against it.
//
//  3. WHERE IT SITS IN THE MERGE: chart defaults < what dcctl computes < the overlay. The
//     overlay is merged into the AUTHORING values (authoringValues) rather than the install
//     values, because the shutdown budget and the area set are read by the chart while it
//     composes the instance configuration document.

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/config"
	"helm.sh/helm/v3/pkg/chartutil"
	"sigs.k8s.io/yaml"
)

// AnnotationValuesOverlay is the declaration annotation holding the operator's overlay, as
// JSON. Absent means no overlay. Written only by dcctl (recordValuesOverlay); a value that
// does not parse is refused rather than ignored, because ignoring it is the revert this
// whole path exists to prevent.
const AnnotationValuesOverlay = "core.devicechain.io/values-overlay"

// maxValuesOverlayBytes bounds the serialised overlay. Kubernetes caps ALL of an object's
// annotations at 256 KiB together, and the declaration carries others; half of that leaves
// room for them and is far above any tuning overlay.
const maxValuesOverlayBytes = 128 * 1024

// tunableValues are the value subtrees an operator may set. A path is a prefix match on
// dotted segments; "*" matches exactly one segment (an area name).
//
// 🔴 WHAT IS NOT HERE IS THE POINT. image, instance, profile, enabledFunctionalAreas,
// extraSecrets, blobStorage, the rest of ingress and metrics and networkPolicy, the pod and
// container security contexts, an area's image / extraEnv / extraPorts and its profiler
// listener's ADDRESS are all dcctl's or the declaration's. None of them is a tuning knob: they are
// credentials, wiring, exposure or a way to weaken the pod's isolation.
var tunableValues = []string{
	"instance.config.infrastructure.tracing",
	// Scale and rollout.
	"replicas",
	"rollingUpdate",
	"terminationGracePeriodSeconds",
	"nodeLossTolerationSeconds",
	"shutdownDrainSeconds",
	"podDisruptionBudget",
	"startupProbe",
	"livenessProbe",
	// Resources and the Go runtime's memory behaviour.
	"resources",
	"useMeasuredRequests",
	"goMemLimitPercent",
	"gogc",
	"goMemLimit",
	// The console's own pods.
	"frontend.replicas",
	"frontend.resources",
	// The JetStream capacity dials: the outage runway the event streams are sized for, and the
	// byte and message ceilings under it. They are capacity, not wiring, and the reservation
	// they imply is checked against the broker's volume before anything is written
	// (precheckJetStreamReservation reads the authored document, overlay included), so a
	// setting the volume cannot hold is refused by name rather than crash-looping a service.
	// The ones dcctl itself presets (the compact profile's ceilings and the design rate) are in
	// presetDefaults, which is what lets an overlay replace them.
	"instance.config.infrastructure.nats.shardGroups",
	"instance.config.infrastructure.nats.streamDesignRate",
	"instance.config.infrastructure.nats.streamRunwayMinutes",
	"instance.config.infrastructure.nats.streamMaxBytes",
	"instance.config.infrastructure.nats.streamMaxBytesCold",
	"instance.config.infrastructure.nats.streamMaxMsgs",
	// Whether a device may publish its OWN payload to its raw-payload MQTT topic, for the decoder on
	// its device type's profile to read. Off by default. It is an opt-in, not wiring: it adds one
	// topic, confined to the device's own token, to the grant device-management mints, and the
	// capture stream's subject list follows it at the next upgrade's broker step. Carried forward
	// by every later upgrade like the rest of the overlay. --mqtt-device-uplinks records
	// the choice on the instance; change it with the flag. A fresh conflicting overlay
	// value is refused by checkDeviceUplinksOverlay.
	"instance.config.infrastructure.nats.mqttDeviceUplinks",
	// The readiness census a tenant needs before its control claims can be enforced. Off by
	// default. Only the switch is the operator's: the release catalogue beside it is dcctl's.
	"claimReadinessCensus.enabled",
	// Whether device-management writes resolved events as envelopes. A capacity dial, off by
	// default; dcctl records when it is turned on and what the streams held when it is turned
	// off, because that is what makes a later move to a release that cannot read envelopes
	// exact (envelopedowngrade.go).
	"instance.config.infrastructure.messaging.envelopes.resolved",
	"instance.config.infrastructure.messaging.envelopes.inbound",
	"instance.config.infrastructure.messaging.envelopes.inboundLingerMillis",
	"instance.config.infrastructure.messaging.failedEventReplay",
	// The one upgrade that deliberately shortens the runway sets this and then unsets it; left
	// on, every later upgrade could discard unread events.
	"brokerAdmin.allowCeilingShrink",
	// The token-audience policy's operator keys: whether a token bound to the wrong resource is
	// refused (enforcement) and which resource servers outside the platform the authorization
	// server may issue for (externalResources). unscopedClientCredentials takes observe alone
	// and decides nothing; user-management's own key below does. The two the chart derives are
	// refused below (ownedWithinTunable).
	"instance.config.infrastructure.tokenAudience",
	// Default-off command proposals are enabled in a separate configuration roll.
	"instance.config.infrastructure.mcp.commandProposals",
	// How event-sources meters a message against its tenant's ingest ceiling (legacy, the default,
	// or lagCredit). It is rendered into the event-sources pods alone and is not an instance
	// configuration key; the chart's schema bounds the values.
	"eventSources.ingestMetering",
	// Preview: the HTTPS address for devices that authenticate with a client certificate. Off until
	// it names a TLS Secret the operator made, which is why it is not a dcctl flag's. Rendered into
	// the event-sources pods' environment, so a pod of an earlier release never sees it.
	"eventSources.deviceHttps",
	// Preview: 100,000-target snapshot bulk changes. Off by default. On, device-management runs
	// under a ServiceAccount that may only list the instance namespace's pods, and lifts its
	// planner cap only while every device-management pod runs one image digest.
	"fleetSnapshotScalePreview",
	// Preview: prism and corridor zones may be saved. Off by default, because an earlier
	// event-processing pod cannot evaluate one.
	"zones3dPreview.enabled",
	// Preview: fences with a height range may be saved. Off by default, because an event-processing
	// pod before v2.1 cannot evaluate one.
	"areas3dPreview.enabled",
	// Preview: building models and floor pictures. Off by default. On, device-management also uses
	// the instance object store and lists pods to check building writers before changes.
	"buildingsPreview.enabled",
	"buildingsPreview.v2Writes",
	"buildingsPreview.v3Writes",
	"buildingsPreview.roomFences",
	// Preview: approved intents may change devices, in tenants that also allow it. Off by default.
	"intentExecutionPreview.enabled",
	// Preview: bulk changes of device group membership may run. Off by default.
	"fleetMembershipPreview.enabled",
	// Preview: enable the alarm owner directory in both services together.
	"alarmOwnersPreview.enabled",
	// Preview: a customer's members may propose alarm acknowledgements. Off by default. It reaches
	// user-management alone, which device-management asks for each decision.
	"delegatedAlarmAckPreview.enabled",
	// Preview: alarm rules may be exported as a file and applied to another profile.
	"automationPackagesPreview.enabled",
	"outcomeIntentsPreview.enabled",
	// Preview: tenants may turn on the read-only Console assistant. It reaches ai-inference alone.
	"consoleAssistantPreview.enabled",
	// Preview: its answers may offer to propose acknowledging an alarm. Off by default: every
	// user-management and device-management pod must run a release that has it first. It reaches
	// user-management alone, which issues the proposals.
	"consoleAssistantProposalsPreview.enabled",
	// Preview: a device's configuration may travel through its gateway. Off by default: every
	// device-management pod must run a release that has it before the first gateway asks.
	"gatewayConfigPreview.enabled",
	// Preview: averages over a time window may be published. Off by default, and an upgrade that
	// carries it on is refused while a pod before v2.2 runs (switchreleases.go).
	liveAveragesValue,
	// Preview: publish sealed daily usage for a provider. Off by default. On, event-management
	// runs under a ServiceAccount that may only get and patch the usage ConfigMaps.
	"usageReports",
	// Alerting rules and dashboards.
	"metrics.alerts",
	"metrics.grafanaDashboards",
	// How the ingress is fronted, not where it points or whether it is encrypted.
	//
	// className, annotations and uploadMaxBodySize are the Ingress front end's: dcctl retires
	// them for an instance on the Gateway (effectiveOverlay). Which front end serves the
	// host (ingress.controller) and the cutover window (ingress.legacy) are dcctl's, so they are
	// refused here by omission.
	"ingress.className",
	"ingress.annotations",
	"ingress.uploadMaxBodySize",
	"ingress.gateway.className",
	"ingress.gateway.annotations",
	"networkPolicy.additionalAllowedCidrs",
	"serviceAccount.annotations",
	// The cloud knobs of the MQTT LoadBalancer Service (an internal balancer, source ranges).
	// Whether MQTT is exposed at all, and under which host, are the declaration's
	// (--mqtt-exposure / --mqtt-host), so mqttExposure.mode and .host are refused by omission.
	"mqttExposure.loadBalancer",
	// One area's own scale, resources and configuration.
	"functionalAreas.*.replicas",
	"functionalAreas.*.strategy",
	"functionalAreas.*.resources",
	"functionalAreas.*.measuredRequests",
	"functionalAreas.*.goMemLimitPercent",
	"functionalAreas.*.memoryLimitFloor",
	"functionalAreas.*.memoryLimitFloorWithEnvelopes",
	"functionalAreas.*.gogc",
	"functionalAreas.*.goMemLimit",
	"functionalAreas.*.avoidEventStorePrimary",
	"functionalAreas.*.eventPathSpread",
	"functionalAreas.*.config",
	// Pod-local settings whose types and bounds are validated by the chart's schema.
	"functionalAreas.device-management.evidenceSpoolMiB",
	// Preview: switch on only after every event-management pod runs a release with Parquet export.
	parquetExportValue,
	"functionalAreas.event-management.parquetExport.hosts",
	"functionalAreas.dashboard-management.shareLinks.tenants",
	// A new epoch ends every link issued under the previous one: the step after a restore.
	"functionalAreas.dashboard-management.shareLinks.epoch",
	// Preview: the Secret with the certificate lwm2m-ingest presents to devices that authenticate
	// with one. The operator makes it, so it is not a dcctl flag's.
	"functionalAreas.lwm2m-ingest.serverCertificateSecret",
	"functionalAreas.notification-management.boardReports.tenants",
	"functionalAreas.notification-management.smsPreview.tenants",
	// Whether user-management only counts a shared-secret mint that asks for more than its
	// caller's ceiling (observe) or refuses it (enforce). It is user-management's alone, so
	// the key is not tunable on any other area.
	"functionalAreas.user-management.serviceTokenCeilingMode",
	// Whether user-management counts (observe) or refuses (enforce) a client_credentials request
	// that names a resource without a scope. It is on the area and not in the instance document,
	// which v1.17 pods mount and would not start on.
	"functionalAreas.user-management.unscopedClientCredentials",
	// The profiler's switches: an off-by-default diagnostic that opens a loopback listener,
	// reached only by port-forward. Its ADDRESS stays out: any non-loopback value exposes
	// unauthenticated profiles to whatever can reach the pod, and nothing about a profiling
	// run needs it (collection goes through a port-forward).
	"functionalAreas.*.profiler.enabled",
	"functionalAreas.*.profiler.blockRate",
	"functionalAreas.*.profiler.mutexFraction",
}

// ownedWithinTunable are values INSIDE a tunable subtree that dcctl nonetheless owns.
// The reason is printed to the operator, so it says what to do instead.
var ownedWithinTunable = []struct {
	path   string
	reason string
}{
	// 🔴 LEVEL-OWNED. A release older than the key rejects the whole instance document, so the key
	// may reach only pods that all know it: a fresh install of a sharding level, which renders it
	// itself (shardlevel.go). From an overlay it could reach old pods on a rolling upgrade, and on
	// an instance whose placement exists it would do nothing anyway.
	{"instance.config.infrastructure.nats.shardGroups.seed",
		"the placement seed belongs to a sharding level (--sharding), which renders it on a fresh install; it applies only when the placement table is first created, so an overlay cannot set it"},
	{"instance.config.infrastructure.nats.shardGroups.capturePlacementTags",
		"the capture stream's placement belongs to a sharding level (--sharding), which renders it on a fresh install, so an overlay cannot set it"},
	{"functionalAreas.event-management.replicas",
		"the event-management replica count is set by --ha, and the event store's connection reserve is sized to it; changing it here would leave the reserve counting a different number of pods"},
	// 🔴 AN AREA'S CONFIG IS TUNABLE AS A WHOLE, SO WHAT INSIDE IT IS NOT HAS TO BE SAID HERE.
	// These are its credentials, wiring, trust anchors and security switches: each one is
	// either decided elsewhere (by a flag, by the declaration, by the instance's own
	// identity) or weakens a check, and none is a dial an operator turns for capacity.
	// Matched case-insensitively, because the services bind their configuration as
	// encoding/json does.
	{"functionalAreas.*.config.tsdbConfiguration",
		"an area's event-store pool is not tunable: the event store's connection reserve is fixed per event-management pod, and a larger pool would take connections the reserve does not hold"},
	{"functionalAreas.*.config.rdbConfiguration.sqlDebug",
		"SQL debug logging writes statements with their bound values (credentials, sealed secrets, tenant data) to the logs"},
	{"functionalAreas.device-management.config.deviceAuthMode",
		"device authentication is a security switch, not a tuning value: relaxing it accepts events from devices that present no credential"},
	{"functionalAreas.user-management.config.auth",
		"the identity service's issuer, signing keys, seeded clients and token lifetimes are the instance's identity, not tuning"},
	{"instance.config.infrastructure.tokenAudience.areaBaseUrl",
		"the token-audience base URL is derived from the ingress host and TLS setting, so the audiences the authorization server issues and the planes accept follow where the instance is actually reached"},
	{"instance.config.infrastructure.tokenAudience.mcpResources",
		"the MCP resources tokens may be bound to are derived from the MCP area's resource URL, which follows the instance's host; declare a resource server outside the platform with tokenAudience.externalResources instead"},
	{"functionalAreas.mcp.config.resourceUrl",
		"the MCP server's resource URL is the audience every token is bound to; it follows the instance's host"},
	{"functionalAreas.mcp.config.issuerUrl",
		"the MCP server's issuer is the authorization server tokens are trusted from; it follows the instance's host"},
	{"functionalAreas.update-management.config.updates.allowUnverifiedArtifacts",
		"assigning unverified firmware turns off the signature check on every update"},
	{"functionalAreas.update-management.config.updates.objectStore",
		"whether update-management uses the instance object store follows how the store is mounted: it is set by dcctl where the store's volume cannot be shared with it, and is not a tuning value"},
	{"functionalAreas.update-management.config.updates.downloadBaseURL",
		"the download URL devices are sent to follows the instance's host"},
	{"functionalAreas.event-sources.config.eventSources",
		"event-sources' listeners and broker connections are wiring, not tuning"},
	{"functionalAreas.sparkplug-ingest.config.sources",
		"sparkplug-ingest's broker connections, credential references and tenant bindings are wiring, not tuning: connect a broker with --sparkplug-source <file>, which keeps the password out of the configuration and carries the sources through every upgrade"},
	{"functionalAreas.lwm2m-ingest.config.listen",
		"lwm2m-ingest's bind address is wiring, not tuning: the chart's UDP port and the Service do not follow it, so a changed port would silently drop every handshake"},
	{"functionalAreas.lwm2m-ingest.config.security.identities",
		"lwm2m-ingest's identity bindings are wiring, not tuning: provision them with --lwm2m-identities <file>, which keeps the pre-shared keys out of the configuration and carries the bindings through every upgrade"},
	{"functionalAreas.command-delivery.config.sparkplugCommands",
		"whether Sparkplug commands are deliverable is derived by the chart from the Sparkplug sources' commands.enabled; a value written here could say they are while no source sends them, or the reverse"},
	{"functionalAreas.event-sources.config.lpwanDownlink",
		"whether the inbound-integration route carries a network server's downlink reports is derived by the chart from functionalAreas.outbound-connectors.config.lpwanDownlink.enabled; a value written here could make the route take reports nothing reads, or ignore reports something waits for"},
	{"functionalAreas.command-delivery.config.lpwanDownlink",
		"whether commands to LoRaWAN devices are deliverable is derived by the chart from functionalAreas.outbound-connectors.config.lpwanDownlink.enabled; a value written here could say they are while no adapter reads them, or the reverse"},
}

// refusedIngressAnnotations are ingress.annotations keys an overlay may not set. The chart
// writes its overlay annotations AFTER its own on every Ingress, and a repeated key is not
// refused by the render -- so an overlay naming a key the chart sets would REPLACE it: the access
// log kept off the download route (its capability rides in the query string), the upload
// route's body limit, the TLS issuer. TestNoOverlayAnnotationReplacesOneTheChartSets renders
// the chart and holds this list to what it actually sets. Snippets (nginx configuration
// injected verbatim; the chart sets none, and the shared controller is to refuse them) and turning the TLS redirect off are refused for the same reason: the
// ingress host and its TLS are dcctl's.
var refusedIngressAnnotations = []string{
	"nginx.ingress.kubernetes.io/rewrite-target",
	"nginx.ingress.kubernetes.io/configuration-snippet",
	"nginx.ingress.kubernetes.io/enable-access-log",
	"nginx.ingress.kubernetes.io/proxy-body-size",
	"nginx.ingress.kubernetes.io/proxy-request-buffering",
	"nginx.ingress.kubernetes.io/limit-rps",
	"nginx.ingress.kubernetes.io/ssl-redirect",
	"nginx.ingress.kubernetes.io/force-ssl-redirect",
}

// refuseIngressAnnotation returns why an ingress annotation key may not be set, or "".
func refuseIngressAnnotation(key string) string {
	k := strings.ToLower(key)
	switch {
	case strings.HasPrefix(k, "cert-manager.io/"):
		return "the TLS certificate's issuer is dcctl's (it follows --no-tls and the cluster's issuer)"
	case strings.HasSuffix(k, "-snippet"):
		return "a snippet injects nginx configuration verbatim, and can undo the routes the chart refuses at the edge"
	}
	for _, r := range refusedIngressAnnotations {
		if k == r {
			return "the chart sets this annotation itself (or it turns the TLS redirect off), and an overlay value would replace the chart's"
		}
	}
	return ""
}

// presetDefaults are values dcctl writes as a PRESET DEFAULT that the overlay may
// deliberately replace, because they are the dials a sizing preset exists to move. Every
// other value dcctl writes is owned by it. TestTunableValuesNeverCollideWithWhatDcctlSets
// reads this list.
var presetDefaults = []string{
	"resources.requests.cpu",
	"resources.requests.memory",
	"useMeasuredRequests",
	// The profile's JetStream sizing: compact states small ceilings and a design rate, the
	// standard profile states the design rate. An overlay moves them, and the reservation
	// precheck judges the result against the volume.
	"instance.config.infrastructure.nats.streamDesignRate",
	"instance.config.infrastructure.nats.streamMaxBytes",
	"instance.config.infrastructure.nats.streamMaxBytesCold",
}

func splitPath(p string) []string { return strings.Split(p, ".") }

// pathHasPrefix reports whether path begins with pattern, where a "*" pattern segment
// matches any one segment.
func pathHasPrefix(path, pattern []string) bool {
	if len(path) < len(pattern) {
		return false
	}
	for i, seg := range pattern {
		if seg != "*" && seg != path[i] {
			return false
		}
	}
	return true
}

// overlayLeaves returns every leaf of an overlay as a path, in sorted order. An empty map
// is a no-op and yields nothing; an array or scalar (or null) is a leaf.
func overlayLeaves(m map[string]interface{}) [][]string {
	var out [][]string
	var walk func(prefix []string, v map[string]interface{})
	walk = func(prefix []string, v map[string]interface{}) {
		for k, child := range v {
			p := append(append([]string(nil), prefix...), k)
			if sub, ok := child.(map[string]interface{}); ok {
				walk(p, sub)
				continue
			}
			out = append(out, p)
		}
	}
	walk(nil, m)
	sort.Slice(out, func(i, j int) bool { return strings.Join(out[i], ".") < strings.Join(out[j], ".") })
	return out
}

// pathsOverlap reports whether one path is a prefix of the other, either way round, with
// "*" in either matching any one segment and segments compared case-insensitively. Either
// way round, because a leaf ABOVE a protected value (a null, or a scalar, over its parent)
// replaces it as surely as a leaf AT it; case-insensitively, because below an area's config
// the services bind keys as encoding/json does, and a check that `capture` passed while
// `Capture` slipped by would be no check.
func pathsOverlap(a, b []string) bool {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != "*" && b[i] != "*" && !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// refuseOverlayKey returns why this leaf may not be set from an overlay, or "" when it may.
func refuseOverlayKey(path []string) string {
	if len(path) == 5 && strings.EqualFold(strings.Join(path, "."), "instance.config.infrastructure.messaging.failedEventReplay") {
		// The release guard has already refused true. The chart omits false.
		return ""
	}
	// What an upgrade copies from the previous release by itself. An overlay that touched
	// one would either be overwritten by the carry or, worse, make the carry skip.
	for _, carried := range carriedValuePaths {
		if pathsOverlap(path, carried) {
			return "dcctl carries this value from the previous release itself (it is set by --lwm2m-identities or --sparkplug-source, or is provisioning state), so an overlay cannot set it"
		}
	}
	for _, owned := range ownedWithinTunable {
		if pathsOverlap(path, splitPath(owned.path)) {
			return owned.reason
		}
	}
	if len(path) == 3 && path[0] == "ingress" && path[1] == "annotations" {
		if why := refuseIngressAnnotation(path[2]); why != "" {
			return why
		}
	}
	// The Gateway's annotations are written after the chart's own, like the Ingress objects',
	// so the one it sets (the TLS issuer) must not be replaceable from here either.
	if len(path) == 4 && path[0] == "ingress" && path[1] == "gateway" && path[2] == "annotations" {
		if strings.HasPrefix(strings.ToLower(path[3]), "cert-manager.io/") {
			return "the TLS certificate's issuer is dcctl's (it follows --no-tls and the cluster's issuer)"
		}
	}
	for _, ok := range tunableValues {
		if pathHasPrefix(path, splitPath(ok)) {
			return ""
		}
	}
	return "this is not an operator-tunable value: dcctl or the chart owns it (images, credentials, endpoints, exposure, the area set, security contexts)"
}

// refuseMisplacedDeviceUplinks explains the choice at a key outside its tunable path.
func refuseMisplacedDeviceUplinks(overlay map[string]interface{}, path []string) string {
	fullPath := splitPath("instance.config.infrastructure.nats.mqttDeviceUplinks")
	if len(path) < 2 || !strings.EqualFold(path[len(path)-2], "nats") ||
		!strings.EqualFold(path[len(path)-1], "mqttDeviceUplinks") ||
		(len(path) == len(fullPath) && pathsOverlap(path, fullPath)) {
		return ""
	}
	value, _ := lookupPath(overlay, path)
	remedy := "to set it, run with --mqtt-device-uplinks=true or --mqtt-device-uplinks=false"
	if choice, ok := value.(bool); ok {
		remedy = fmt.Sprintf("to make it %t, run with --mqtt-device-uplinks=%t", choice, choice)
	}
	return fmt.Sprintf("this key is not where the device-uplinks choice is set (requested value: %v). dcctl records that choice on the instance: %s "+
		"(an overlay can set it only at instance.config.infrastructure.nats.mqttDeviceUplinks, and a choice recorded with the flag takes precedence over the overlay)", value, remedy)
}

// refuseOverlayKeys checks every leaf of an overlay and reports ALL the ones it refuses,
// each by its dotted key, in one error -- an operator fixing a file should not have to
// discover its problems one run at a time.
func refuseOverlayKeys(overlay map[string]interface{}, source string) error {
	if err := refuseFailedReplayValues(overlay); err != nil {
		return err
	}
	var lines []string
	for _, leaf := range overlayLeaves(overlay) {
		why := refuseMisplacedDeviceUplinks(overlay, leaf)
		if why == "" {
			why = refuseOverlayKey(leaf)
		}
		if why != "" {
			lines = append(lines, fmt.Sprintf("  %s: %s", strings.Join(leaf, "."), why))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("%s sets values dcctl does not let an overlay set, so nothing has been changed:\n%s\n"+
		"An overlay may set only tunable values (see 'Tuning an instance' in the documentation).",
		source, strings.Join(lines, "\n"))
}

// overlaySchemaProbe is the minimum a values document needs for the chart's schema to
// judge an overlay on its own: the required values dcctl computes for a real run.
func overlaySchemaProbe() map[string]interface{} {
	return map[string]interface{}{
		"instance": map[string]interface{}{"id": "overlay-check"},
		"image":    map[string]interface{}{"registry": DefaultImageRegistry, "tag": "overlay-check"},
		"ingress":  map[string]interface{}{"host": "overlay-check.invalid"},
	}
}

// refuseUnsafeOverlayValues also checks historical release values without applying the overlay allowlist.
func refuseUnsafeOverlayValues(values map[string]interface{}, source string) error {
	areas, _ := values["functionalAreas"].(map[string]interface{})
	identity, _ := areas["user-management"].(map[string]interface{})
	// Helm coalesces an explicit null away before its schema sees the key.
	for _, key := range []string{"serviceTokenCeilingMode", "unscopedClientCredentials"} {
		if mode, present := identity[key]; present && mode == nil {
			return fmt.Errorf("%s: functionalAreas.user-management.%s must be observe or enforce. A null value is refused and nothing has been changed", source, key)
		}
	}
	if tokenAudienceValue(values, "unscopedClientCredentials") == "enforce" {
		err := (config.TokenAudienceConfiguration{UnscopedClientCredentials: "enforce"}).Validate()
		return fmt.Errorf("%s: %w. Nothing has been changed", source, err)
	}
	return refuseObserveValues(values, source)
}

func tokenAudienceValue(values map[string]interface{}, key string) interface{} {
	var current interface{} = values
	for _, k := range []string{"instance", "config", "infrastructure", "tokenAudience", key} {
		m, ok := current.(map[string]interface{})
		if !ok {
			return nil
		}
		current = m[k]
	}
	return current
}

func refuseObserveValues(values map[string]interface{}, source string) error {
	if tokenAudienceValue(values, "enforcement") == "observe" {
		err := (config.TokenAudienceConfiguration{Enforcement: "observe"}).Validate()
		return fmt.Errorf("%s: %w. Remove instance.config.infrastructure.tokenAudience.enforcement from the values or set it to enforce; v1.4 refuses observe. Nothing has been changed", source, err)
	}
	return nil
}

// refuseCarriedUnavailableValues names the command that can replace historical values.
func refuseCarriedUnavailableValues(values map[string]interface{}, source, command string) error {
	if err := refuseFailedReplayValues(values); err != nil {
		return err
	}
	if err := refuseUnsafeOverlayValues(values, source); err != nil {
		remedy := "re-run `dcctl " + command + "` with `--values <file without the key>`"
		if command == "upgrade" {
			remedy += " or `--reset-values`"
		}
		return fmt.Errorf("%w; %s", err, remedy)
	}
	return nil
}

// ValidateValuesOverlay judges an overlay against this build's chart: the key allowlist,
// then values.schema.json over the chart's own defaults with the overlay on top. It reads
// nothing from a cluster, so it runs before anything exists to change.
func ValidateValuesOverlay(overlay map[string]interface{}) error {
	if _, err := shardGroupsFromValues(overlay); err != nil {
		return err
	}
	if err := refuseUnsafeOverlayValues(overlay, "the values overlay"); err != nil {
		return err
	}
	if err := refuseOverlayKeys(overlay, "the values overlay"); err != nil {
		return err
	}
	ch, err := loadEmbeddedChart()
	if err != nil {
		return fmt.Errorf("loading the chart to validate the values overlay: %w", err)
	}
	probe := overlaySchemaProbe()
	mergeOverlay(probe, deepCopyValues(overlay))
	coalesced, err := chartutil.CoalesceValues(ch, probe)
	if err != nil {
		return fmt.Errorf("the values overlay does not combine with the chart's defaults: %w", err)
	}
	if err := chartutil.ValidateAgainstSchema(ch, coalesced); err != nil {
		return fmt.Errorf("the values overlay is refused by the chart's values schema, so nothing has been changed:\n%w", err)
	}
	return nil
}

// LoadValuesOverlay reads --values files in order (later files win, keys merged) and
// validates the result. Every file is checked on its own first so a refusal names the
// file it came from.
func LoadValuesOverlay(files []string) (map[string]interface{}, error) {
	merged := map[string]interface{}{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("--values %s: %w", f, err)
		}
		if len(raw) > maxValuesOverlayBytes {
			return nil, fmt.Errorf("--values %s is %d bytes; an overlay is recorded on the instance and may not exceed %d",
				f, len(raw), maxValuesOverlayBytes)
		}
		var one map[string]interface{}
		if err := yaml.UnmarshalStrict(raw, &one); err != nil {
			return nil, fmt.Errorf("--values %s: not a YAML mapping of values: %w", f, err)
		}
		if len(overlayLeaves(one)) == 0 {
			return nil, fmt.Errorf("--values %s sets no values. To remove the overlay recorded on an instance, "+
				"use `dcctl upgrade --reset-values`", f)
		}
		if err := refuseUnsafeOverlayValues(one, "--values "+f); err != nil {
			return nil, err
		}
		if err := refuseOverlayKeys(one, "--values "+f); err != nil {
			return nil, err
		}
		mergeOverlay(merged, one)
	}
	if err := ValidateValuesOverlay(merged); err != nil {
		return nil, err
	}
	if _, err := encodeValuesOverlay(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

// mergeOverlay merges src into dst: maps merge key by key, anything else (a scalar, an
// array, null) replaces. It is the merge `helm --values` performs between two files.
func mergeOverlay(dst, src map[string]interface{}) {
	for k, v := range src {
		if sm, ok := v.(map[string]interface{}); ok {
			if dm, ok := dst[k].(map[string]interface{}); ok {
				mergeOverlay(dm, sm)
				continue
			}
			dst[k] = deepCopyValues(sm)
			continue
		}
		dst[k] = v
	}
}

func deepCopyValues(m map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]interface{}); ok {
			out[k] = deepCopyValues(sub)
			continue
		}
		out[k] = v
	}
	return out
}

// authoringValues is the value map a run renders from: what dcctl computes, with the
// operator's overlay merged over it.
//
// 🔴 ONE FUNCTION FOR EVERY CALLER THAT RENDERS FOR REAL (releaseValues, the pre-flight
// renders). A pre-flight that rendered helmValues alone would approve a run the install
// then refuses, or the reverse.
func authoringValues(st *State) map[string]interface{} {
	vals := helmValues(st)
	if st.ShardGroups != nil && !st.ValuesOverlayIntent {
		b, _ := json.Marshal(st.ShardGroups)
		var raw interface{}
		_ = json.Unmarshal(b, &raw)
		mergeOverlay(vals, shardGroupsValues(raw))
	}
	if overlay := effectiveOverlay(st); len(overlay) > 0 {
		// Keep the recorded choice without changing the stored tuning overlay; fresh
		// conflicts are refused earlier by checkDeviceUplinksOverlay.
		if st.MqttDeviceUplinks != nil {
			overlay = deepCopyValues(overlay)
			deletePath(overlay, splitPath("instance.config.infrastructure.nats.mqttDeviceUplinks"))
		}
		mergeOverlay(vals, overlay)
	}
	return vals
}

// encodeValuesOverlay is the annotation form: compact JSON, bounded.
func encodeValuesOverlay(overlay map[string]interface{}) (string, error) {
	raw, err := json.Marshal(overlay)
	if err != nil {
		return "", fmt.Errorf("recording the values overlay: %w", err)
	}
	if len(raw) > maxValuesOverlayBytes {
		return "", fmt.Errorf("the values overlay is %d bytes once recorded; the limit is %d", len(raw), maxValuesOverlayBytes)
	}
	return string(raw), nil
}

// decodeValuesOverlay reads the annotation back. Absent is no overlay; present and
// unreadable is an error, never an empty overlay.
func decodeValuesOverlay(annotations map[string]string) (map[string]interface{}, error) {
	raw, ok := annotations[AnnotationValuesOverlay]
	if !ok || raw == "" {
		return nil, nil
	}
	var out map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("the values overlay recorded on this instance (annotation %s) cannot be read: %w. "+
			"Replace it with --values <file>, or remove it with --reset-values", AnnotationValuesOverlay, err)
	}
	return out, nil
}

// diffOverlays lists what moving from old to new changes, one line per leaf, as
// "+ key: value" (added), "- key: value" (removed) and "~ key: old -> new" (changed).
func diffOverlays(old, new map[string]interface{}) []string {
	flat := func(m map[string]interface{}) map[string]string {
		out := map[string]string{}
		for _, leaf := range overlayLeaves(m) {
			var cur interface{} = m
			for _, seg := range leaf {
				cur = cur.(map[string]interface{})[seg]
			}
			b, _ := json.Marshal(cur)
			out[strings.Join(leaf, ".")] = string(b)
		}
		return out
	}
	o, n := flat(old), flat(new)
	keys := map[string]bool{}
	for k := range o {
		keys[k] = true
	}
	for k := range n {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var lines []string
	for _, k := range sorted {
		ov, inOld := o[k]
		nv, inNew := n[k]
		switch {
		case inOld && !inNew:
			lines = append(lines, fmt.Sprintf("- %s: %s", k, ov))
		case !inOld && inNew:
			lines = append(lines, fmt.Sprintf("+ %s: %s", k, nv))
		case ov != nv:
			lines = append(lines, fmt.Sprintf("~ %s: %s -> %s", k, ov, nv))
		}
	}
	return lines
}
