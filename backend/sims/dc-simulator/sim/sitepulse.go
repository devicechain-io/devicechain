// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"fmt"
)

// sitepulse is the slice-4 heavy-equipment construction-site scenario
// (sim-slice4-sitepulse-spec.md), at its S1 size: eighteen machines (six dozers, six
// wheel loaders, six haul trucks) and one crusher plant on a site of three zones, with a geofence round the
// pit. The
// closed loop each machine can run is
//
//	fuel_pct drains -> sp-rule-lowfuel fires below 15% -> raiseAlarm("low-fuel")
//	+ sendCommand("goto-refuel") -> the command reaches the machine over MQTT ->
//	it drives to the refuelling station and answers SUCCESSFUL
//
// 🔴 IT IS THE FIRST SCENARIO WHOSE DEVICE IS NOT IN THIS PROCESS. Every scenario
// before it is the "headless generator" archetype — the Go Tick IS the machine, and
// the presentation page merely watches what Tick already decided. Here a Unity
// player holds the device's own MQTT session under the device's own credential: it
// emits the telemetry, it receives the command, and it decides when the task was
// actually done. The Go runner is BOOTSTRAP ONLY. See Tick, which does nothing and
// says why.
//
// That inversion is what CommandFarEnd: FarEndExternal states, and picking it is not
// a formality — the other two settings are each actively wrong here, in opposite
// directions. FarEndNone would refuse a control surface the scenario is entirely
// about. FarEndInternal would attach a Go cmdreceiver per device that answers
// SUCCESSFUL the instant a command lands, for work only the player can do: the
// command channel would report a perfect round trip while the dozer sat still, which
// is the false success this whole seam exists to prevent, running backwards.
type sitepulse struct {
	// seed drives all deterministic generation (tokens, externalIds, credentials),
	// threaded from the handshake — see devicepulse's identical field for the
	// reset/idempotency rationale.
	//
	// It matters MORE here than in any previous scenario: the player binds its scene
	// objects by externalId and then authenticates with the credential Expand derives,
	// so (manifest, seed) reproducing identical VINs and bearers is what lets a scene
	// authored once keep working across a destroy/recreate.
	seed int64
	// load carries the run-time cadence/count overrides. Unlike widgetlab's this one
	// is honoured: the site is a scale knob, not a composed fixture.
	load Load
	// player, when set (PlayDevices), makes this process the device plane: Tick then
	// publishes every device's telemetry and position. Nil by default; see Tick.
	player *sitepulsePlayer
}

// Sitepulse sizing. S0 was the vertical at ONE machine — the same move devicepulse
// made — because every seam below it is net-new (emit from Unity, receive a command in
// Unity, bind by externalId). S1 is the site the scene renders: six of each of the three
// machine kinds (18 machines, which divides evenly by the three zones) and one crusher
// plant, so 19 broker sessions. The machine counts are what `--devices` resizes; the
// plant is FixedCount, since there is one crusher however many machines work it.
const (
	sitepulseMachinesPerKind = 6
	sitepulsePlantCount      = 1
)

