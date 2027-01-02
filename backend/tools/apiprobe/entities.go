// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// entity is one creatable thing: how to make it, and how to read it back.
//
// 🔑 THE TABLE IS THE COVERAGE CLAIM. Everything this tool asserts is scoped to
// what is listed here, so it is written as DATA and printed by `apiprobe
// coverage` — an entity nobody added is then a row somebody can count, rather
// than absent code nobody can see. A tool that silently covers a fraction of the
// API and reports PASS is the vacuous check this whole rig exists to argue
// against.
//
// ⚠️ IT IS AN ORDERED SEQUENCE, NOT A SET. A device type needs a profile, a
// device needs a type, a policy needs a channel. Later entries read earlier
// tokens out of the state, so reordering the slice breaks the run — which is why
// dependencies are named in each entry's comment rather than inferred.
type entity struct {
	// Name is the stable identifier on the receipt. Never reuse or rename one:
	// a receipt written before an upgrade is read after it, so a renamed entity
	// reads as one entity missing and one unexpected.
	Name string

	// Area is the functional area whose GraphQL endpoint serves it, i.e. the
	// `<area>` in /api/<area>/graphql.
	Area string

	// Mutation is the create field, Input the FULL GraphQL type of its variable
	// (written out with its own `!` and brackets rather than decorated here, so
	// the entry says exactly what the schema says), and Arg its argument name —
	// "request" everywhere except the bulk-relationship create, which takes
	// `requests`.
	Mutation string
	Input    string
	Arg      string

	// Read is the read-back query field.
	Read string

	// Single marks a read-back that returns a NULLABLE OBJECT rather than the
	// usual non-null list.
	//
	// 🔴 THE LIST FORM IS NOT UNIVERSAL, WHICH AN EARLIER DRAFT OF THIS TOOL
	// ASSUMED. dashboard(token:) and connector(token:) are single nullable
	// lookups; everything else is a *sByToken(tokens:[…]) list. Both give
	// "missing" an exact definition — an empty list, or a null — but they are
	// different JSON, and inferring which one arrived would turn a schema that
	// changed KIND into a silent pass instead of a SHAPE finding.
	Single bool

	// Publish marks a version-producing publish op rather than a create. See
	// publishes.go: the mutation takes scalar arguments instead of an input object,
	// and the read-back is a list keyed by the PARENT's token.
	Publish bool

	// ReadInput is the GraphQL type of the read query's CRITERIA variable, for the
	// entities addressed by a natural key rather than by a token — an entity
	// attribute is (entityType, entity, scope, attrKey); a facet key is
	// (memberType, key). Set it and ReadVars together; the read then renders as
	// `read(criteria:$c){results{…}}` and unwraps the results envelope.
	ReadInput string

	// ReadVars is the criteria value. A plain map, not a builder over state, because
	// verify runs in a DIFFERENT PROCESS from seed and has only the receipt: it never
	// holds a state to build from. That is affordable only because every value the
	// seed writes is a deterministic literal, which is the same property the receipt
	// already depends on.
	ReadVars map[string]any

	// Requires names TYPE.FIELD pairs the baseline must declare for this row to be
	// seedable — the FIELD-level check `supports` otherwise refuses to make.
	//
	// 🔑 IT IS OPT-IN PER ROW, WHICH IS WHAT MAKES IT SAFE. baseline.go's header
	// explains why field-checking every row would be a fail-open dressed as caution:
	// a later release adding one field to a covered type would silently skip the
	// WHOLE entity, trading that field for the loss of every other field on the row,
	// in a tool whose job is to notice loss. Naming the requirement here inverts
	// that: a row is skipped only for the field it was WRITTEN for, and a row that
	// names none is matched by name exactly as before.
	//
	// The rule for using it: a row that carries a Requires must be a LEAF — no
	// Record, and nothing may read its token out of the state — because a skipped
	// row that others depend on is refused rather than skipped, which turns the
	// escape hatch back into a hard failure. Dependents derive its token with
	// state.tok and carry the SAME Requires, so a dependent can never outlive the
	// row it needs.
	Requires []string

	// ReadAll marks a read that takes NO argument and returns every row of its kind the
	// tenant can see — tenantRoles lists the instance's roles and the tenant's own in one
	// answer, and there is no by-token door to ask instead. MatchBy is then required: it
	// is what picks THIS row out of the list, and the read renders as `read{…}` with no
	// variables at all, because declaring a $token nothing uses is a validation error.
	ReadAll bool

	// Singleton marks a read that takes NO argument and returns ONE nullable object: the
	// tenant's own configuration record, of which there is at most one per tenant
	// (semanticContext). It renders as `read{…}` like ReadAll, and absence is a null as
	// for Single. The row has no token, so the entity supplies its receipt key through
	// TokenFrom.
	Singleton bool

	// AbsentIfNull names a selected field whose null means the row is ABSENT, for a
	// Singleton read that never answers null itself: semanticContext serves an empty
	// context, with a null updatedAt, to a tenant that has none stored. Without it a lost
	// row would read as a changed one (MISMATCH) rather than as missing.
	AbsentIfNull string

	// ReadArg overrides the argument name of a Single read. Empty means "token";
	// deviceClaim is keyed by `deviceToken`.
	ReadArg string

	// MatchBy names the field that identifies THIS row inside a results list whose
	// criteria cannot narrow to one.
	//
	// 🔴 Without it the read takes results[0], and for facetKeys that is whichever row
	// the server happened to order first — the criteria carry no key, and the platform
	// declares SYSTEM facets alongside the tenant's. Comparing the seeded row against a
	// system row reports MISMATCH on a healthy instance, which is the loudest wrong
	// answer this tool can give.
	MatchBy string

	// TokenFrom supplies the receipt token for an entity whose created object carries
	// none — a published version, or a natural-keyed row. The token is then only a
	// receipt KEY, not something the read is addressed by.
	TokenFrom func(*state) string

	// Bulk marks a create that returns a LIST of created objects rather than one.
	// Every element is recorded separately, so a bulk create of N devices is N
	// receipt rows and N read-backs — not one row standing in for N.
	Bulk bool

	// Wrap is the sub-key the created object sits under, for a create that
	// returns a result envelope instead of the object ({command, rejection}).
	// Reject is the sibling selection to ask for at the same time, so a refusal
	// arrives with its reason attached rather than as a bare absent object.
	Wrap   string
	Reject string
	// WrapMarker names a field that only the ENVELOPE type declares, for an envelope
	// whose Wrap field also exists on the bare type it replaced. publishDashboard
	// used to return DashboardVersion, which has a `version` of its own, so asking
	// whether the baseline's result type declares `version` cannot tell the two shapes
	// apart; `dashboard` can. Empty means Wrap itself is the discriminator.
	WrapMarker string

	// Params marks a write that takes several named arguments instead of one input
	// object — setDeviceProfileConfigurationDeclaration(token:, keys:). Each is a
	// variable of the same name, and Vars returns them as a flat map. Input is empty
	// for such a row.
	Params []param

	// Fields is the selection set, used VERBATIM in BOTH documents.
	//
	// 🔑 IT IS ONE STRING BECAUSE THE COMPARISON IS BETWEEN THE TWO RESPONSES.
	// A read that selected fewer fields than the create would narrow what this
	// tool can detect, and narrow it INVISIBLY — the missing field simply never
	// differs. Sharing the string makes that structurally impossible instead of
	// leaving it to a test to notice.
	//
	// ⚠️ Select only fields that are STORED. A derived one (a DeviceProfile's
	// deviceTypeCount rises when a type adopts it; a Command's status advances as
	// it is delivered) changes for reasons that are not data loss, and would
	// report a healthy upgrade as MISMATCH.
	Fields string

	// Vars builds the create input. It receives the run state so an entry can
	// reference a token an earlier entry produced.
	Vars func(*state) map[string]any

	// BaselineInput, when set, runs on the variables Vars built when the seed is measured
	// against an OLDER release's schemas (a nil baseline is the current release, which Vars
	// already describes). It is for an input that changed SHAPE between releases, where one
	// map cannot satisfy both: it adds what the older input type still requires, or removes
	// what it does not know. It is told what the baseline declares, never which release it is.
	BaselineInput func(b *baseline, e entity, vars map[string]any)

	// Record, when set, stores tokens from the created object into the state so
	// later entities can reference them. Most entries need none.
	Record func(*state, map[string]any)

	// Withheld, when set, is why the build under test refuses this write BY DESIGN. A seed
	// against the build under test (no --baseline-schemas) names the entity skipped with
	// this reason instead of failing on the refusal; a seed against a baseline that can
	// express it still writes it, so the upgrade drill keeps reading the row back. Remove
	// it in the change that makes the write available again: a withheld row is coverage
	// the table sweep no longer has, and its exemption says so.
	Withheld string

	// WithheldSince is the TYPE.FIELD a release declares from the one that began refusing
	// this write. A baseline that declares it refuses the seed too, so the row is skipped by
	// name there as well. Required with Withheld: without it the first drill from a release
	// that already refuses fails on that refusal instead of upgrading anything.
	WithheldSince string

	// After, when set, runs once after the create succeeded, with the authenticated
	// tenant session. It is for the one step a GraphQL mutation cannot express: an
	// artifact is declared over GraphQL and its bytes go over an HTTP PUT. A failure
	// is a refusal of the platform, reported like one.
	//
	// 🔴 AN AFTER STEP CHANGES THE ROW THE CREATE RETURNED, so that response is NOT what
	// the row holds once the seed is done: uploading an artifact's bytes moves it from
	// UPLOADING to AVAILABLE. Recording the create response would make verify report
	// that transition, which the seed itself made, as a change across the upgrade. So an
	// entity with After must also name Settled, and the seed records a fresh read taken
	// with verify's own query (readRow) once Settled accepts it. See seedOne.
	After func(ctx context.Context, c *connection, sess *userclient.TenantSession, st *state) error

	// Settled says whether a read-back shows the row in the state its After step leaves
	// it in, or why not. The seed re-reads, boundedly, until it does, and fails loudly
	// if it never does. It checks only; the comparison verify makes is still over every
	// selected field, the state included.
	Settled func(fields map[string]any) error
}

// param is one named, typed argument of a Params write.
type param struct{ Name, Type string }

func (e entity) arg() string {
	if e.Arg == "" {
		return "request"
	}
	return e.Arg
}

// createDoc renders the create mutation. Both documents are GENERATED from
// Fields rather than written out, which is what keeps the two selections
// identical; see the note on Fields.
func (e entity) createDoc() string {
	if e.Publish && len(e.Params) == 0 {
		// Standard publishes use a label, so it is rendered rather than spelled
		// out per op — see publishes.go. `description` is deliberately not sent: it
		// defaults to the parent's, and sending one would make the comparison assert
		// this tool's own literal rather than what publishing preserved.
		selection := e.Fields
		if e.Wrap != "" {
			selection = e.Wrap + "{" + e.Fields + "}"
		}
		return "mutation($token:String!,$label:String){" + e.Mutation +
			"(token:$token,label:$label){" + selection + "}}"
	}
	if len(e.Params) > 0 {
		decl := make([]string, 0, len(e.Params))
		pass := make([]string, 0, len(e.Params))
		for _, p := range e.Params {
			decl = append(decl, "$"+p.Name+":"+p.Type)
			pass = append(pass, p.Name+":$"+p.Name)
		}
		selection := e.Fields
		if e.Wrap != "" {
			selection = e.Wrap + "{" + e.Fields + "} " + e.Reject
		}
		return "mutation(" + strings.Join(decl, ",") + "){" + e.Mutation + "(" +
			strings.Join(pass, ",") + "){" + selection + "}}"
	}
	selection := e.Fields
	if e.Wrap != "" {
		selection = e.Wrap + "{" + e.Fields + "} " + e.Reject
	}
	return "mutation($req:" + e.Input + "){" + e.Mutation + "(" + e.arg() + ":$req){" + selection + "}}"
}