// Sitepulse entity tokens — fixed, not derived from any handshake field, since this
// manifest is a static built-in scenario (mirrors the Devicepulse*/Buildingpulse*/
// Widgetlab* constants).
//
// They are named constants rather than literals in the manifest for the reason every
// scenario's are: a token is read from more than one place — the profile the device
// types resolve, the areas the goto-area enum is built from, the population a scene
// binds — and a literal repeated at each of those is a rename that succeeds partially
// and provisions a half-connected topology no gate objects to.
const (
	SitepulseProfileToken = "sp-equipment-profile"
	// The dozer's own profile. A dozer is a tracked machine: it carries no load and has no
	// tyres, so it must not be DECLARED to report payload or tyre pressure — the fleet
	// widgets decide "does not report this" from what the profile declares, not from what
	// the device has sent. It still takes the same command vocabulary (by KEY: the scene
	// and the enqueue gate resolve keys, not definition tokens) and the fuel and overheat
	// rules, under tokens of its own because command and rule tokens share one namespace
	// across the manifest.
	SitepulseDozerProfileToken = "sp-dozer-profile"
	SitepulseDozerTypeToken    = "sp-dozer"
	SitepulseLoaderTypeToken   = "sp-loader"
	SitepulseHaulerTypeToken   = "sp-hauler"

	// The processing plant is a device with its own profile and type, because it reports
	// metrics no machine does and answers no commands. Not to be confused with
	// SitepulseAssetTypeToken ("sp-fixed-plant"), the ASSET classifier of the refuelling
	// station: that is an entity a scene places things against, this is a device that
	// emits telemetry.
	SitepulsePlantProfileToken = "sp-plant-profile"
	SitepulsePlantTypeToken    = "sp-crusher-plant"

	SitepulseCustomerTypeToken = "sp-contractor"
	SitepulseCustomerToken     = "acme-earthworks"
	SitepulseAreaTypeToken     = "sp-site-zone"
	SitepulseAssetTypeToken    = "sp-fixed-plant"

	// The refuelling station the low-fuel command sends a machine to. It is an ASSET
	// rather than an area because it is a thing standing in the yard, not a region of
	// the site — and it is provisioned even though nothing anchors an assignment to it
	// yet (asset-tier assignment targets are deferred; see PopulationSpec), because the
	// scene needs a platform-side entity to place it against.
	SitepulseRefuelStationToken = "sp-refuel-station"

	// The three site zones. They are the goto-area command's enum as well as the
	// population's DistributeAcross targets, which is why they are constants and why
	// the enum is DERIVED from the same list rather than typed out beside it.
	SitepulseZoneCutToken  = "sp-zone-cut"
	SitepulseZoneFillToken = "sp-zone-fill"
	SitepulseZoneYardToken = "sp-zone-yard"
)

// The machine's metric vocabulary — its capability contract, shared by the three machine
// device types (ADR-045); the plant has its own below.
//
// engine_hours and payload_t are declared and read by NOTHING in a rule: no rule tests
// them. That is intended rather than an oversight. A profile states what a machine can
// report, not what some rule happens to consume, and an odometer and a load cell are
// part of what a piece of heavy plant reports; the player emits them so the scene's
// cards show real platform data rather than numbers the platform never saw.
const (
	SitepulseFuelKey        = "fuel_pct"
	SitepulseEngineTempKey  = "engine_temp_c"
	SitepulseEngineHoursKey = "engine_hours"
	SitepulsePayloadKey     = "payload_t"
	SitepulseTyreKey        = "tyre_pressure_kpa"

	// The plant's vocabulary. Its running state is a BOOLEAN metric — the platform's
	// model of a discrete on/off signal, stored as 0/1. It is deliberately neither a
	// StateChange event (that is the presence channel, and device ingest refuses it) nor
	// a STRING metric (not storable). On the wire the value must parse as a boolean:
	// "true"/"false" or "1"/"0", never "1.0".
	SitepulseThroughputKey   = "throughput_tph"
	SitepulsePlantRunningKey = "plant_running"
)

// The command vocabulary, and the rule that chains one of them.
//
// 🔴 TOKEN AND KEY ARE DIFFERENT STRINGS, and the distinction is the whole reason
// these are four constants rather than two. The Token is the CommandDefinition's own
// entity token (what the reconciler creates and looks up); the CommandKey is what a
// sendCommand action names and what command-delivery's enqueue gate resolves. Both are
// grammar-valid tokens, so naming the wrong one publishes perfectly clean and fails
// for the first time when the rule FIRES, several services away — which is exactly the
// seam Manifest.Validate's command cross-check closes, and this scenario is the first
// to exercise it.
const (
	SitepulseGotoCommandDef   = "sp-cmd-goto"
	SitepulseGotoCommandKey   = "goto-area"
	SitepulseGotoAreaParam    = "areaToken"
	SitepulseRefuelCommandDef = "sp-cmd-refuel"
	SitepulseRefuelCommandKey = "goto-refuel"
	// SitepulseRefuelCommandExpiry bounds how long the refuel command may wait for the machine.
	SitepulseRefuelCommandExpiry = "15m"

	// The dozer profile's own definition and rule tokens (see SitepulseDozerProfileToken).
	// The keys, names and thresholds are the equipment profile's.
	SitepulseDozerGotoCommandDef    = "sp-dozer-cmd-goto"
	SitepulseDozerRefuelCommandDef  = "sp-dozer-cmd-refuel"
	SitepulseDozerRuleToken         = "sp-dozer-rule-lowfuel"
	SitepulseDozerOverheatRuleToken = "sp-dozer-rule-overheat"

	SitepulseRuleToken = "sp-rule-lowfuel"
	SitepulseAlarmKey  = "low-fuel"
	sitepulseRuleName  = "Site Pulse low fuel"

	// The engine overheat rule: alarm only, no command (the scene's response to a hot
	// engine is its own).
	SitepulseOverheatRuleToken = "sp-rule-overheat"
	SitepulseOverheatAlarmKey  = "engine-overheat"
	sitepulseOverheatRuleName  = "Site Pulse engine overheat"

	// The low tyre pressure rule: alarm only, no command.
	SitepulseTyreRuleToken = "sp-rule-tyre-low"
	SitepulseTyreAlarmKey  = "tyre-pressure-low"
	sitepulseTyreRuleName  = "Site Pulse low tyre pressure"

	// The alarm tiers. Both spellings of each live in wirevocabulary.go, which carries
	// the whole reasoning for why they are two constants and what each way of collapsing
	// them breaks — the canonical copy, not a summary of one. Low fuel and low tyre
	// pressure are major; an overheating engine is critical.
	SitepulseSeverity          = SeverityMajor
	SitepulseAlarmSeverityWire = AlarmSeverityMajorWire

	SitepulseOverheatSeverity          = SeverityCritical
	SitepulseOverheatAlarmSeverityWire = AlarmSeverityCriticalWire

	SitepulseTyreSeverity          = SeverityMajor
	SitepulseTyreAlarmSeverityWire = AlarmSeverityMajorWire
)

// SitepulseOverheatThreshold is the engine temperature (degrees Celsius) the overheat
// rule fires ABOVE. A metric running HIGH, so Op is OpGt. Like the low-fuel threshold
// it is the SHARED half of a contract with the Unity player, whose thermal model
// generates the temperature in another process: the scene's "heat up the engine" input
// is judged against this value by the live run, not by a test in this module.
const SitepulseOverheatThreshold = 105.0

// SitepulseTyrePressureThreshold is the tyre pressure (kPa) the tyre rule fires BELOW.
// Pressure is a DEPLETING quantity, so this is the second rule to set Op: OpLt — a
// `gt` here would alarm on healthy tyres and go quiet on a flat one. It is the shared
// half of a contract with the Unity player: a healthy machine reports a nominal
// pressure comfortably above it, and a puncture drains below it.
const SitepulseTyrePressureThreshold = 600.0

// SitepulseLowFuelThreshold is the fuel percentage the DETECT rule fires BELOW.
//
// 🔴 THE DIRECTION IS THE POINT. Every scenario before this one alarms on a metric
// running HIGH, and the rule builder hardcoded "gt" precisely because an inverted
// operator looks configured and silently alarms on the wrong half of the cycle. Fuel
// is a DEPLETING quantity, so this rule is the first to set Op: OpLt — a rule reading
// `gt 15` here would raise low-fuel on a nearly full tank and go silent on an empty
// one, with the manifest, the publish gate, the compiler and the alarm table all
// reporting success.
//
// It is a lone constant rather than half of a curve/threshold pair like widgetlab's
// and buildingpulse's, because there is no curve on this side to hold it against: the
// fuel level is generated by the Unity player, in another process and another
// language. The threshold is therefore the SHARED half of that contract, and the
// scene's drain rate is judged against it by the live acceptance run, not by a test in
// this module. Nothing here can close that seam; saying so is better than a test that
// pretends to.
const SitepulseLowFuelThreshold = 15.0

// sitepulseMachineRules is the equipment profile's detection rules: the original low-fuel
// rule (alarm AND command), then the engine overheat and low tyre pressure rules, which
// alarm and send nothing. Every rule is Enabled, because publish-time validation only
// gates ENABLED rules.
func sitepulseMachineRules() []DetectionRuleSpec {
	return append(sitepulseFuelAndHeatRules(SitepulseRuleToken, SitepulseOverheatRuleToken),
		ThresholdAlarmRule{
			Token:     SitepulseTyreRuleToken,
			Name:      sitepulseTyreRuleName,
			Metric:    SitepulseTyreKey,
			Op:        OpLt,
			Threshold: SitepulseTyrePressureThreshold,
			Severity:  SitepulseTyreSeverity,
			AlarmKey:  SitepulseTyreAlarmKey,
			Enabled:   true,
		}.Spec())
}