// readDoc renders the read-back query, in whichever of the two shapes the schema
// actually serves.
// readArg is the argument name a Single read is keyed by.
func (e entity) readArg() string {
	if e.ReadArg != "" {
		return e.ReadArg
	}
	return "token"
}

func (e entity) readDoc() string {
	if e.ReadInput != "" {
		// Criteria-addressed, and the results envelope is unwrapped by readObject.
		// pagination is deliberately NOT selected: it is a property of the QUERY, not
		// of the row, and selecting it would put a count into a comparison that exists
		// to detect a changed row.
		return "query($c:" + e.ReadInput + "){" + e.Read + "(criteria:$c){results{" + e.Fields + "}}}"
	}
	if e.ReadAll || e.Singleton {
		return "query{" + e.Read + "{" + e.Fields + "}}"
	}
	if e.Publish {
		// Keyed by the PARENT token like a Single read, but returns a LIST like the
		// default one — the third shape the schemas actually serve.
		return "query($token:String!){" + e.Read + "(token:$token){" + e.Fields + "}}"
	}
	if e.Single {
		return "query($token:String!){" + e.Read + "(" + e.readArg() + ":$token){" + e.Fields + "}}"
	}
	return "query($token:String!){" + e.Read + "(tokens:[$token]){" + e.Fields + "}}"
}

// state carries what earlier entities produced into the ones that depend on them.
type state struct {
	tenant string
	tokens map[string]string

	// The plan pins the server-assigned frame ID. Each save yields the
	// edit timestamp and placement revision consumed by publishBuilding.
	frameJSON, draftRevision, placementEpoch string
}

func newState(tenant string) *state {
	return &state{tenant: tenant, tokens: map[string]string{}}
}

// tok returns a deterministic token for an entity. Deterministic rather than
// random deliberately: a receipt is read by a DIFFERENT process after an
// upgrade, and a value that has to survive that is easier to debug when it can
// be predicted from the entity name alone.
func (s *state) tok(name string) string { return "apiprobe-" + name }

// record stores the created object's token under key, for later entries to read.
func record(key string) func(*state, map[string]any) {
	return func(s *state, o map[string]any) { s.tokens[key] = str(o["token"]) }
}

// meta is the metadata document every entity carries: one key naming the entity
// it belongs to, so a row found by hand in the database says what wrote it.
func meta(name string) string { return `{"probe":"` + name + `"}` }

// probeMetricKey is the metric the probe declares and the probe's detection rule
// then references. They are the same string on purpose: a rule pointing at a
// metric nobody declared would still write successfully, and the pair is more
// representative of a real profile than two unrelated entries would be.
const probeMetricKey = "temp"

// probeCommandKey is the command the probe declares on the profile and then
// issues, for the same reason.
const probeCommandKey = "reboot"