// sitepulseDozerRules is the dozer profile's rules: low fuel and overheat, and no tyre rule,
// because a dozer has no tyres.
func sitepulseDozerRules() []DetectionRuleSpec {
	return sitepulseFuelAndHeatRules(SitepulseDozerRuleToken, SitepulseDozerOverheatRuleToken)
}

// sitepulseFuelAndHeatRules builds the low-fuel and overheat rules under the given tokens, so
// the two profiles that carry them cannot drift apart in key, threshold or severity.
func sitepulseFuelAndHeatRules(fuelToken, overheatToken string) []DetectionRuleSpec {
	return []DetectionRuleSpec{
		ThresholdAlarmRule{
			Token:      fuelToken,
			Name:       sitepulseRuleName,
			Metric:     SitepulseFuelKey,
			Op:         OpLt,
			Threshold:  SitepulseLowFuelThreshold,
			Severity:   SitepulseSeverity,
			AlarmKey:   SitepulseAlarmKey,
			CommandKey: SitepulseRefuelCommandKey,
			// A machine that is offline when the rule fires should not be handed a stale
			// refuel order a week later.
			CommandExpiresAfter: SitepulseRefuelCommandExpiry,
			Enabled:             true,
		}.Spec(),
		ThresholdAlarmRule{
			Token:     overheatToken,
			Name:      sitepulseOverheatRuleName,
			Metric:    SitepulseEngineTempKey,
			Op:        OpGt,
			Threshold: SitepulseOverheatThreshold,
			Severity:  SitepulseOverheatSeverity,
			AlarmKey:  SitepulseOverheatAlarmKey,
			Enabled:   true,
		}.Spec(),
	}
}

// sitepulseMachineCommands is the machines' command vocabulary under the given definition
// tokens: goto-area and goto-refuel. Both profiles that carry it build it here, so the keys
// and the parameter schema — the contract with the scene — are one definition.
func sitepulseMachineCommands(gotoToken, refuelToken string) []CommandSpec {
	return []CommandSpec{
		{
			Token:           gotoToken,
			CommandKey:      SitepulseGotoCommandKey,
			Name:            "Go To Area",
			ParameterSchema: sitepulseGotoParameterSchema,
		},
		{
			Token:      refuelToken,
			CommandKey: SitepulseRefuelCommandKey,
			Name:       "Go Refuel",
		},
	}
}

// sitepulseAreas is the site's three zones, freshly built per call.
//
// Fresh rather than a package-level slice because a manifest is handed out to callers
// (Provision, the fixture walks, a test) and a shared backing array makes one caller's
// accidental write everyone's. Same reason widgetlab builds its zones per call.
func sitepulseAreas() []AreaSpec {
	return []AreaSpec{
		{Token: SitepulseZoneCutToken, Name: "Excavation Face", AreaTypeToken: SitepulseAreaTypeToken},
		{Token: SitepulseZoneFillToken, Name: "Fill Ground", AreaTypeToken: SitepulseAreaTypeToken},
		{Token: SitepulseZoneYardToken, Name: "Equipment Yard", AreaTypeToken: SitepulseAreaTypeToken},
	}
}

// sitepulseGotoParameterSchema is sp-cmd-goto's parameter descriptors, as the JSON
// array the platform stores and the console's typed form renders.
//
// 🔴 THE ENUM IS DERIVED FROM THE AREAS, not typed out beside them, and that is not
// tidiness. The enum is the console's (and the scene's) whole idea of where a machine
// may be sent; the Areas are what the platform actually provisions. Written as two
// lists they drift on the first zone rename — and the failure is quiet in the worst
// way, because a goto-area naming a zone that no longer exists is a grammar-valid
// STRING that the enqueue gate accepts against the schema and the scene then cannot
// resolve to anywhere. Deriving makes the zone list the only thing to edit, which is
// also what makes S2's "add an enum value to the manifest, the scene's action UI
// changes with no scene code change" true by construction rather than by discipline.
//
// One parameter, unlike widgetlab's deliberately two-typed schema: widgetlab's job is
// to exercise every branch of the console's form renderer, and this scenario's is to
// move a machine.
var sitepulseGotoParameterSchema = buildSitepulseGotoParameterSchema()