// The coverage table — every tenant-plane create mutation the platform serves.
var entities = []entity{
	// ---- device-management: the profile spine ----------------------------
	{
		// The spine's root: everything a device does is declared on its profile.
		Name:     "device-profile",
		Area:     "device-management",
		Mutation: "createDeviceProfile",
		Input:    "DeviceProfileCreateRequest!",
		Read:     "deviceProfilesByToken",
		// deviceTypeCount is deliberately NOT selected: it counts the types that
		// adopt this profile, so the very next entry would change it.
		//
		// 🔴 NOR IS activeVersion, AND IT USED TO BE. It is a stored column, which is
		// why it looked safe — but the seed now PUBLISHES this profile (publishes.go),
		// and publishing moves it from null to 1. Comparing the create response against
		// a read-back taken after that reports a healthy instance as MISMATCH, which is
		// the same trap deviceTypeCount is excluded for: not "is it derived?" but "does
		// anything OTHER than data loss change it between seed and verify?".
		// Nothing is lost by dropping it — device-profile-version asserts the published
		// version directly, which is the stronger claim.
		Fields: "token name description category metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("device-profile"),
				"name":        "apiprobe profile",
				"description": "Written by apiprobe; read back to prove the upgrade preserved it.",
				"category":    "probe",
				"metadata":    meta("device-profile"),
			}}
		},
		Record: record("profile"),
	},
	{
		// Depends on: device-profile.
		Name:     "metric-definition",
		Area:     "device-management",
		Mutation: "createMetricDefinition",
		Input:    "MetricDefinitionCreateRequest!",
		Read:     "metricDefinitionsByToken",
		Fields:   "token name description metricKey dataType unit minValue maxValue enum descriptor metadata deviceProfile{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("metric-definition"),
				"deviceProfileToken": s.tokens["profile"],
				"metricKey":          probeMetricKey,
				"name":               "Temperature",
				"description":        "The metric the probe's detection rule reads.",
				"dataType":           "DOUBLE",
				"unit":               "C",
				"minValue":           -40,
				"maxValue":           125,
				"metadata":           meta("metric-definition"),
			}}
		},
	},
	{
		// Depends on: device-profile. Its key is what the probe's command names.
		Name:     "command-definition",
		Area:     "device-management",
		Mutation: "createCommandDefinition",
		Input:    "CommandDefinitionCreateRequest!",
		Read:     "commandDefinitionsByToken",
		Fields:   "token name description commandKey parameterSchema metadata deviceProfile{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("command-definition"),
				"deviceProfileToken": s.tokens["profile"],
				"commandKey":         probeCommandKey,
				"name":               "Reboot",
				"description":        "The command the probe later enqueues.",
				// 🔴 NOT a JSON Schema. parameterSchema is an ORDERED
				// []ParameterSpec (ADR-043), and the field's GraphQL type is
				// String — so a JSON-Schema document is accepted by the schema,
				// by every document check here, and by nothing on a cluster. The
				// bounds are carried deliberately: they make the stored jsonb a
				// nested document rather than a flat one, which is what the
				// upgrade has to bring across intact.
				"parameterSchema": `[{"name":"delaySeconds","description":"Delay before the reboot.",` +
					`"kind":"SCALAR","dataType":"INT","required":true,"minValue":0,"maxValue":3600}]`,
				"metadata": meta("command-definition"),
			}}
		},
	},
	{
		// Depends on: device-profile. Authored DISABLED: the probe is checking
		// that the rule document survives, not running the engine, and an enabled
		// rule left behind by a drill is a live alarm source in the drill tenant.
		Name:     "detection-rule",
		Area:     "device-management",
		Mutation: "createDetectionRule",
		Input:    "DetectionRuleCreateRequest!",
		Read:     "detectionRulesByToken",
		Fields:   "token name description definition authoringGraph enabled metadata entityGroupToken entityGroupVersion deviceProfile{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("detection-rule"),
				"deviceProfileToken": s.tokens["profile"],
				"name":               "Overheating",
				"description":        "Inert by design; the probe asserts the document, not the engine.",
				"definition":         `{"type":"threshold","metric":"` + probeMetricKey + `","op":">","value":30}`,
				"enabled":            false,
				"metadata":           meta("detection-rule"),
			}}
		},
	},
	{
		Name:     "geo-fence",
		Area:     "device-management",
		Mutation: "createGeoFence",
		Input:    "GeoFenceCreateRequest!",
		Read:     "geoFencesByToken",
		// kind is derived from the geometry document rather than stored beside
		// it, so selecting it also asserts the derivation still agrees.
		Fields: "token name description geometry kind metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("geo-fence"),
				"name":        "apiprobe yard",
				"description": "A closed WGS84 ring; the first and last coordinate are the same point.",
				"geometry": `{"kind":"POLYGON_2D","geometry":{"type":"Polygon","coordinates":` +
					`[[[-90.0,35.0],[-90.0,35.01],[-89.99,35.01],[-89.99,35.0],[-90.0,35.0]]]}}`,
				"metadata": meta("geo-fence"),
			}}
		},
	},

	{
		// The tenant's semantic context, so the semantic_contexts table has a row the drill
		// can watch across an upgrade. One per tenant and addressed by no token, so it is
		// read back with the argument-less semanticContext (Singleton) and keyed on the
		// receipt by name. Selecting packVersions asserts the versions recorded when the
		// context was set survive an upgrade that ships newer packs: they are what was
		// validated against, not what the running build ships.
		//
		// 🔴 semanticContext NEVER ANSWERS NULL: a tenant with no stored context reads as an
		// empty one whose updatedAt is null. So updatedAt is selected and AbsentIfNull judges
		// presence by it; a lost row is reported missing, not compared as a changed one.
		//
		// A SKIPPABLE LEAF: it carries the Requires of the semantic layer, so a baseline
		// that predates it skips the row, and nothing records its token.
		Name:         "semantic-context",
		Area:         "device-management",
		Mutation:     "setSemanticContext",
		Input:        "SemanticContextRequest!",
		Read:         "semanticContext",
		Singleton:    true,
		Requires:     []string{"SemanticContextRequest.enabledPacks"},
		Fields:       "enabledPacks customPrefixes{prefix namespace} packVersions{pack version} updatedAt",
		AbsentIfNull: "updatedAt",
		TokenFrom:    func(s *state) string { return s.tok("semantic-context") },
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				// Sorted, as the context serves them.
				"enabledPacks": []any{"BRICK", "SDM_STREETLIGHTING"},
				"customPrefixes": []any{map[string]any{
					"prefix": "apiprobe", "namespace": "https://apiprobe.example/ontology#"}},
			}}
		},
	},
	{
		Name:     "local-frame",
		Area:     "device-management",
		Mutation: "createLocalFrame",
		Input:    "LocalFrameCreateRequest!",
		Read:     "localFramesByToken",
		Requires: []string{"LocalFrameCreateRequest.yawDegrees"},
		Fields:   "token name description latitude longitude elevationMeters yawDegrees",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token": s.tok("local-frame"), "name": "apiprobe hall",
				"description": "A hall turned 37.5 degrees from north.",
				"latitude":    47.25, "longitude": 8.5, "elevationMeters": 412.5, "yawDegrees": 37.5,
			}}
		},
	},
	{
		Name:     "building",
		Area:     "device-management",
		Mutation: "createBuilding",
		Input:    "BuildingCreateRequest!",
		Requires: []string{"BuildingCreateRequest.document", "Query.buildingVersion"},
		Read:     "buildingsByToken",
		Fields:   "token name",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token": s.tok("building"), "name": "apiprobe hall",
				"document": buildingDocument(s.frameJSON, "pending", "Initial", false),
			}}
		},
	},
	{
		// A weekly maintenance window, so the maintenance_windows table has a row the drill
		// can watch across an upgrade (the table sweep fails on a tenant-scoped table
		// nothing wrote to). Slots are stored as a canonical JSON document, so selecting
		// them asserts the canonical form survives the upgrade byte for byte.
		//
		// A SKIPPABLE LEAF, with the next two rows: all three carry the Requires of the
		// feature they belong to, so a baseline that predates maintenance windows skips the
		// whole group and a newer one runs it. It deliberately does NOT Record: a recorded
		// row cannot be skipped (plan refuses it, because dependents would send an empty
		// token), so the windowed device type derives this token with state.tok instead —
		// a pure function of the name, the same string whether or not this row ran.
		Name:     "maintenance-window",
		Area:     "device-management",
		Mutation: "createMaintenanceWindow",
		Input:    "MaintenanceWindowCreateRequest!",
		Read:     "maintenanceWindowsByToken",
		Requires: []string{"MaintenanceWindowCreateRequest.slots"},
		Fields:   "token name description timezone slots metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("maintenance-window"),
				"name":        "apiprobe window",
				"description": "Sunday 02:00 for four hours, plant time.",
				"timezone":    "Europe/Berlin",
				// Canonical form: keys in the order the server re-encodes them, no
				// whitespace, so the stored document equals what was sent.
				"slots":    `[{"day":"SUNDAY","start":"02:00","durationMinutes":240}]`,
				"metadata": meta("maintenance-window"),
			}}
		},
	},
	{
		// Depends on: device-profile, maintenance-window. A second device type that uses the
		// window, so the type -> window reference (a foreign key on an existing table) is
		// watched across the upgrade as well as the window row itself. Carries the window's
		// Requires so it can never outlive the row it needs.
		Name:     "device-type-windowed",
		Area:     "device-management",
		Mutation: "createDeviceType",
		Input:    "DeviceTypeCreateRequest!",
		Read:     "deviceTypesByToken",
		Requires: []string{"MaintenanceWindowCreateRequest.slots", "DeviceTypeCreateRequest.maintenanceWindowToken"},
		Fields:   "token name metadata profile{token} maintenanceWindow{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":                  s.tok("device-type-windowed"),
				"name":                   "apiprobe windowed type",
				"profileToken":           s.tokens["profile"],
				"maintenanceWindowToken": s.tok("maintenance-window"),
				"metadata":               meta("device-type-windowed"),
			}}
		},
	},
	{
		// Depends on: device-profile. A DISRUPTIVE command, so the impact column on
		// command_definitions is watched across the upgrade: an impact lost to an upgrade
		// reads back as NORMAL and silently stops holding the command for its window.
		Name:     "command-definition-disruptive",
		Area:     "device-management",
		Mutation: "createCommandDefinition",
		Input:    "CommandDefinitionCreateRequest!",
		Read:     "commandDefinitionsByToken",
		Requires: []string{"CommandDefinitionCreateRequest.impact"},
		Fields:   "token name commandKey impact metadata deviceProfile{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("command-definition-disruptive"),
				"deviceProfileToken": s.tokens["profile"],
				"commandKey":         "apiprobe-wipe",
				"name":               "Wipe",
				"impact":             "DISRUPTIVE",
				"metadata":           meta("command-definition-disruptive"),
			}}
		},
	},

	// ---- device-management: devices --------------------------------------
	{
		// Depends on: device-profile (adopts it, un-fused).
		Name:     "device-type",
		Area:     "device-management",
		Mutation: "createDeviceType",
		Input:    "DeviceTypeCreateRequest!",
		Read:     "deviceTypesByToken",
		Fields:   "token name description imageUrl icon backgroundColor foregroundColor borderColor manufacturer model metadata profile{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("device-type"),
				"name":            "apiprobe type",
				"description":     "Adopts the apiprobe profile.",
				"profileToken":    s.tokens["profile"],
				"imageUrl":        "https://example.invalid/apiprobe.png",
				"icon":            "cpu",
				"backgroundColor": "#101828",
				"foregroundColor": "#ffffff",
				"borderColor":     "#475467",
				"manufacturer":    "apiprobe",
				"model":           "P-1",
				"metadata":        meta("device-type"),
			}}
		},
		Record: record("deviceType"),
	},
	{
		// Depends on: device-type.
		Name:     "device",
		Area:     "device-management",
		Mutation: "createDevice",
		Input:    "DeviceCreateRequest!",
		Read:     "devicesByToken",
		Fields:   "token externalId name description metadata deviceType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("device"),
				"externalId":      "apiprobe-ext-1",
				"name":            "apiprobe device",
				"description":     "One device, to prove the spine survived.",
				"deviceTypeToken": s.tokens["deviceType"],
				"metadata":        meta("device"),
			}}
		},
		Record: record("device"),
	},
	{
		// Depends on: device. An alarm suppression window over the probe's one device, so the
		// alarm_suppression_windows table has a row the drill watches across an upgrade. It is
		// NARROW (a DEVICE target, ONE_SHOT, one hour), the shape alarm:write alone may create.
		// Its interval is fixed far in the future, so the row is a declared window and never
		// silences a page a drill might rely on. Targets and alarm keys are stored as JSON
		// documents; selecting them asserts both survive the upgrade.
		//
		// A SKIPPABLE LEAF: a baseline that predates suppression windows does not declare the
		// request type, so the row is skipped there and runs on a newer one. It does not Record.
		Name:     "alarm-suppression-window",
		Area:     "device-management",
		Mutation: "createAlarmSuppressionWindow",
		Input:    "AlarmSuppressionWindowCreateRequest!",
		Read:     "alarmSuppressionWindowsByToken",
		Requires: []string{"AlarmSuppressionWindowCreateRequest.reason"},
		Fields:   "token name description reason kind startTime endTime alarmKeys bypassSeverity targets{type token} metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":          s.tok("alarm-suppression-window"),
				"name":           "apiprobe maintenance",
				"description":    "Pump service, declared ahead of time.",
				"reason":         "apiprobe: scheduled pump service",
				"kind":           "ONE_SHOT",
				"startTime":      "2099-01-01T00:00:00Z",
				"endTime":        "2099-01-01T01:00:00Z",
				"targets":        []any{map[string]any{"type": "DEVICE", "token": s.tokens["device"]}},
				"alarmKeys":      []any{"apiprobe-alarm"},
				"bypassSeverity": "CRITICAL",
				"metadata":       meta("alarm-suppression-window"),
			}}
		},
	},
	{
		// Depends on: device. A control hold on the probe's one device, so the two tables a
		// placement writes (control_claims and control_claim_heads) each hold a row the drill
		// watches across an upgrade: the placement writes the claim and the tenant's claim
		// generation in one transaction. control_claim_events is not written by a placement;
		// it is admission evidence, written asynchronously (flushed every 30s) when the device
		// effects that follow are observed against a tenant holding a claim, and the table sweep's
		// bounded re-ask waits for it. A hold records and refuses
		// nothing in this release, so holding the device stops none of the drill's later
		// writes. The probe's tenant administrator satisfies control:hold through its
		// wildcard role and signs in directly as a person, which is what a hold requires.
		//
		// The token is server-generated, so the read-back is the nullable single
		// controlClaim(token:), addressed by the token the create returned.
		//
		// acquiredAt, expiresAt and latestExpiry are not selected: all three are timestamps
		// the server stores at microsecond precision (see timestampFieldsThatRoundTrip), and
		// the expiry is computed from the clock when the seed runs. Six days ahead keeps it
		// inside the seven-day bound with room for clock skew and far beyond any drill, so
		// the expiry sweep never marks it while a drill is watching; the released* fields,
		// which that sweep would set, are not selected either.
		//
		// A SKIPPABLE LEAF: a baseline that predates holds does not declare placeControlHold,
		// so the row is skipped there. It does not Record.
		Name:     "control-hold",
		Area:     "device-management",
		Mutation: "placeControlHold",
		Input:    "ControlHoldPlaceRequest!",
		Read:     "controlClaim",
		Single:   true,
		Fields: "token enforced purpose class holderKind holder scope{kind deviceToken groupToken groupVersion} " +
			"points{kind key} reason acquiredGeneration createdBy",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"scope": map[string]any{"kind": "DEVICE", "token": s.tokens["device"]},
				// Already in the stored (sorted) order, so the create response and the row agree.
				"points": []any{
					map[string]any{"kind": "KEY", "key": "apiprobe-mode"},
					map[string]any{"kind": "KEY", "key": "apiprobe-setpoint"},
				},
				"reason":    "apiprobe: supervisor holds the setpoint during commissioning",
				"expiresAt": time.Now().UTC().Add(6 * 24 * time.Hour).Format(time.RFC3339),
			}}
		},
	},
	{
		// Depends on: device-type. The bulk path renders tokens from a template
		// rather than taking them, so this is the one entry whose tokens the
		// probe does not choose — which is exactly why every rendered device is
		// recorded separately instead of one standing in for the batch.
		Name:     "devices-bulk",
		Area:     "device-management",
		Mutation: "createDevices",
		Input:    "DeviceBulkCreateRequest!",
		Read:     "devicesByToken",
		Bulk:     true,
		Fields:   "token externalId name description metadata deviceType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"deviceTypeToken": s.tokens["deviceType"],
				"count":           3,
				"startIndex":      1,
				// {random} is refused in a token template precisely so a token
				// stays reproducible; the probe needs that property twice over,
				// since verify re-derives nothing and reads the receipt instead.
				"tokenTemplate":      "apiprobe-bulk-{n:03d}",
				"nameTemplate":       "apiprobe bulk {n}",
				"externalIdTemplate": "apiprobe-bulk-ext-{n}",
				"metadata":           meta("devices-bulk"),
			}}
		},
	},
	{
		// Depends on: device-type. A device created DISABLED, so the drill watches the
		// disabled-since column across an upgrade: a quarantine lost to an upgrade re-admits
		// the device's traffic with nothing to show for it but a healthy-looking device.
		//
		// Its own row, gated on the one field it sends, for the reason asset-type-schema
		// gives: the device row above keeps seeding against a baseline that has no
		// `enabled`, and this one appears from the release that can express it. A leaf —
		// nothing reads its token.
		//
		// disabledAt is NOT selected. The create response and the stored row disagree on
		// its precision for the reason timestampFieldsThatRoundTrip documents, so `enabled`
		// is the stored fact compared.
		Name:     "device-disabled",
		Area:     "device-management",
		Mutation: "createDevice",
		Input:    "DeviceCreateRequest!",
		Read:     "devicesByToken",
		Requires: []string{"DeviceCreateRequest.enabled"},
		Fields:   "token name enabled deviceType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("device-disabled"),
				"name":            "apiprobe disabled device",
				"deviceTypeToken": s.tokens["deviceType"],
				"enabled":         false,
			}}
		},
	},
	{
		// Depends on: device-type. A device carrying an identity alias, so the drill watches the
		// alias table across an upgrade: an alias lost to an upgrade leaves the device in place
		// and silently stops a network server from finding it, with nothing else to show for it.
		//
		// Its own row, gated on the one field it sends, like device-disabled above: the device
		// row keeps seeding against a baseline that has no `aliases`. The value is sent in
		// lower case on purpose, so the stored (upper-case) spelling is what is recorded and
		// compared. A leaf: nothing reads its token.
		Name:     "device-aliased",
		Area:     "device-management",
		Mutation: "createDevice",
		Input:    "DeviceCreateRequest!",
		Read:     "devicesByToken",
		Requires: []string{"DeviceCreateRequest.aliases"},
		Fields:   "token name aliases{scheme value} deviceType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("device-aliased"),
				"name":            "apiprobe aliased device",
				"deviceTypeToken": s.tokens["deviceType"],
				"aliases":         []any{map[string]any{"scheme": "lorawan.deveui", "value": "70b3d57ed0a91901"}},
			}}
		},
	},
	{
		// Depends on: device. One physical-unit swap, so the append-only replacement
		// journal has a row the drill can watch across an upgrade — a lifecycle record
		// nobody can re-derive is exactly the kind of row whose survival is worth
		// proving.
		//
		// 🔴 IT SITS BEFORE device-credential, AND THE ORDER IS LOAD-BEARING RATHER THAN
		// INCIDENTAL. Replacing a device DISABLES every enabled credential it holds. Put
		// this entry after device-credential and the swap flips that credential's
		// `enabled` from true to false — but its receipt was already written from its own
		// create response, which recorded true. Verify would then read false after a
		// perfectly healthy upgrade and report MISMATCH, the most alarming verdict this
		// drill has, on every run. Seeding first means the device holds nothing to
		// retire, so retiredCredentialTokens is the empty array and the credential
		// created next is left alone.
		//
		// The cost of that ordering is stated rather than hidden: this row exercises the
		// jsonb column EMPTY. Proving a populated one survives would need a second device
		// and a second credential seeded purely to be retired, which buys one array
		// element for two more entities in a table whose whole value is that a reader can
		// hold it in their head.
		//
		// occurredTime is not selected, for the reason timestampFieldsThatRoundTrip
		// documents: the create response prints nanoseconds and the row stores
		// microseconds, so comparing it reports a healthy instance as MISMATCH.
		// newCredentialToken IS selected — it is a server-minted uuid, but it is STORED,
		// so it is precisely the kind of value this drill exists to watch.
		//
		// 🔴 device{token} is NOT selected, and its reason is a THIRD kind — worth
		// reading, because it is the only one of the three that is about the drill's
		// own shape rather than about a field.
		//
		// It was selected, and it reported a difference that was REAL: the mutation
		// answered "" where the query answered the token, because replaceDevice built
		// its response record without the association the query Preloads, and the
		// non-null SDL field made the resolver substitute a zero-valued Device rather
		// than say so. That is fixed in device-management, where it belongs, and
		// TestReplaceDeviceAndDeviceReplacementsAgreeOnTheDevice pins the two doors
		// together at the only level that can compare them in one process.
		//
		// The field still cannot stay here, and NOT because the defect was hidden.
		// This drill writes its receipt from the BASELINE RELEASE's mutation response
		// and reads it back from the UPGRADED build's query. So any field whose
		// response representation is CORRECTED between those two releases reads as
		// CHANGED for exactly one cycle — the drill reporting a fix as data loss. That
		// is a property of comparing two doors across a release boundary, and it
		// applies to whatever gets corrected next, not just to this field.
		//
		// What makes dropping it cost nothing HERE is separate and specific: ReadVars
		// pins the read to device "apiprobe-device", and DeviceReplacements filters on
		// device_id via that token, so any row this query can return already has the
		// right device. Reading the token back could only ever echo the criterion. A
		// re-pointed device_id does not slip through — it returns NO row, which verify
		// reports as missing.
		//
		// 🔴 THAT ARGUMENT DOES NOT GENERALIZE, and device-credential immediately below
		// is the counter-example: it is read by the CREDENTIAL's own token, nothing in
		// its criteria mentions a device, and device{token} is the only thing there
		// proving the credential still hangs off the right one. It stays selected.
		Name:     "device-replacement",
		Area:     "device-management",
		Mutation: "replaceDevice",
		Input:    "DeviceReplaceRequest!",
		// replaceDevice returns a result envelope; the journal row is under
		// `replacement`. No Reject sibling: a refusal here is a hard error, not a
		// structured outcome the way a command rejection is.
		Wrap:      "replacement",
		Read:      "deviceReplacements",
		ReadInput: "DeviceReplacementSearchCriteria!",
		// Criteria that DO pin the row: one device, one replacement. Literals rather
		// than state, because verify runs in another process holding only the receipt.
		ReadVars: map[string]any{
			"pageNumber": 1, "pageSize": 10, "device": "apiprobe-device",
		},
		Fields: "actor reason unitIdentifier retiredCredentialTokens " +
			"newCredentialToken newCredentialType",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"deviceToken": s.tokens["device"],
				// No credentialType or credentialId: ACCESS_TOKEN is the default and the
				// only type the server can mint an id for, which is what makes this a
				// one-field request rather than one carrying material the probe invented.
				"reason":         "apiprobe replacement",
				"unitIdentifier": "apiprobe-unit-002",
			}}
		},
		// The journal row carries no token of its own — it is an event, addressed only
		// as part of one device's history — so the receipt keys on the device, as the
		// device-claim entry does for the same reason.
		TokenFrom: func(s *state) string { return s.tokens["device"] },
		// The probe's tenant does not enforce claims, so the build under test refuses this
		// request without a confirmation, a field the v1.18 baseline does not have. Written
		// against a baseline without it; skipped by name against the build under test and any
		// baseline that has it. Sending a confirmation would not help: a default install also
		// refuses until an operator turns claimReadinessCensus on.
		Withheld:      "replaceDevice needs a confirmation in a tenant that does not enforce claims, and the probe sends none",
		WithheldSince: "DeviceReplaceRequest.confirmation",
	},
	{
		// Depends on: device. credentialValue is NOT selected: it is write-only
		// and read back as null by design, so comparing it would assert the
		// platform's secret-hiding rather than the upgrade's data fidelity.
		Name:     "device-credential",
		Area:     "device-management",
		Mutation: "createDeviceCredential",
		Input:    "DeviceCredentialCreateRequest!",
		Read:     "deviceCredentialsByToken",
		Fields:   "token credentialType credentialId enabled expiresAt metadata device{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("device-credential"),
				"deviceToken":     s.tokens["device"],
				"credentialType":  "MQTT_BASIC",
				"credentialId":    "apiprobe-device",
				"credentialValue": "apiprobe-secret-0001",
				"enabled":         true,
				"metadata":        meta("device-credential"),
			}}
		},
	},
	{
		// Depends on: device-type. The provision secret is generated by the server and is in
		// the create response only (issuedSecret, beside the profile), so there is nothing to
		// exclude by hand: it is not selected and not compared.
		//
		// 🔴 THE INPUT AND THE RESULT BOTH CHANGED SHAPE, and a drill seeds a release that has
		// the OLD ones. Before this release createProvisioningProfile took a provisionSecret the
		// caller chose and returned the profile itself; now it takes none and returns
		// {profile, issuedSecret}. The result is handled like any envelope (Wrap, which
		// baseline.adapt drops for a release that returns the bare object). The input is
		// handled by BaselineInput below: a baseline whose input type still declares
		// provisionSecret is sent one, because it requires it.
		Name:       "provisioning-profile",
		Area:       "device-management",
		Mutation:   "createProvisioningProfile",
		Input:      "ProvisioningProfileCreateRequest!",
		Read:       "provisioningProfilesByToken",
		Wrap:       "profile",
		WrapMarker: "issuedSecret",
		Fields:     "token name description provisionKey strategy credentialType enabled expiresAt metadata deviceType{token}",
		BaselineInput: func(b *baseline, e entity, vars map[string]any) {
			if b.inputDeclares(e.Area, "ProvisioningProfileCreateRequest", "provisionSecret") {
				vars["req"].(map[string]any)["provisionSecret"] = "apiprobe-provision-secret"
			}
		},
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("provisioning-profile"),
				"name":        "apiprobe provisioning",
				"description": "Self-registration profile; never exercised by the probe.",
				// Derived from the tenant. The key is unique per tenant on this release, but
				// it was a GLOBAL constraint on the releases a drill upgrades from, where two
				// probe tenants in one instance would collide on a duplicate-key error that
				// names an index rather than the tenancy behind it.
				"provisionKey":    "apiprobe-key-" + s.tenant,
				"strategy":        "ALLOW_NEW",
				"deviceTypeToken": s.tokens["deviceType"],
				// 🔑 The MINTABLE credential types are a strict subset of the
				// valid ones: provisioning can only mint ACCESS_TOKEN, because
				// its id IS the bearer token and there is nothing else to hand
				// back. MQTT_BASIC is a perfectly good credential type — it is
				// what the device-credential entity above declares — and it is
				// still refused here.
				"credentialType": "ACCESS_TOKEN",
				"enabled":        true,
				"metadata":       meta("provisioning-profile"),
			}}
		},
	},
	{
		// Depends on: device-type. The bearer token is generated by the server and is in the
		// create response only (issuedToken, beside the integration), so there is nothing to
		// exclude by hand: it is not selected and not compared. Absent from a release that
		// predates integrations, which the baseline adapter skips like any entity the old
		// schema does not declare.
		Name:       "integration",
		Area:       "device-management",
		Mutation:   "createIntegration",
		Input:      "IntegrationCreateRequest!",
		Read:       "integration",
		Single:     true,
		Wrap:       "integration",
		WrapMarker: "issuedToken",
		Fields:     "token name description type enabled identity linkMetrics metadata deviceTypes{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":            s.tok("integration"),
				"name":             "apiprobe integration",
				"description":      "Inbound integration; never exercised by the probe.",
				"type":             "CHIRPSTACK_V4",
				"enabled":          true,
				"deviceTypeTokens": []string{s.tokens["deviceType"]},
				"identity":         "DEV_EUI",
				"linkMetrics":      true,
				"metadata":         meta("integration"),
			}}
		},
	},
	{
		// A tenant trust anchor: one CA certificate. The certificate is a FIXED literal (a
		// self-signed P-256 CA valid for a century, whose key was discarded), because every value
		// the seed writes must be reproducible by the verify process, which holds only the
		// receipt. Nothing is ever issued under it. Absent from a release that predates device
		// certificates, which the baseline adapter skips like any entity the old schema does not
		// declare. The (tenant, fingerprint) index is per tenant, so the same literal can be
		// seeded for every probe tenant.
		Name:     "device-trust-anchor",
		Area:     "device-management",
		Mutation: "createDeviceTrustAnchor",
		Input:    "DeviceTrustAnchorCreateRequest!",
		Read:     "deviceTrustAnchorsByToken",
		Fields:   "token name description enabled metadata subject certificatePem",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":          s.tok("device-trust-anchor"),
				"name":           "apiprobe trust anchor",
				"description":    "A CA certificate no device is issued under; never exercised by the probe.",
				"certificatePem": probeTrustAnchorPEM,
				"enabled":        true,
				"metadata":       meta("device-trust-anchor"),
			}}
		},
	},

	// ---- device-management: the entity families --------------------------
	{
		// A STATIC group: activeVersion and versions belong to a dynamic group's
		// publish history, and a static one is never versioned. `versions` is a
		// relation and is not selected; activeVersion is, so it must stay null.
		Name:     "entity-group",
		Area:     "device-management",
		Mutation: "createEntityGroup",
		Input:    "EntityGroupCreateRequest!",
		Read:     "entityGroupsByToken",
		Fields: "token name description imageUrl icon backgroundColor foregroundColor borderColor " +
			"metadata memberType membershipMode selector activeVersion",
		// A campaign targets this group, so its token is recorded for that row.
		Record: record("entity-group"),
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("entity-group"),
				"memberType":      "device",
				"membershipMode":  "static",
				"name":            "apiprobe group",
				"description":     "A static device group; membership is explicit, so nothing evaluates.",
				"imageUrl":        "https://example.invalid/group.png",
				"icon":            "layers",
				"backgroundColor": "#101828",
				"foregroundColor": "#ffffff",
				"borderColor":     "#475467",
				"metadata":        meta("entity-group"),
			}}
		},
	},
	{
		// Depends on: nothing, and it comes FIRST of this block deliberately — the facet
		// it declares and the attribute below are what the dynamic group's selector reads,
		// and a group created before them would be evaluated against a vocabulary that
		// does not exist yet.
		//
		// 🔴 READ BACK BY CRITERIA THAT CANNOT PIN IT. FacetKeySearchCriteria carries
		// memberType and no key, and the platform declares SYSTEM facets alongside the
		// tenant's — so the read matches on `key` rather than taking results[0], which
		// would compare this row against whichever one the server ordered first.
		Name:      "facet-key",
		Area:      "device-management",
		Mutation:  "setFacetKey",
		Input:     "FacetKeySetRequest",
		Read:      "facetKeys",
		ReadInput: "FacetKeySearchCriteria!",
		ReadVars:  map[string]any{"pageNumber": 1, "pageSize": 200, "memberType": "device"},
		MatchBy:   "key",
		Fields:    "memberType key valueType source",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"memberType": "device",
				"key":        probeFacetKey,
				"valueType":  probeValueType,
				"values":     []any{probeFacetValue},
				"label":      "apiprobe facet",
			}}
		},
		TokenFrom: func(s *state) string { return "device/" + probeFacetKey },
	},
	{
		// Depends on: device, facet-key. Gives the seeded device the value the dynamic
		// group's selector matches, which is what materialises a membership row.
		//
		// These criteria DO pin the row — entityType, entity, scope and attrKeys are the
		// natural key — so no MatchBy is needed, and more than one row coming back is
		// reported as a SHAPE change rather than quietly resolved.
		Name:      "entity-attribute",
		Area:      "device-management",
		Mutation:  "setEntityAttribute",
		Input:     "EntityAttributeSetRequest!",
		Read:      "entityAttributes",
		ReadInput: "EntityAttributeSearchCriteria!",
		ReadVars: map[string]any{
			"pageNumber": 1, "pageSize": 10,
			"entityType": "device", "entity": "apiprobe-device",
			"scope": probeAttrScope, "attrKeys": []any{probeFacetKey},
		},
		Fields: "entityType scope attrKey valueType value",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"entityType": "device",
				"entity":     s.tokens["device"],
				"scope":      probeAttrScope,
				"attrKey":    probeFacetKey,
				"valueType":  probeValueType,
				"value":      probeFacetValue,
			}}
		},
		TokenFrom: func(s *state) string {
			return "device/" + s.tokens["device"] + "/" + probeAttrScope + "/" + probeFacetKey
		},
	},
	{
		// 🔴 A SECOND GROUP, AND THE TABLE NEEDS BOTH. static and dynamic are two
		// different membership mechanisms, not two settings: a static group's members
		// are explicit and it is never versioned, while a dynamic one freezes a
		// lowerable-CEL selector at publish and materialises its members from it. The
		// entry above covers the first; covering only one of them covered neither path,
		// and the dynamic side is what writes entity_group_versions,
		// entity_group_facet_refs and entity_group_memberships.
		//
		// The selector is the platform's own lowerable shape, `attr["k"] == "v"`, and it
		// names the facet the facet-key entry declares and the value the entity-attribute
		// entry sets on the seeded device — which is what makes the membership real
		// rather than an empty match.
		//
		// activeVersion is NOT selected: this group IS published, which moves it.
		Name:     "entity-group-dynamic",
		Area:     "device-management",
		Mutation: "createEntityGroup",
		Input:    "EntityGroupCreateRequest!",
		Read:     "entityGroupsByToken",
		Fields: "token name description imageUrl icon backgroundColor foregroundColor borderColor " +
			"metadata memberType membershipMode selector",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":           s.tok("entity-group-dynamic"),
				"memberType":      "device",
				"membershipMode":  "dynamic",
				"selector":        probeSelector,
				"name":            "apiprobe dynamic group",
				"description":     "A dynamic device group; membership is evaluated from the frozen selector.",
				"imageUrl":        "https://example.invalid/dynamic-group.png",
				"icon":            "filter",
				"backgroundColor": "#101828",
				"foregroundColor": "#ffffff",
				"borderColor":     "#475467",
				"metadata":        meta("entity-group-dynamic"),
			}}
		},
	},
	{
		// Depends on: device. An OPEN claim — initiated and never redeemed, because
		// redeeming it (claimDevice) creates a relationship and closes the claim, and the
		// row this covers is the claim itself.
		//
		// Read back through deviceClaim(deviceToken:), a nullable SINGLE keyed by an
		// argument that is not called `token` — the one place ReadArg is needed.
		//
		// expiresAt and claimedTime are not selected: both are server-generated
		// timestamps, and a timestamp cannot be compared across a create response and a
		// read-back (see timestampFieldsThatRoundTrip).
		Name:     "device-claim",
		Area:     "device-management",
		Mutation: "initiateDeviceClaim",
		Input:    "DeviceClaimInitiateRequest!",
		Read:     "deviceClaim",
		Single:   true,
		ReadArg:  "deviceToken",
		Fields:   "status device{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"deviceToken": s.tokens["device"],
				// Write-only: the secret is what a device presents to REDEEM the claim,
				// and DeviceClaim does not return it, so there is nothing to exclude from
				// the selection by hand.
				"claimSecret": "apiprobe-claim-secret",
			}}
		},
		TokenFrom: func(s *state) string { return s.tokens["device"] },
	},
	{
		Name:     "asset-type",
		Area:     "device-management",
		Mutation: "createAssetType",
		Input:    "AssetTypeCreateRequest!",
		Read:     "assetTypesByToken",
		Fields:   "token name description imageUrl icon backgroundColor foregroundColor borderColor metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": brandedType(s.tok("asset-type"), "apiprobe asset type",
				"Parent of the probe asset.", meta("asset-type"))}
		},
		Record: record("assetType"),
	},
	{
		// Depends on: nothing. A SECOND asset type, carrying a draft property contract —
		// the thing publishAssetType freezes and every asset property is checked against.
		//
		// 🔴 IT IS ITS OWN ROW RATHER THAN A FIELD ON THE ONE ABOVE, and that is the
		// whole point of Requires. `supports` matches mutation, read and input by NAME
		// only, deliberately: field-checking a shared row would trade one new field for
		// the silent loss of every other field on it. So the schema-bearing create is
		// SPLIT OUT, where skipping it costs exactly itself. The row above keeps seeding
		// against every baseline; this one appears from the release that can express it.
		//
		// It deliberately does NOT Record. A recorded row cannot be skipped at all (plan
		// refuses it, because dependents would send an empty token), and the two rows
		// that reference this one derive its token with state.tok instead — a pure
		// function of the name, so it is the same string whether or not this row ran.
		//
		// activeVersion is NOT in the selection, for the same reason the profile's is
		// not: the publish phase advances it AFTER this row is recorded, so comparing it
		// at verify would report a healthy run as MISMATCH.
		Name:     "asset-type-schema",
		Area:     "device-management",
		Mutation: "createAssetType",
		Input:    "AssetTypeCreateRequest!",
		Read:     "assetTypesByToken",
		Requires: []string{"AssetTypeCreateRequest.propertySchema"},
		Fields: "token name description imageUrl icon backgroundColor foregroundColor borderColor " +
			"metadata propertySchema",
		Vars: func(s *state) map[string]any {
			req := brandedType(s.tok("asset-type-schema"), "apiprobe asset type with a contract",
				"Declares what its assets carry.", meta("asset-type-schema"))
			req["propertySchema"] = probeAssetPropertySchema
			return map[string]any{"req": req}
		},
	},
	{
		// Depends on: asset-type.
		Name:     "asset",
		Area:     "device-management",
		Mutation: "createAsset",
		Input:    "AssetCreateRequest!",
		Read:     "assetsByToken",
		Fields:   "token name description metadata assetType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":          s.tok("asset"),
				"name":           "apiprobe asset",
				"description":    "Child of the probe asset type.",
				"assetTypeToken": s.tokens["assetType"],
				"metadata":       meta("asset"),
			}}
		},
	},
	{
		Name:     "customer-type",
		Area:     "device-management",
		Mutation: "createCustomerType",
		Input:    "CustomerTypeCreateRequest!",
		Read:     "customerTypesByToken",
		Fields:   "token name description imageUrl icon backgroundColor foregroundColor borderColor metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": brandedType(s.tok("customer-type"), "apiprobe customer type",
				"Parent of the probe customer.", meta("customer-type"))}
		},
		Record: record("customerType"),
	},
	{
		// Depends on: customer-type.
		Name:     "customer",
		Area:     "device-management",
		Mutation: "createCustomer",
		Input:    "CustomerCreateRequest!",
		Read:     "customersByToken",
		Fields:   "token name description metadata customerType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":             s.tok("customer"),
				"name":              "apiprobe customer",
				"description":       "Child of the probe customer type.",
				"customerTypeToken": s.tokens["customerType"],
				"metadata":          meta("customer"),
			}}
		},
	},
	{
		Name:     "area-type",
		Area:     "device-management",
		Mutation: "createAreaType",
		Input:    "AreaTypeCreateRequest!",
		Read:     "areaTypesByToken",
		Fields:   "token name description imageUrl icon backgroundColor foregroundColor borderColor metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": brandedType(s.tok("area-type"), "apiprobe area type",
				"Parent of the probe area.", meta("area-type"))}
		},
		Record: record("areaType"),
	},
	{
		// Depends on: area-type.
		Name:     "area",
		Area:     "device-management",
		Mutation: "createArea",
		Input:    "AreaCreateRequest!",
		Read:     "areasByToken",
		Fields:   "token name description metadata areaType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":         s.tok("area"),
				"name":          "apiprobe area",
				"description":   "Child of the probe area type.",
				"areaTypeToken": s.tokens["areaType"],
				"metadata":      meta("area"),
			}}
		},
		Record: record("area"),
	},

	// ---- device-management: the typed relationship graph -----------------
	{
		Name:     "relationship-type",
		Area:     "device-management",
		Mutation: "createEntityRelationshipType",
		Input:    "EntityRelationshipTypeCreateRequest!",
		Read:     "entityRelationshipTypesByToken",
		Fields:   "token name description metadata tracked",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("relationship-type"),
				"name":        "apiprobe located-in",
				"description": "The edge kind the probe's two relationships use.",
				"tracked":     false,
				"metadata":    meta("relationship-type"),
			}}
		},
		Record: record("relationshipType"),
	},
	{
		// Depends on: relationship-type, device, area. Selecting source, target
		// and relationshipType by token is the point of this entry: an upgrade
		// that re-keyed the graph would leave the ROW intact and the EDGE wrong,
		// and only the endpoints show that.
		Name:     "entity-relationship",
		Area:     "device-management",
		Mutation: "createEntityRelationship",
		Input:    "EntityRelationshipCreateRequest!",
		Read:     "entityRelationshipsByToken",
		Fields:   "token sourceType targetType metadata source{token} target{token} relationshipType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": probeEdge(s, "entity-relationship")}
		},
	},
	{
		// Depends on: the same three. The bulk form takes `requests`, a LIST, and
		// is the only entry whose argument is not named `request`.
		Name:     "entity-relationships-bulk",
		Area:     "device-management",
		Mutation: "createEntityRelationships",
		Input:    "[EntityRelationshipCreateRequest!]!",
		Arg:      "requests",
		Read:     "entityRelationshipsByToken",
		Bulk:     true,
		Fields:   "token sourceType targetType metadata source{token} target{token} relationshipType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": []any{probeEdge(s, "entity-relationships-bulk")}}
		},
	},
	{
		// Depends on: entity-group (the STATIC one), device. The probe's device made a
		// member of the static group through the reserved "member" type. A static group's
		// membership is these edges, and adding one is what writes
		// static_membership_generations, the head a later reversal compares against. The
		// group's campaign is created disabled, so a member gives it nothing to run.
		Name:     "entity-group-member",
		Area:     "device-management",
		Mutation: "createEntityRelationship",
		Input:    "EntityRelationshipCreateRequest!",
		Read:     "entityRelationshipsByToken",
		Fields:   "token sourceType targetType metadata source{token} target{token} relationshipType{token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":            s.tok("entity-group-member"),
				"sourceType":       "group",
				"source":           s.tokens["entity-group"],
				"targetType":       "device",
				"target":           s.tokens["device"],
				"relationshipType": "member",
				"metadata":         meta("entity-group-member"),
			}}
		},
	},
	{
		// Depends on: entity-group (the STATIC one) and entity-group-member, which gives it
		// the one device a snapshot of it then holds. A fleet target snapshot is that group's
		// devices frozen with their identity; the create walks the group and returns only
		// when the whole set is stored, so there is no After step to settle.
		//
		// 🔑 createdAt and expiresAt are not selected: a timestamp cannot be compared across
		// a create response and a read-back (see timestampFieldsThatRoundTrip). What must
		// not change across an upgrade is which group it froze, how many devices it holds
		// and that it is complete.
		//
		// ⚠️ A SNAPSHOT EXPIRES A DAY AFTER IT IS CREATED, BY DESIGN. A receipt verified
		// more than 24 hours after its seed reads this row as missing, and that is the
		// snapshot expiring, not the upgrade losing it. Every drill this tool runs verifies
		// within hours of seeding; one that does not must re-seed first.
		Name:     "fleet-target-snapshot",
		Area:     "device-management",
		Mutation: "createFleetTargetSnapshot",
		Input:    "FleetTargetSnapshotRequest!",
		Read:     "fleetTargetSnapshot",
		Single:   true,
		Fields:   "token groupToken groupVersion deviceCount complete",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":      s.tok("fleet-target-snapshot"),
				"groupToken": s.tokens["entity-group"],
			}}
		},
	},

	// ---- command-delivery -------------------------------------------------
	{
		// Depends on: device (and, for a published profile, command-definition —
		// though an unpublished profile leaves the device's vocabulary OPEN, so
		// the enqueue is accepted either way).
		//
		// 🔑 status, queuedTime, sentTime and respondedTime are deliberately NOT
		// selected. A command is an OPERATIONAL record whose state advances by
		// design — it may be held for an absent device, then delivered — so
		// comparing it verbatim across an upgrade would report ordinary delivery
		// as data corruption. What must not change is what the caller ASKED FOR.
		Name:     "command",
		Area:     "command-delivery",
		Mutation: "createCommand",
		Input:    "CommandCreateRequest!",
		Read:     "commandsByToken",
		Wrap:     "command",
		Reject:   "rejection{code reason}",
		Fields:   "token deviceToken name payload metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("command"),
				"deviceToken": s.tokens["device"],
				"name":        probeCommandKey,
				"payload":     `{"delaySeconds":5}`,
				"metadata":    meta("command"),
			}}
		},
	},
	{
		// Depends on: device. resolved and accepted are STORED facts about the
		// moment the batch fired rather than live counts, which is what makes
		// them safe to compare; cancelledAt and cancelledCount stay null because
		// nothing cancels a drill batch.
		Name:     "command-batch",
		Area:     "command-delivery",
		Mutation: "createCommandBatch",
		Input:    "CommandBatchCreateRequest!",
		Read:     "commandBatchesByToken",
		Wrap:     "batch",
		Reject:   "rejection{code reason}",
		Fields: "token name payload targetKind groupToken groupVersion allowPartial " +
			"resolved accepted cancelledAt cancelledCount metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":        s.tok("command-batch"),
				"name":         probeCommandKey,
				"payload":      `{"delaySeconds":10}`,
				"deviceTokens": []any{s.tokens["device"]},
				"allowPartial": true,
				"metadata":     meta("command-batch"),
			}}
		},
	},
	{
		// Depends on: entity-group (a campaign targets one).
		//
		// 🔑 CREATED SWITCHED OFF. An enabled campaign plans cycles and fires commands at the
		// group's devices; a drill row must be an inert stored record, so enabled is false and
		// the trigger is a once-a-day CRON nothing here waits for. What must survive an upgrade
		// is the stored definition: trigger, steps, target and bounds. plannedThrough and
		// lastError are operational and not selected.
		Name:     "campaign",
		Area:     "command-delivery",
		Mutation: "createCampaign",
		Input:    "CampaignCreateRequest!",
		Read:     "campaign",
		Single:   true,
		Wrap:     "campaign",
		Reject:   "rejection{code reason}",
		Fields: "token name enabled trigger targetKind groupToken maxLatenessSeconds expiresInSeconds " +
			"steps{type name payload delaySeconds}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("campaign"),
				"name":               "apiprobe campaign",
				"trigger":            `{"kind":"CRON","zone":"Europe/Berlin","cron":"30 3 * * *"}`,
				"steps":              []any{map[string]any{"type": "COMMAND", "name": probeCommandKey, "payload": `{"delaySeconds":15}`, "delaySeconds": 60}},
				"groupToken":         s.tokens["entity-group"],
				"maxLatenessSeconds": 600,
				"expiresInSeconds":   1800,
				"enabled":            false,
			}}
		},
	},

	// ---- dashboard-management ---------------------------------------------
	{
		// 🔴 Read back through dashboard(token:) — a NULLABLE SINGLE object, not
		// the *sByToken list every device-management entity uses.
		Name:     "dashboard",
		Area:     "dashboard-management",
		Mutation: "createDashboard",
		Input:    "DashboardCreateRequest!",
		Read:     "dashboard",
		Single:   true,
		Fields:   "token name description definition",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("dashboard"),
				"name":        "apiprobe dashboard",
				"description": "The definition is stored opaquely, so this asserts the blob, not its meaning.",
				"definition":  `{"version":1,"layout":{"columns":12},"widgets":[]}`,
			}}
		},
	},

	{
		// Depends on: dashboard. The read's criteria are a literal (see ReadVars), so the
		// dashboard goes by its literal token there. The note names no device, so the row stands
		// on its dashboard alone.
		//
		// canEdit and canDelete are the caller's, not the row's, so they are not selected.
		// A release from before notes skips the row by its mutation's name; it is a leaf.
		Name:      "dashboard-note",
		Area:      "dashboard-management",
		Mutation:  "createDashboardNote",
		Input:     "DashboardNoteCreateRequest!",
		Read:      "dashboardNotes",
		ReadInput: "DashboardNoteSearchCriteria!",
		ReadVars:  map[string]any{"pageNumber": 1, "pageSize": 10, "dashboardToken": "apiprobe-dashboard"},
		MatchBy:   "id",
		TokenFrom: func(s *state) string { return s.tok("dashboard-note") },
		Fields:    "id text startsAt endsAt deviceToken author",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"dashboardToken": s.tok("dashboard"),
				"startsAt":       "2027-01-01T00:00:00Z",
				"endsAt":         "2027-01-01T01:00:00Z",
				"text":           "apiprobe note",
			}}
		},
	},

	// ---- outbound-connectors ----------------------------------------------
	{
		// 🔴 Also a nullable single read. The config is validated per type at
		// write for a shipped generator, so an mqtt config must carry a non-empty
		// urls list and a topic — an invalid one is refused, not stored.
		Name:     "connector",
		Area:     "outbound-connectors",
		Mutation: "createConnector",
		Input:    "ConnectorCreateRequest!",
		Read:     "connector",
		Single:   true,
		// hasSecret rather than the secret: the credential is sealed in the
		// secret store and never returned, and whether one EXISTS is the part an
		// upgrade could lose.
		Fields: "token name description type config hasSecret",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("connector"),
				"name":        "apiprobe connector",
				"description": "Never dispatched; the probe asserts the record, not a delivery.",
				"type":        "mqtt",
				"config":      `{"urls":["tcp://localhost:1883"],"topic":"apiprobe"}`,
				"secret":      "apiprobe-connector-secret",
			}}
		},
	},

	// ---- automation ----------------------------------------------------------
	{
		// A DRAFT intent and nothing more: createIntent parses and stores the spec without
		// calling device-management, so the row writes intents and its CREATE event in
		// intent_events. Publishing is left out on purpose (publishesNotCovered says why).
		//
		// 🔴 READ BACK THROUGH intents(criteria:), NOT intent(token:), for service-account's
		// reason: the by-token read answers a missing intent with a NOT_FOUND ERROR, which
		// readRow would report as a schema that moved rather than a row that is gone.
		//
		// Only stored fields are selected. draftSpec is the canonical form the server wrote,
		// draftDigest its digest; epoch moves only on a lifecycle write, which the probe
		// never makes. The timestamps and stateChanged* are left out like everywhere else.
		//
		// A SKIPPABLE LEAF: a baseline from before the automation area served intents does
		// not declare the request type, so the row is skipped there. It does not Record.
		Name:      "intent",
		Area:      "automation",
		Mutation:  "createIntent",
		Input:     "IntentCreateRequest!",
		Read:      "intents",
		ReadInput: "IntentSearchCriteria!",
		ReadVars:  map[string]any{"pageNumber": 1, "pageSize": 100, "lifecycle": "DRAFT"},
		MatchBy:   "token",
		Requires:  []string{"IntentCreateRequest.spec"},
		Fields:    "token name description owner lifecycle epoch draftSpec draftDigest publishedVersion",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("intent"),
				"name":        "apiprobe intent",
				"description": "A draft that is never published, so it never reaches a device.",
				"spec":        probeIntentSpec,
			}}
		},
	},

	// ---- update-management -------------------------------------------------
	{
		// Depends on: device-profile (the artifact declares which profiles it may be
		// assigned to, and the service refuses a token device-management does not know).
		//
		// 🔴 Also a nullable single read. The row is the DECLARATION only: no bytes are
		// uploaded, because the content endpoint is an HTTP PUT this table cannot drive
		// and the claim here is that the catalogue row survives an upgrade. state is
		// therefore UPLOADING, and stays so, which makes it comparable across the seed
		// and the verify. sizeBytes and digest are the fields an upgrade must not
		// re-render: the digest is stored as text for exactly that reason.
		Name:     "artifact",
		Area:     "update-management",
		Mutation: "createArtifact",
		Input:    "ArtifactCreateRequest!",
		Read:     "artifact",
		Single:   true,
		Fields:   "token kind name version component sizeBytes digest mediaType compatibleProfiles trustStatus state",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":              s.tok("artifact"),
				"kind":               "FIRMWARE",
				"name":               "apiprobe artifact",
				"version":            "1.0.0",
				"component":          "firmware",
				"sizeBytes":          "1024",
				"digest":             "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"mediaType":          "application/octet-stream",
				"compatibleProfiles": []string{s.tokens["profile"]},
			}}
		},
	},

	// ---- notification-management -------------------------------------------
	{
		Name:     "notification-channel",
		Area:     "notification-management",
		Mutation: "createNotificationChannel",
		Input:    "NotificationChannelCreateRequest!",
		Read:     "notificationChannelsByToken",
		Fields:   "token name description channelType config hasSecret enabled metadata",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("notification-channel"),
				"name":        "apiprobe webhook",
				"description": "Points at an unroutable host; the probe never delivers through it.",
				"channelType": "webhook",
				"config":      `{"url":"https://example.invalid/hook","method":"POST","auth":"bearer"}`,
				"secret":      "apiprobe-channel-secret",
				"enabled":     true,
				"metadata":    meta("notification-channel"),
			}}
		},
		Record: record("channel"),
	},
	{
		// Depends on: notification-channel.
		//
		// ⚠️ deviceTypeToken is left UNSET on purpose. A non-empty value is
		// refused at write today, because the dispatcher skips a device-type
		// scoped policy rather than applying it tenant-wide — so setting it would
		// turn this row into a REFUSED seed, not extra coverage.
		//
		// The severity is uppercase because a rule matches the ALARM's tier by
		// exact string. A lowercase one writes, reads back byte-for-byte, and
		// never delivers — precisely the kind of defect a read-back comparison
		// cannot see, so it is worth not planting one here.
		Name:     "notification-policy",
		Area:     "notification-management",
		Mutation: "createNotificationPolicy",
		Input:    "NotificationPolicyCreateRequest!",
		Read:     "notificationPoliciesByToken",
		Fields: "token name description deviceTypeToken throttleSeconds escalateAfterSeconds " +
			"maxEscalations enabled metadata rules{severity recipients channel{token}}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":                s.tok("notification-policy"),
				"name":                 "apiprobe policy",
				"description":          "One rule, one channel; asserts the rule set survives with it.",
				"throttleSeconds":      300,
				"escalateAfterSeconds": 900,
				"maxEscalations":       2,
				"enabled":              true,
				"rules": []any{map[string]any{
					"severity":     "CRITICAL",
					"channelToken": s.tokens["channel"],
					"recipients":   `["ops@example.invalid"]`,
				}},
				"metadata": meta("notification-policy"),
			}}
		},
	},

	// ---- user-management: the tenant's own roles and members ----------------
	{
		// A role the TENANT defines for itself, so iam_roles holds a row owned by the probe
		// tenant (tenant_id set) beside the operator's catalogue (tenant_id NULL). Losing
		// it in an upgrade would not look like loss: every member holding it would simply
		// stop being able to do what it granted.
		//
		// 🔴 READ BACK THROUGH tenantRoles, WHICH TAKES NO ARGUMENT: it answers the
		// instance roles and the tenant's own in one list, so the row is picked out by its
		// token (MatchBy) rather than by results[0], which would be the instance's
		// tenant-admin role on a healthy instance. owner is selected, so a role that came
		// back as the INSTANCE's — its tenant column lost — is a MISMATCH, not a pass.
		//
		// A leaf: nothing records its token. member-invitation names it with state.tok and
		// carries the same Requires, so a release without tenant roles skips both together.
		Name:     "tenant-role",
		Area:     "user-management",
		Mutation: "createTenantRole",
		Input:    "TenantRoleCreateRequest!",
		Read:     "tenantRoles",
		ReadAll:  true,
		MatchBy:  "token",
		Requires: probeTenantRoleGroup,
		Fields:   "token name description authorities owner",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("tenant-role"),
				"name":        "apiprobe viewer",
				"description": "A tenant-defined role; held by the probe's invited member.",
				// Sorted, so the stored array reads back in the order it was sent.
				"authorities": []any{"device:read", "event:read"},
			}}
		},
	},
	{
		// Depends on: tenant-role, customer. An invited member who has not accepted, which
		// is what writes iam_invitations (the open invitation), a membership LIMITED to the
		// probe customer (the membership's scope), and that membership's grant of the
		// tenant's own role — three things an upgrade could drop independently, and the
		// selection below shows each: invitationPending is derived from the invitation row,
		// scope from the membership, roles from the grant and the role it names.
		//
		// 🔴 THE INVITATION CODE IS NOT SELECTED, AND MUST NEVER BE. It is a bearer secret
		// shown once; Wrap unwraps `member` and leaves invitationCode out of the document
		// entirely, so it is neither recorded on the receipt nor printed. The row survives
		// as a hash of it, which is all verify needs: an invitation row lost to an upgrade
		// turns invitationPending false.
		//
		// 🔴 READ BACK THROUGH members(criteria:), NOT member(email:). member answers a
		// missing email with a NOT_FOUND ERROR, which readRow would report as a schema that
		// moved (exitShape) instead of a row that is gone (exitMissing). The criteria are
		// a literal, so the email is too — the same address in every probe tenant, which an
		// identity is allowed to be (one person, a membership per tenant).
		Name:     "member-invitation",
		Area:     "user-management",
		Mutation: "inviteMember",
		Input:    "InviteMemberRequest!",
		// MemberInvitation carries no rejection: a refusal is a GraphQL error.
		Wrap:      "member",
		Read:      "members",
		ReadInput: "MemberSearchCriteria!",
		ReadVars:  map[string]any{"pageNumber": 1, "pageSize": 10, "emailPrefix": probeInviteeEmail},
		Requires:  probeTenantRoleGroup,
		Fields: "email enabled invitationPending managedByIdentityProvider " +
			"roles{token name description authorities owner} scope{kind token}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"email":      probeInviteeEmail,
				"roleTokens": []any{s.tok("tenant-role")},
				"scope":      []any{map[string]any{"kind": "CUSTOMER", "token": s.tok("customer")}},
			}}
		},
		TokenFrom: func(s *state) string { return probeInviteeEmail },
	},
	{
		// Depends on: tenant-role, customer. A tenant's service account, which writes
		// iam_service_accounts (scope included: it is limited to the probe customer), its
		// grant of the tenant's own role (iam_service_account_roles) and its first secret
		// (iam_service_account_secrets) — three tables an upgrade could drop independently.
		// roles and scope are selected; secrets are selected by hint and expiry only, which
		// are stored, never by lastUsedAt or active, which move without data loss.
		//
		// 🔴 THE CLIENT SECRET IS NOT SELECTED, AND MUST NEVER BE. It is shown once, in the
		// create answer; Wrap unwraps `serviceAccount` and leaves clientSecret out of the
		// document entirely, so it is neither recorded on the receipt nor printed.
		//
		// 🔴 READ BACK THROUGH serviceAccounts(criteria:), NOT serviceAccount(token:), for
		// member-invitation's reason: the by-token read answers a missing account with a
		// NOT_FOUND ERROR, which readRow would report as a schema that moved rather than a
		// row that is gone. The by-token door is still swept (sweepTokenArgs).
		Name:      "service-account",
		Area:      "user-management",
		Mutation:  "createServiceAccount",
		Input:     "ServiceAccountCreateRequest!",
		Wrap:      "serviceAccount",
		Read:      "serviceAccounts",
		ReadInput: "ServiceAccountSearchCriteria!",
		ReadVars:  map[string]any{"pageNumber": 1, "pageSize": 100},
		MatchBy:   "token",
		Requires:  probeTenantRoleGroup,
		Fields: "token name description clientId enabled createdBy " +
			"roles{token name description authorities owner} scope{kind token} secrets{hint expiresAt}",
		Vars: func(s *state) map[string]any {
			return map[string]any{"req": map[string]any{
				"token":       s.tok("service-account"),
				"name":        "apiprobe integration",
				"description": "A tenant service account; holds the probe's tenant role, limited to its customer.",
				"roleTokens":  []any{s.tok("tenant-role")},
				"scope":       []any{map[string]any{"kind": "CUSTOMER", "token": s.tok("customer")}},
			}}
		},
	},
}