func buildSitepulseGotoParameterSchema() string {
	zones := sitepulseAreas()
	tokens := make([]string, len(zones))
	for i, z := range zones {
		tokens[i] = z.Token
	}
	// The keys and the SCALAR/STRING vocabulary are device-management's ParameterSpec
	// json tags and its ADR-016 MetricDataType, mirrored by hand for the reason
	// everything in this module mirrors wire vocabulary: dc-simulator is deliberately an
	// untrusted external client and cannot import the owning type. Unlike a rule
	// definition this one is NOT gated by the authored-rules fixture — the fixture
	// records rule documents, not command schemas — so its only judge is
	// ValidateParameterSchema at create time, on a live cluster.
	raw, err := json.Marshal([]map[string]any{{
		"name":     SitepulseGotoAreaParam,
		"kind":     "SCALAR",
		"dataType": "STRING",
		"required": true,
		"enum":     tokens,
	}})
	if err != nil {
		// Marshaling a static map of strings cannot fail; a failure here is a programming
		// error, not a runtime condition, so fail at init rather than hand Provision a
		// command definition with no schema.
		panic(fmt.Sprintf("sitepulse: marshal %s parameter schema: %v", SitepulseGotoCommandDef, err))
	}
	return string(raw)
}

// NewSitepulse returns the construction-site Sim seeded from the handshake.
// Prefer NewSim, which validates load against the manifest.
func NewSitepulse(seed int64, load Load) Sim {
	return &sitepulse{seed: seed, load: load}
}