// probeIntentSpec is the probe's draft intent spec, a fixed literal so the canonical form the
// server stores is the same on every run. It names a group the probe never creates, which a
// draft may: the target is checked only at publish, and the probe does not publish it.
const probeIntentSpec = `{"target":{"groupToken":"apiprobe-intent-group","groupVersion":1},` +
	`"point":{"configKey":"apiprobe-intent-key"},"value":{"valueType":"LONG","value":"40"},` +
	`"class":"SCHEDULE","ceiling":{"maxDevices":10},"reconcile":{"minIntervalSeconds":60,` +
	`"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`

// probeAgentPolicy is the agent policy the probe publishes: actuation disabled and every alarm
// action refused, which is a tightening and so needs no second factor. A fixed literal, so the
// stored canonical document is a constant verify can compare.
const probeAgentPolicy = `{"actuation":"disabled","tools":{"alarms":{"ack":"refuse","clear":"refuse"}}}`

// publishProbeAgentPolicy publishes the probe's draft agent policy, which writes the version row.
func publishProbeAgentPolicy(ctx context.Context, c *connection, sess *userclient.TenantSession, _ *state) error {
	var out struct {
		PublishAgentPolicy struct {
			Published *struct {
				Version int `json:"version"`
			} `json:"published"`
		} `json:"publishAgentPolicy"`
	}
	if err := sess.Query(ctx, c.areaURL("user-management"), `mutation{publishAgentPolicy{published{version}}}`,
		map[string]any{}, &out); err != nil {
		return fmt.Errorf("publish the probe agent policy: %w", err)
	}
	if out.PublishAgentPolicy.Published == nil || out.PublishAgentPolicy.Published.Version < 1 {
		return fmt.Errorf("the probe agent policy published no version")
	}
	return nil
}