func (s *sitepulse) Manifest() SimManifest {
	manifest := SimManifest{
		Name: "sitepulse",
		Seed: s.seed,
		// A legitimate scale knob, unlike widgetlab: the board does bind named machines,
		// but it is built below from the RESIZED population, so `--devices` cannot leave
		// it pointing at a device the run lacks (its card rows cap at one row per kind and
		// say so), and the scene resolves whatever externalIds exist. `--devices` means
		// "more machines of each kind": it sizes the three machine populations and leaves
		// the single plant alone (PopulationSpec.FixedCount).
		FixedTopology: false,
		// The Unity player publishes this scenario's telemetry, so Sim.Tick emits
		// nothing (see Tick). Declared, because "resizable" is not "load-drivable": a
		// load harness drives Tick directly and reconciles what the DRIVER accepted, so
		// without this a run started against sitepulse — by a --manifest offering built
		// from the registry, or by a harness defaulting the id from the handshake —
		// would hold for its whole window, apply zero load, and fail the min-accepted
		// floor with a message about lost load flags.
		DevicesPublishTheirOwnTelemetry: true,
		// The Unity player IS the device — see the type comment for why the other two
		// modes are each actively wrong here. Validate enforces the half of the contract
		// this side owns: a far end with no command vocabulary is refused, because the
		// published CommandDefinitions are the entire contract between this manifest and
		// a process that cannot see it.
		CommandFarEnd: FarEndExternal,
		CustomerTypes: []CustomerTypeSpec{
			{Token: SitepulseCustomerTypeToken, Name: "Contractor"},
		},
		Customers: []CustomerSpec{
			{Token: SitepulseCustomerToken, Name: "Acme Earthworks", CustomerTypeToken: SitepulseCustomerTypeToken},
		},
		AreaTypes: []AreaTypeSpec{
			{Token: SitepulseAreaTypeToken, Name: "Site Zone"},
		},
		Areas: sitepulseAreas(),
		AssetTypes: []AssetTypeSpec{
			{Token: SitepulseAssetTypeToken, Name: "Fixed Plant"},
		},
		Assets: []AssetSpec{
			{Token: SitepulseRefuelStationToken, Name: "Refuelling Station", AssetTypeToken: SitepulseAssetTypeToken},
		},
		GeoFences: sitepulseGeoFences(),
		Profiles: []ProfileSpec{
			{
				Token:    SitepulseProfileToken,
				Name:     "Site Pulse Equipment Profile",
				Category: "vehicle",
				Metrics: []MetricSpec{
					{Key: SitepulseFuelKey, Name: "Fuel Level", DataType: "DOUBLE", Unit: "%"},
					{Key: SitepulseEngineTempKey, Name: "Engine Temperature", DataType: "DOUBLE", Unit: "C"},
					{Key: SitepulseEngineHoursKey, Name: "Engine Hours", DataType: "DOUBLE", Unit: "h"},
					{Key: SitepulsePayloadKey, Name: "Payload", DataType: "DOUBLE", Unit: "t"},
					{Key: SitepulseTyreKey, Name: "Tyre Pressure", DataType: "DOUBLE", Unit: "kPa"},
				},
				// Two commands, and only one of them is chained by a rule. goto-refuel is
				// argument-free ON PURPOSE: REACT's sendCommand payload is STATIC — frozen at
				// authoring time, with no templating and no expressions — so the platform can
				// say "go and refuel" but cannot compute "go to the nearest station". That is
				// the authority split doing its job rather than a limitation to design around:
				// the platform issues the task, the machine picks the route.
				//
				// goto-area is the parameterised twin, published at S0 even though no rule
				// sends it, because it is what S2's console command-button and the scene's own
				// action UI enqueue against — and because a profile's command vocabulary is
				// what an external far end SUBSCRIBES for, so a command that appears later is a
				// contract change to a client in another process.
				Commands: sitepulseMachineCommands(SitepulseGotoCommandDef, SitepulseRefuelCommandDef),
				// Three rules. The low-fuel rule is the first in the tree to both ALARM and ACT.
				//
				// CommandKey is SitepulseRefuelCommandKey — the command's KEY, never its Token
				// and never its display Name. Manifest.Validate cross-checks it against this
				// same profile's declared keys, so a slip is a loud bootstrap error naming both
				// sides rather than a dead-letter on first firing.
				//
				// The overheat and tyre rules only ALARM: they render the single-action
				// document, and the machine's response to either is the scene's own.
				//
				// All Enabled, because publish-time validation only gates ENABLED rules — a
				// disabled one is published unchecked and would make a broken predicate look
				// accepted. See sitepulseMachineRules.
				DetectionRules: sitepulseMachineRules(),
			},
			{
				// The dozer's profile: the equipment profile minus payload, tyre pressure and
				// the tyre rule, which a tracked machine has no use for. Same commands (by key)
				// and the same fuel and overheat rules, under tokens of its own.
				Token:    SitepulseDozerProfileToken,
				Name:     "Site Pulse Dozer Profile",
				Category: "vehicle",
				Metrics: []MetricSpec{
					{Key: SitepulseFuelKey, Name: "Fuel Level", DataType: "DOUBLE", Unit: "%"},
					{Key: SitepulseEngineTempKey, Name: "Engine Temperature", DataType: "DOUBLE", Unit: "C"},
					{Key: SitepulseEngineHoursKey, Name: "Engine Hours", DataType: "DOUBLE", Unit: "h"},
				},
				Commands:       sitepulseMachineCommands(SitepulseDozerGotoCommandDef, SitepulseDozerRefuelCommandDef),
				DetectionRules: sitepulseDozerRules(),
			},
			{
				// The crusher plant's profile. Its own profile rather than the equipment one
				// because it reports metrics no machine does (and the equipment profile's
				// fuel and tyre metrics mean nothing to it). No commands: nothing commands
				// the plant, so the Unity player must not wait on a command subscription for
				// it. No rules.
				Token:    SitepulsePlantProfileToken,
				Name:     "Site Pulse Plant Profile",
				Category: "industrial",
				Metrics: []MetricSpec{
					{Key: SitepulseThroughputKey, Name: "Throughput", DataType: "DOUBLE", Unit: "t/h"},
					{Key: SitepulsePlantRunningKey, Name: "Running", DataType: "BOOLEAN"},
				},
			},
		},
		// The loader and the hauler share the equipment profile; the dozer has its own, since
		// it carries no load and has no tyres; and a fixed plant type has its own too.
		DeviceTypes: []DeviceTypeSpec{
			{Token: SitepulseDozerTypeToken, Name: "Site Pulse Dozer", ProfileToken: SitepulseDozerProfileToken},
			{Token: SitepulseLoaderTypeToken, Name: "Site Pulse Wheel Loader", ProfileToken: SitepulseProfileToken},
			{Token: SitepulseHaulerTypeToken, Name: "Site Pulse Haul Truck", ProfileToken: SitepulseProfileToken},
			{Token: SitepulsePlantTypeToken, Name: "Site Pulse Crusher Plant", ProfileToken: SitepulsePlantProfileToken},
		},
		// The dozer population stays FIRST: tests and consumers that read "the first device"
		// were written against it.
		//
		// The externalId is the SCENE'S binding key (ADR-049): the player resolves
		// devicesByExternalId(["SP-DZ-0001"]) to the addressing token, then the
		// credential, and binds its object to the result. So these patterns are a
		// published contract with another repo's authored scene, not an internal naming
		// choice — which is why they are padded to four digits they do not need: widening
		// them later would rename every machine the scene knows.
		//
		// Each machine population round-robins across the three zones by its own index, so
		// six of a kind lands two in each zone and eighteen machines land six per zone.
		// That is the device's INITIAL placement — the platform's record of where the
		// machine is anchored — not a live position; position is a LocationEvent the
		// player emits.
		Populations: []PopulationSpec{
			{
				OfType:            SitepulseDozerTypeToken,
				Count:             sitepulseMachinesPerKind,
				TokenPattern:      "sp-dozer-{n:02d}",
				ExternalIdPattern: "SP-DZ-{n:04d}",
				DistributeAcross:  []string{"area"},
			},
			{
				OfType:            SitepulseLoaderTypeToken,
				Count:             sitepulseMachinesPerKind,
				TokenPattern:      "sp-loader-{n:02d}",
				ExternalIdPattern: "SP-LD-{n:04d}",
				DistributeAcross:  []string{"area"},
			},
			{
				OfType:            SitepulseHaulerTypeToken,
				Count:             sitepulseMachinesPerKind,
				TokenPattern:      "sp-hauler-{n:02d}",
				ExternalIdPattern: "SP-HL-{n:04d}",
				DistributeAcross:  []string{"area"},
			},
			{
				// The one crusher. FixedCount: --devices sizes the machines, not the plant.
				// With a population of one the round-robin anchors it to the first zone, the
				// cut face, where the material comes out of the ground; without an area
				// anchor its telemetry would be unreachable by any area-scoped query.
				OfType:            SitepulsePlantTypeToken,
				Count:             sitepulsePlantCount,
				FixedCount:        true,
				TokenPattern:      "sp-plant-{n:02d}",
				ExternalIdPattern: "SP-PL-{n:04d}",
				DistributeAcross:  []string{"area"},
			},
		},
	}

	// The S1 board (fleet fuel + alarms beside the 3D window) is built from the RESIZED
	// population, resize first and Expand second, so it binds only machines this run
	// provisions. Manifest.Validate does not check dashboard bindings. See
	// buildSitepulseDashboard, including why it carries no command widget yet.
	//
	// Having a dashboard makes Provision require the handshake's dashboard-management
	// endpoint, which a sitepulse handshake did not need before; `dcctl sim create`
	// always writes it.
	manifest = resize(s.load, manifest)
	devices := manifest.Expand(manifest.Seed)
	definition, err := buildSitepulseDashboard(devices)
	if err != nil {
		// A population this scenario declares always has a plant and a dozer, so this is a
		// programming error, not a runtime condition.
		panic(fmt.Sprintf("sitepulse: build dashboard definition: %v", err))
	}
	truck, err := buildSitepulseTruckBoard(devices)
	if err != nil {
		panic(fmt.Sprintf("sitepulse: build haul truck board: %v", err))
	}
	manifest.Dashboards = []DashboardSpec{{
		Token:       SitepulseDashboardToken,
		Name:        sitepulseDashboardName,
		Description: "Fleet fuel, haul-truck payload, active site alarms, machine positions and the crusher plant for the Site Pulse construction-site scenario.",
		Definition:  definition,
	}, {
		Token:       SitepulseTruckBoardToken,
		Name:        "Haul truck",
		Description: "Replay where one haul truck drove, beside its payload and fuel.",
		Definition:  truck,
	}}
	return manifest
}