// probeInviteeEmail is the person member-invitation invites. Not derived from the tenant:
// the read-back criteria are a literal (verify holds only the receipt), and an identity
// is instance-global anyway, so every probe tenant inviting the same person is the shape
// the platform is built for. It is not a prefix of any probe tenant's own identity
// (<tenant>@apiprobe.invalid), so the criteria cannot match the administrator.
const probeInviteeEmail = "invitee@apiprobe.invalid"

// probeTenantRoleGroup gates the two tenant-administration rows as ONE group, on the
// mutation that makes the role the invitation hands out. Named as a Mutation field rather
// than an input field because that is the exact dependency: a release that could invite
// but not define a role would send the invitation a role token that does not exist.
var probeTenantRoleGroup = []string{"Mutation.createTenantRole"}

// probeAssetPropertySchema is the asset-type property contract the probe declares,
// publishes, and then fills on an asset. One optional STRING and one bounded INT: an
// optional pair, so the asset created BEFORE the publish (which therefore carries no
// properties at all) is not retroactively made non-conformant by it — a required
// property would refuse that asset's every later write, including the ones a future
// tamper case might make.
const probeAssetPropertySchema = `[{"name":"vendor","dataType":"STRING"},` +
	`{"name":"psi","dataType":"INT","minValue":0,"maxValue":300}]`

// brandedType builds the create input the three branded parent types share
// (asset/customer/area type). They take an identical field set, and writing it
// out three times invites the drift where one of them quietly stops exercising a
// colour column.
func brandedType(token, name, description, metadata string) map[string]any {
	return map[string]any{
		"token":           token,
		"name":            name,
		"description":     description,
		"imageUrl":        "https://example.invalid/" + token + ".png",
		"icon":            "box",
		"backgroundColor": "#101828",
		"foregroundColor": "#ffffff",
		"borderColor":     "#475467",
		"metadata":        metadata,
	}
}

// probeEdge builds a device→area relationship of the probe's own type. Both
// relationship entries create the SAME edge under different tokens, which the
// graph permits and which keeps the singular and bulk paths comparable.
func probeEdge(s *state, name string) map[string]any {
	return map[string]any{
		"token":            s.tok(name),
		"sourceType":       "device",
		"source":           s.tokens["device"],
		"targetType":       "area",
		"target":           s.tokens["area"],
		"relationshipType": s.tokens["relationshipType"],
		"metadata":         meta(name),
	}
}

// tenantCreateMutations is the platform's total, measured from the served
// schemas. It is written down so printCoverage can state the DENOMINATOR: "26
// entities covered" invites the reader to assume that is all there is, and
// "26 of 26" does not.
//
// ⚠️ Kept honest by TestCoverageDenominatorMatchesTheSchemas, which counts the
// create mutations in the served schemas rather than trusting this number. When
// a new create mutation lands, that test fails HERE — which is the notice that
// the table needs a row, not just that the constant needs a bump.
// probeFacetKey / probeFacetValue / probeAttrScope / probeSelector are one fact spelled
// once. The dynamic group's selector, the facet key it reads and the attribute value that
// makes a device match are the SAME strings by construction — written separately they
// would drift, and the symptom would be a group that publishes cleanly and matches
// nothing, which is indistinguishable from a working one until somebody counts members.
const (
	probeFacetKey   = "apiprobe-climate"
	probeFacetValue = "arid"

	// 🔴 SHARED IS NOT A CHOICE, IT IS THE ONLY SCOPE A SELECTOR CAN SEE. The facet
	// lowering pins facets to one EntityAttribute scope and that scope is SHARED
	// (internal/selector/lower.go: "FacetScope pins which EntityAttribute scope defines
	// facets. v1 = SHARED"), and api_group_scoping.go refuses anything else outright.
	// CLIENT or SERVER would be perfectly VALID and would match nothing — a group that
	// publishes cleanly, resolves zero members, and is indistinguishable from a working
	// one until somebody counts them.
	probeAttrScope = "SHARED"

	// 🔑 THE TWO VOCABULARIES ARE CASED DIFFERENTLY, and the API enforces both behind a
	// plain `String!` where no schema validator can see them: member types are lowercase
	// (device, asset, area, customer) and value types are UPPERCASE (STRING, LONG,
	// DOUBLE, BOOLEAN, JSON). Measured the hard way — "string" was refused on a live
	// instance after the documents had validated perfectly.
	probeValueType = "STRING"
)