func (s *sitepulse) Bootstrap(ctx context.Context, rt *Runtime) error {
	return Provision(ctx, rt, s.Manifest())
}

// Tick does nothing, and that is this scenario's design rather than an unfinished
// method.
//
// 🔴 READ THIS BEFORE "FIXING" IT BY ADDING AN EMITTER. sitepulse is the first
// scenario of the game/interactive archetype: the Unity player holds the device's own
// MQTT session under the device's own credential and publishes fuel_pct,
// engine_temp_c, engine_hours, payload_t, tyre_pressure_kpa and its LocationEvents to
// `{instance}/{tenant}/devices/{deviceToken}/events` itself, and the plant publishes
// throughput_tph and plant_running the same way. The machine's state — how
// fast the tank drains, where it is on the haul road, whether it has finished the
// refuelling task — lives in the game loop, so the platform's view of it can only come
// from there. A Go emitter here would not be a fallback: it would publish a SECOND,
// contradicting reading for the same device, and the alarm would then be raised
// against telemetry the machine on screen knows nothing about — the low-fuel loop
// firing while the dozer's own tank is full.
//
// So this returns nil rather than emitting, and the consequence is that a running
// sitepulse reports an achieved rate of exactly zero on /status. That is expected and
// nothing treats it as a failure: the tick loop counts ticks and attributes sheds but
// asserts nothing about emits, Stats.Snapshot divides an unchanging numerator, and
// bootstrap's post-publish liveness assert is about detection rules being ACTIVE, not
// about telemetry having flowed. The honest reading of `emitted: 0` on this scenario is
// "the Go runner emitted nothing", which is true; whether the DEVICE is emitting is a
// question only event-management can answer, and the acceptance run asks it there.
//
// 🔴 THERE IS EXACTLY ONE PLACE A ZERO RATE IS A FAILURE, and an earlier version of
// this comment was WRONG about how anyone gets there. It claimed reaching it meant
// someone had deliberately pointed a measurement at a scenario that generates nothing.
// Two paths falsify that, and both arrive with nobody having chosen this scenario:
// cmd/loadtest-contention builds its --manifest offering FROM THE REGISTRY, and
// cmd/loadtest, -monitor and -selftest default the id from the HANDSHAKE — so
// `loadtest --handshake <a sitepulse sim>.json` drives it by simply pointing at the sim
// that already exists. The harness calls Sim.Bootstrap directly, bypassing the
// Lifecycle entirely, then holds for its whole window and fails the MinAccepted floor
// (loadtest/oracle.go's InvLoadApplied, default 1000) with a message about a job that
// lost its load flags — a true failure reported as the wrong cause.
//
// So "resizable" quietly stopped meaning "load-drivable" the moment this scenario
// registered, and the fix is a declaration rather than a narrower comment:
// DevicesPublishTheirOwnTelemetry on the manifest above, which
// loadtest.Profile.Validate refuses up front by name and which
// sim.LoadDrivableManifestIds keeps out of any tool's offering. The floor itself stays
// exactly as it is — a gate that applied no load must never report a clean result.
//
// The lifecycle still runs its loop over this no-op, which is deliberate: Start/Stop,
// the shed-transition logging and the tick accounting are the same code paths for every
// scenario, and special-casing a scenario out of the loop would make the one archetype
// that behaves differently ALSO the one whose lifecycle is untested.
//
// 🔴 THE ONE EXCEPTION IS OPT-IN: a process started with --play-devices (PlayDevices)
// has no Unity player, and plays the device plane itself (sitepulse_device_plane.go),
// porting the scene's machine model and fleet tracks. That is the same device plane,
// moved, not a second one, and it is only sound while no player runs against the sim:
// the operator who turns it on is the one who knows that.
func (s *sitepulse) Tick(ctx context.Context, rt *Runtime) error {
	if s.player != nil {
		return s.player.tick(ctx, rt)
	}
	return nil
}