var probeSelector = `attr["` + probeFacetKey + `"] == "` + probeFacetValue + `"`

// coveredCreates counts the DISTINCT create mutations the table reaches.
//
// 🔴 NOT len(entities), WHICH IT USED TO BE. The table now holds more than one row for
// a mutation on purpose — a static and a dynamic entity group are two membership
// mechanisms, not two settings — and rows for tenant writes that are not creates at all
// (setFacetKey, setEntityAttribute, initiateDeviceClaim). Counting rows against the
// create denominator printed "30 of 26", which is not a coverage claim, it is arithmetic
// that has stopped meaning anything.
func coveredCreates() int {
	seen := map[string]bool{}
	for _, e := range allEntities() {
		if strings.HasPrefix(e.Mutation, "create") {
			seen[e.Mutation] = true
		}
	}
	return len(seen)
}

// otherWrites counts the tenant writes that are NOT creates and NOT publishes — the ones
// the create denominator never counted. Reported separately rather than folded in,
// because "26 of 26 create mutations" was true and much narrower than it sounded for as
// long as these sat outside it with nothing saying so.
func otherWrites() int {
	seen := map[string]bool{}
	for _, e := range allEntities() {
		if !strings.HasPrefix(e.Mutation, "create") && !e.Publish {
			seen[e.Mutation] = true
		}
	}
	return len(seen)
}

const tenantCreateMutations = 42

// unprobedCreates names the create mutations the table deliberately has NO row for, and why.
// The count above still includes them, so the coverage message keeps saying "N of 41" and the
// gap stays visible; this map only lets TestTheTableCoversEveryCreateMutation tell a reasoned
// gap from a forgotten row. An entry here is a claim that a row CANNOT be seeded, not that it
// is inconvenient.
var unprobedCreates = map[string]string{
	"createDashboardShareLink": "public share links are off unless the dashboard-management pods list the " +
		"tenant in DC_DASHBOARD_SHARE_LINK_TENANTS (an environment setting of the deployment, not tenant data), so on " +
		"an instance the drill seeds the mutation is refused by design; it also needs a published version, a customer " +
		"share and that customer's devices. Covered instead by the dashboard-management model and graphql tests.",
}

// tenantPublishMutations is the same claim for publishes, measured the same way by
// TestThePublishDenominatorMatchesTheSchemas. Separate from the count above because
// they are separate claims: a table can cover every create and no publish, which is
// exactly the state this constant was added to end.
const tenantPublishMutations = 9

// printCoverage prints the tool's coverage CLAIM. Given a baseline it also
// prints what a seed against that release would SKIP — so the drill's real
// coverage can be read before an hour of cluster time is spent discovering it.
func printCoverage(base *baseline) {
	byArea := map[string][]string{}
	for _, e := range allEntities() {
		byArea[e.Area] = append(byArea[e.Area], e.Name)
	}
	areas := make([]string, 0, len(byArea))
	for a := range byArea {
		areas = append(areas, a)
	}
	sort.Strings(areas)

	fmt.Printf("apiprobe covers %d of the platform's %d tenant-plane create mutations,\n"+
		"%d of its %d publish mutations, and %d other tenant write(s).\n\n",
		coveredCreates(), tenantCreateMutations, len(publishes), tenantPublishMutations,
		otherWrites())
	for _, a := range areas {
		fmt.Printf("  %s\n", a)
		for _, n := range byArea[a] {
			fmt.Printf("      %s\n", n)
		}
	}
	if coveredCreates() < tenantCreateMutations {
		fmt.Printf("\n⚠️  %d create mutations are NOT covered. A green verify says the entities\n"+
			"    listed above survived — it says nothing about the rest of the API.\n",
			tenantCreateMutations-coveredCreates())
	} else {
		// Covering every create mutation is still not covering every FIELD: the
		// comparison only sees what each row SELECTS. Say so, rather than letting
		// "26 of 26" read as "nothing can slip through".
		fmt.Print("\nEvery tenant-plane create mutation has a row. The comparison still covers\n" +
			"only the fields each row SELECTS — derived and operational fields are left\n" +
			"out deliberately, and the table's comments say which and why.\n")
	}

	if base != nil {
		var skipped []string
		for _, e := range entities {
			if ok, why := base.supports(e); !ok {
				skipped = append(skipped, fmt.Sprintf("  %-26s %s", e.Name, why))
			}
		}
		fmt.Printf("\nAgainst the baseline at %s:\n", base.dir)
		if len(skipped) == 0 {
			fmt.Print("  nothing is skipped — that release can express the whole table.\n")
		} else {
			fmt.Printf("  %d of %d entities cannot be seeded there, so a drill from that release\n"+
				"  says nothing about them:\n", len(skipped), len(entities))
			for _, s := range skipped {
				fmt.Println(s)
			}
		}
	}

	// The controls belong in the coverage claim, because they are what makes a
	// green verify mean anything at all. `apiprobe tamper` breaks these, in this
	// order, and each names the exit code it proves verify can still produce.
	fmt.Print("\nNegative controls (apiprobe tamper --mode …), in the order a rig runs them:\n")
	for _, t := range tampers {
		what, expect := t.Mutation+"("+t.Arg+":)", "MISSING"
		if t.Mode == tamperModify {
			what, expect = t.Mutation+" sets "+t.Field, "MISMATCH"
		}
		fmt.Printf("  %-8s %-12s %-32s ⇒ verify must exit %s\n", t.Mode, t.Entity, what, expect)
	}
}

// printAreas lists the functional areas the table writes to, one per line, so a
// rig can DEPLOY them rather than assume them.
//
// 🔑 This is not cosmetic. `outbound-connectors` is held out of the `default`
// profile, so a stock install serves no route for it and the connector row is
// refused — an entity missing from the drill because of a deployment decision,
// reported as if the API had rejected it. A rig that reads this list enables
// every area the table needs, and keeps doing so when the table gains another.
func printAreas() {
	for _, a := range probeAreas() {
		fmt.Println(a)
	}
}

// probeAreas is the deduplicated, sorted set of areas the table writes to.
func probeAreas() []string {
	seen := map[string]bool{}
	areas := make([]string, 0, len(entities))
	// allEntities, not entities: a publish in an area no create touches would
	// otherwise leave the rig deploying an area short, and the seed would fail
	// against an endpoint that was never brought up.
	for _, e := range allEntities() {
		if !seen[e.Area] {
			seen[e.Area] = true
			areas = append(areas, e.Area)
		}
	}
	sort.Strings(areas)
	return areas
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// probeTrustAnchorPEM is the CA certificate the device-trust-anchor entity seeds: self-signed,
// ECDSA P-256, CA with keyCertSign and no name constraints, valid 2026-2126. Its private key
// does not exist.
const probeTrustAnchorPEM = `-----BEGIN CERTIFICATE-----
MIIBczCCARmgAwIBAgIBATAKBggqhkjOPQQDAjAgMR4wHAYDVQQDExVhcGlwcm9i
ZSB0cnVzdCBhbmNob3IwIBcNMjYwMTAxMDAwMDAwWhgPMjEyNjAxMDEwMDAwMDBa
MCAxHjAcBgNVBAMTFWFwaXByb2JlIHRydXN0IGFuY2hvcjBZMBMGByqGSM49AgEG
CCqGSM49AwEHA0IABKOW7imvI7iLdXo5/8Iau3+aDJRYl/HWRKbar/ZrPdFzglqK
S2EMjeF4wLBfTAohXt6M7fnOwBW2FqNHvCKRbISjQjBAMA4GA1UdDwEB/wQEAwIB
BjAPBgNVHRMBAf8EBTADAQH/MB0GA1UdDgQWBBQoJIe9smSDpYFjRgeG/os5iMwh
/TAKBggqhkjOPQQDAgNIADBFAiEAjma/jFlw1m+t+Wu5RJsx02KLj9w9Z4NKE6pB
BU/9S7MCIFOSPo7HynxOw8iOGGiRXucRNqStPg679z2buQ4towfa
-----END CERTIFICATE-----
`
