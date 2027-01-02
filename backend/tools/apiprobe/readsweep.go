// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
)

// The READ SWEEP: after the upgrade, does everything the platform SERVES about this
// tenant's data still answer?
//
// # WHY VERIFY IS NOT ENOUGH, AND THE MEASUREMENT THAT SAYS SO
//
// verify reads back the 24 queries in the coverage table, and every one of them is
// "fetch the row I just wrote, by its token". Against the served schemas that is 24 of
// about 124 query fields — device-management alone serves 78. So the drill's guarantee
// has always been the narrower one: EVERY ROW YOU WROTE READS BACK UNCHANGED, not "the
// instance still works". Everything the platform DERIVES from a write sits outside it.
//
// 🔴 THAT GAP IS NOT HYPOTHETICAL; IT IS WHERE #838 LIVED. The content-addressed geometry
// archive shipped with no backfill, so an upgraded instance held fence-set snapshots
// addressed by the empty string and stopped matching geofence rules. The fence ROW was
// untouched, so the round trip was spotless — the drill ran with the defect's exact
// conditions in its database and passed. Seeding another entity would not have helped.
// A round trip of one's own writes cannot see a derived artifact go stale.
//
// # WHAT THIS ASSERTS, AND WHAT IT DELIBERATELY DOES NOT
//
// Only that no query ERRORS. Not that any value is unchanged — that is verify's job, it
// does it against a receipt written before the upgrade, and duplicating it here with no
// receipt to compare against would be a weaker check wearing the same name.
//
// "Does not error" is a low bar that a surprising amount of damage cannot clear:
// hydrating a snapshot through a table that no longer contains its rows, decoding a
// stored document into a shape that has moved, resolving a version that no longer
// exists. Each of those is a 500 on a door a console opens on page load.
//
// # WHY THE LIST IS DERIVED FROM THE SCHEMA
//
// 🔑 Because a hand-written list is the thing that failed. The coverage table is
// hand-written — deliberately, because it is a COVERAGE CLAIM and belongs where someone
// can count it — but it enumerates what to WRITE, and writes need arguments a human has
// to choose. Reads mostly do not. So this half is derived from the served SDL: when a
// future release adds another `currentSomethingSet` door, the sweep calls it without
// anyone remembering to add it. That is the whole point, and it is why a skipped field
// is REPORTED BY NAME rather than dropped — a skip nobody can count is how the coverage
// claim rots back into a hand list.
//
// # THE FAIL-OPEN THIS COULD BECOME
//
// 🔴 A planner that skipped everything would sweep nothing and report a confident pass.
// Two things stop it: an empty plan is an error, and TestReadSweepPlansTheWholeServedSurface
// pins every query field as either PLANNED or EXEMPT-BY-NAME, so a field that starts being
// skipped fails a unit test instead of silently leaving the sweep.

// sweepCall is one planned read: the document to send and the variables to send with it.
type sweepCall struct {
	Area  string
	Field string
	Doc   string
	Vars  map[string]any
}

// sweepSkip is one query field the planner will not call, with the reason. It is a
// FIRST-CLASS RESULT rather than a log line: the sweep prints every one, and the unit
// test requires each to match a declared exemption, so the set of things this does not
// cover stays a list somebody can read.
type sweepSkip struct {
	Area   string
	Field  string
	Reason string
}

// selectionDepth bounds how far into a returned object the selection recurses.
//
// 🔑 TWO IS A MEASURED CHOICE, NOT A ROUND NUMBER. One would be enough for the defect
// this exists to catch: CurrentGeoFenceSetSnapshot hydrates EAGERLY, inside the top-level
// resolver, so `{ __typename }` alone raises #838's error — checked in the source, not
// assumed from the shape of the schema. Two costs almost nothing and widens the sweep to
// resolvers that do their work one level down. Going deeper starts to trade a readability
// check for a load test, on a drill whose failures are read at unsociable hours.
const selectionDepth = 2

// planReadSweep turns one area's served schema into calls and skips.
//
// tokens maps an entity name from the coverage table to the token the seed wrote, which
// is how a `tokens:[String!]!` read reaches a row that exists. A token that does not
// exist would return an empty list rather than an error, which is the failure mode this
// whole file is about: the call would succeed having read nothing.
func planReadSweep(area string, schema *ast.Schema, tokens map[string]string) ([]sweepCall, []sweepSkip) {
	query, ok := schema.Types["Query"].(*ast.ObjectTypeDefinition)
	if !ok {
		return nil, nil
	}

	// Which query field belongs to which seeded entity, from the coverage table, so the
	// mapping cannot drift from the entities the seed actually wrote.
	readOf := map[string]string{}
	for _, e := range allEntities() {
		if tok, ok := tokens[e.Name]; ok && tok != "" {
			readOf[e.Read] = tok
		}
	}

	var calls []sweepCall
	var skips []sweepSkip
	for _, field := range query.Fields {
		name := field.Name
		if strings.HasPrefix(name, "_") {
			skips = append(skips, sweepSkip{area, name, "a schema placeholder, not a door"})
			continue
		}
		if area == "device-management" && tokens["building"] == "" &&
			(name == "buildings" || name == "buildingsByToken" || name == "buildingVersions" || sweepTokenArgs[area+"."+name+".token"] == "building") {
			skips = append(skips, sweepSkip{area, name, "building not seeded on the baseline"})
			continue
		}
		if reason, exempt := sweepExemptions[area+"."+name]; exempt {
			skips = append(skips, sweepSkip{area, name, reason})
			continue
		}
		vars, decl, reason := planArguments(field, schema, supply{
			entity: readOf[name],
			named:  tokens,
			field:  area + "." + name,
		})
		if reason != "" {
			skips = append(skips, sweepSkip{area, name, reason})
			continue
		}
		selection := selectionFor(field.Type, schema, selectionDepth)
		doc := "query" + decl + "{" + name + argumentList(field) + selection + "}"
		calls = append(calls, sweepCall{Area: area, Field: name, Doc: doc, Vars: vars})
	}
	sort.Slice(calls, func(i, j int) bool { return calls[i].Field < calls[j].Field })
	sort.Slice(skips, func(i, j int) bool { return skips[i].Field < skips[j].Field })
	return calls, skips
}

// planArguments supplies every REQUIRED argument of a field, or explains why it cannot.
//
// ⚠️ IT REFUSES RATHER THAN IMPROVISES, and that polarity is the important part. A
// generic value for, say, `source:String!` would be a guess, and a guess the platform
// rejects arrives as a query error — which this sweep reports as a FINDING. A drill that
// invents findings is worse than one with a gap, because the gap is written down and the
// invention is not.
func planArguments(field *ast.FieldDefinition, schema *ast.Schema, from supply) (map[string]any, string, string) {
	vars := map[string]any{}
	var decls []string
	for _, arg := range field.Arguments {
		if !isRequired(arg.Type) {
			continue
		}
		value, ok := argumentValue(arg, schema, from)
		if !ok {
			return nil, "", fmt.Sprintf("no value this tool can defend for %s:%s", arg.Name.Name, arg.Type.String())
		}
		vars[arg.Name.Name] = value
		decls = append(decls, "$"+arg.Name.Name+":"+arg.Type.String())
	}
	if len(decls) == 0 {
		return vars, "", ""
	}
	return vars, "(" + strings.Join(decls, ",") + ")", ""
}

// supply is everything the planner may draw an argument value from: the token of the
// entity this very field reads back, every seeded token by entity name, and the field's
// own qualified name so an ambiguity can be resolved by declaration.
type supply struct {
	entity string
	named  map[string]string
	field  string
}

// argumentValue is the whole supply policy in one place.
func argumentValue(arg *ast.InputValueDefinition, schema *ast.Schema, from supply) (any, bool) {
	name := arg.Name.Name
	if tok, ok := from.tokenFor(name); ok {
		if _, list := underlying(arg.Type).(*ast.List); list {
			return []any{tok}, true
		}
		return tok, true
	}
	return inputValue(arg.Type, schema, 0)
}

// tokenFor answers "which seeded row does this argument mean", in three steps, most
// specific first.
func (s supply) tokenFor(arg string) (string, bool) {
	// 1. A declared ambiguity. See sweepTokenArgs for why these cannot be derived.
	if entity, ok := sweepTokenArgs[s.field+"."+arg]; ok {
		tok := s.named[entity]
		return tok, tok != ""
	}
	// 2. An argument whose NAME says what kind of token it is, platform-wide. `deviceToken`
	//    means a device token wherever it appears; nothing else can name it.
	switch arg {
	case "deviceToken", "deviceTokens":
		tok := s.named["device"]
		return tok, tok != ""
	}
	// 3. A bare `token`/`tokens` on a field that IS an entity's read-back query, which the
	//    coverage table answers exactly.
	switch arg {
	case "token", "tokens":
		return s.entity, s.entity != ""
	}
	return "", false
}

// underlying strips the non-null wrapper so a list can be recognised through it.
func underlying(t ast.Type) ast.Type {
	if nn, ok := t.(*ast.NonNull); ok {
		return nn.OfType
	}
	return t
}

// inputValue builds the smallest legal value of a type: a page-one page-size-one read for
// the pagination scalars every search criteria requires, false for a flag, the first
// member of an enum, and a recursive minimum for a required input object.
//
// It returns false for String and ID rather than inventing one — see planArguments.
func inputValue(t ast.Type, schema *ast.Schema, depth int) (any, bool) {
	if depth > 4 {
		return nil, false
	}
	switch typed := t.(type) {
	case *ast.NonNull:
		return inputValue(typed.OfType, schema, depth)
	case *ast.List:
		// An empty list is legal, cheap and reads nothing. It is offered only where the
		// caller has nothing better; `tokens` is intercepted above precisely so the
		// token-shaped reads do not land here and pass having looked at no row.
		return []any{}, true
	}

	named, ok := t.(ast.NamedType)
	if !ok {
		return nil, false
	}
	switch def := schema.Types[named.String()].(type) {
	case *ast.EnumTypeDefinition:
		if len(def.EnumValuesDefinition) == 0 {
			return nil, false
		}
		return def.EnumValuesDefinition[0].EnumValue, true
	case *ast.InputObject:
		obj := map[string]any{}
		for _, f := range def.Values {
			if !isRequired(f.Type) {
				continue
			}
			v, ok := inputValue(f.Type, schema, depth+1)
			if !ok {
				return nil, false
			}
			obj[f.Name.Name] = v
		}
		return obj, true
	}

	switch named.String() {
	case "Int":
		// 1 serves both pagination scalars: page one, one row. Zero is a plausible
		// alternative and a worse one — a pageSize of 0 is refused by some criteria and
		// the refusal would arrive dressed as a finding.
		return 1, true
	case "Float":
		return 0, true
	case "Boolean":
		return false, true
	}
	return nil, false
}

// argumentList renders the call site for the arguments planArguments declared.
func argumentList(field *ast.FieldDefinition) string {
	var parts []string
	for _, arg := range field.Arguments {
		if !isRequired(arg.Type) {
			continue
		}
		parts = append(parts, arg.Name.Name+":$"+arg.Name.Name)
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, ",") + ")"
}

// selectionFor builds a selection set for a returned type.
//
// `__typename` is always selected and is what makes this total: every object type has it,
// so a type whose every field takes an argument still yields a legal document instead of
// an empty brace pair the server rejects — a rejection that would be reported as a finding
// about the platform when it was a defect in this planner.
//
// ⚠️ THE DEPTH BOUND IS ALSO WHAT TERMINATES THIS, and it is the only thing that needs to.
// The graph is full of cycles (a Device names its DeviceType, which names its DeviceProfile,
// which names its rules...) and an earlier draft carried a `seen` set against them, with a
// comment saying a cycle would otherwise hang the planner. That was wrong: depth decreases
// on every recursion and stops at zero whatever the shape of the graph, so the set could
// never fire and the sentence defending it described a hazard that did not exist. It was
// removed after a mutation that disabled it changed no test and no output.
func selectionFor(t ast.Type, schema *ast.Schema, depth int) string {
	switch typed := t.(type) {
	case *ast.NonNull:
		return selectionFor(typed.OfType, schema, depth)
	case *ast.List:
		return selectionFor(typed.OfType, schema, depth)
	}
	named, ok := t.(ast.NamedType)
	if !ok {
		return ""
	}
	name := named.String()

	var fields ast.FieldsDefinition
	switch def := schema.Types[name].(type) {
	case *ast.ObjectTypeDefinition:
		fields = def.Fields
	case *ast.InterfaceTypeDefinition:
		fields = def.Fields
	default:
		return "" // a scalar or enum: selecting anything on it is an error
	}

	if depth <= 0 {
		return "{__typename}"
	}

	parts := []string{"__typename"}
	for _, f := range fields {
		if hasRequiredArgument(f) {
			continue // its value is a choice, and this planner does not make choices
		}
		if _, exempt := sweepFieldExemptions[name+"."+f.Name]; exempt {
			continue
		}
		sub := selectionFor(f.Type, schema, depth-1)
		parts = append(parts, f.Name+sub)
	}
	return "{" + strings.Join(parts, " ") + "}"
}

func hasRequiredArgument(f *ast.FieldDefinition) bool {
	for _, a := range f.Arguments {
		if isRequired(a.Type) {
			return true
		}
	}
	return false
}

// isRequired is non-null WITHOUT a default. A non-null argument carrying a default is
// optional at the call site, and treating it as required would skip fields this can call.
func isRequired(t ast.Type) bool {
	_, nn := t.(*ast.NonNull)
	return nn
}

// loadServedSchema parses one area's TENANT-plane schema from a services tree.
//
// The admin plane is deliberately excluded: it is served at another path under another
// principal, and the sweep authenticates as the ordinary tenant administrator the seed
// used — for the reason session.provision gives, that this is the principal a real client
// is. Folding the planes together would plan calls this session cannot make and report
// every one of them as a finding.
func loadServedSchema(dir, area string) (*ast.Schema, error) {
	sdl, served, err := schemaplane.SDLAt(filepath.Join(dir, area, "graphql"), schemaplane.MountTenant)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// An area with no graphql directory in this release's tree. Not every area
		// serves GraphQL, and a deployed tree the sweep is pointed at is older than
		// this binary by construction.
		return nil, nil
	case err != nil:
		return nil, failWith(exitSetup, "%s: %w", area, err)
	case !served:
		return nil, nil
	}
	parsed, err := graphql.ParseSchema(sdl, nil, graphql.UseFieldResolvers())
	if err != nil {
		return nil, failWith(exitSetup, "parse %s schema: %w", area, err)
	}
	return parsed.AST(), nil
}

func runReadSweep(ctx context.Context, argv []string) error {
	fs := flagSetFor("readsweep")
	var c connection
	c.bind(fs)
	var receiptPath, schemaDir string
	fs.StringVar(&receiptPath, "receipt", "", "path to the receipt seed wrote (required)")
	fs.StringVar(&schemaDir, "schemas", "",
		"the DEPLOYED release's `backend/services` tree, whose served schemas name the doors to sweep (required)")
	deployedFn := bindDeployedAreas(fs)
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	deployed, err := deployedFn()
	if err != nil {
		return err
	}
	if strings.TrimSpace(receiptPath) == "" || strings.TrimSpace(schemaDir) == "" {
		return failWith(exitSetup, "--receipt and --schemas are both required")
	}

	receipt, err := readReceipt(receiptPath)
	if err != nil {
		return err
	}
	c.tenant = receipt.Tenant
	session := c.session(receipt.Identity)

	tokens := map[string]string{}
	for _, r := range receipt.Entities {
		tokens[r.Name] = r.Token
	}

	var calls []sweepCall
	var skips []sweepSkip
	for _, area := range probeAreas() {
		if !deployed.has(area) {
			fmt.Printf("  not swept: %s - %s\n", area, notDeployedReason(area))
			continue
		}
		schema, err := loadServedSchema(schemaDir, area)
		if err != nil {
			return err
		}
		if schema == nil {
			continue
		}
		areaCalls, areaSkips := planReadSweep(area, schema, tokens)
		calls = append(calls, areaCalls...)
		skips = append(skips, areaSkips...)
	}

	// 🔴 The fail-open guard. A planner that produced nothing would otherwise sweep
	// nothing and report the most confident pass this tool can print.
	if len(calls) == 0 {
		return failWith(exitSetup, "the read sweep planned no calls at all; that is a defect in this tool, not a verdict on the instance")
	}

	fmt.Printf("read sweep: %d doors planned, %d skipped by name\n", len(calls), len(skips))
	for _, s := range skips {
		fmt.Printf("    SKIP %s.%s — %s\n", s.Area, s.Field, s.Reason)
	}

	var failures []string
	for _, call := range calls {
		var envelope map[string]json.RawMessage
		if err := session.Query(ctx, c.areaURL(call.Area), call.Doc, call.Vars, &envelope); err != nil {
			// Collected rather than returned. One stale stored shape usually breaks several
			// doors at once, and the SET of them is what says which subsystem moved — where
			// the first one alone reads like an isolated resolver bug.
			failures = append(failures, fmt.Sprintf("%s.%s: %v", call.Area, call.Field, err))
		}
	}
	if len(failures) > 0 {
		// ⚠️ THE MESSAGE DOES NOT ASSERT A CAUSE, AND AN EARLIER ONE DID. It said "the
		// rows are still there and a client can no longer read them", which is the
		// conclusion the UPGRADE RIG is entitled to — it has just watched verify pass over
		// the same rows — and which this tool, run on its own against any instance, is not.
		// The first hand run of it named two doors this way that were simply absent from an
		// older deployment than the schema tree it had been given.
		//
		// So it reports the FACT and orders the hypotheses. The rig's own phase draws the
		// sharper conclusion, because there it is earned.
		return failWith(exitUnreadable, "%d of %d served doors ERRORED:\n    %s\n\n"+
			"In order of likelihood:\n"+
			"  1. --schemas does not describe what is DEPLOYED. A door reported as unknown to the\n"+
			"     server is this, every time — point --schemas at the deployed release's tree.\n"+
			"  2. The door needs an authority this principal does not hold. The probe runs as an\n"+
			"     ordinary tenant administrator on purpose; a system-tier door belongs in\n"+
			"     sweepExemptions, with the reason.\n"+
			"  3. A STORED SHAPE the deployed release can no longer make sense of. This is the one\n"+
			"     worth stopping a release for, and it is what the upgrade drill runs this to find —\n"+
			"     but only the drill can tell it apart from 1 and 2, because only the drill has just\n"+
			"     watched the same rows read back unchanged.",
			len(failures), len(calls), strings.Join(failures, "\n    "))
	}
	fmt.Printf("READ SWEEP CLEAN — all %d planned doors answered\n", len(calls))
	return nil
}

// sweepTokenArgs resolves the arguments whose NAME does not say what kind of token they
// want, keyed by area.field.argument and naming an entity from the coverage table.
//
// 🔑 THESE ARE DECLARED, NOT DERIVED, AND THE REASON IS WORTH KEEPING. Every entry is a
// door listing the VERSION HISTORY of something — a device profile's published versions,
// a dashboard's, a connector's, an entity group's. That is exactly the class of stored
// artifact the drill could not see before (#838 was one), so calling them is the point of
// this sweep rather than an extra. Their argument is spelled `token`, which says only
// "a token": inferring the kind from the field's return type would work today and would
// be a guess dressed as a rule, and a wrong guess here does not fail — it returns an
// empty list and reports a clean sweep having read nothing. A short declared list that a
// test holds to real entity names is the honest form.
//
// A new entry is needed only when a door takes an ambiguous token; a door taking
// `deviceToken`, or one that is an entity's own read-back, needs nothing.
var sweepTokenArgs = map[string]string{
	"device-management.publishedBuilding.token":         "building",
	"device-management.buildingView.token":              "building",
	"device-management.buildingDraft.token":             "building",
	"device-management.buildingVersion.token":           "building",
	"device-management.buildingReportedPositions.token": "building",

	// The by-token intent read (the row reads back through intents(criteria:)) and the
	// intent's version history, which is empty because the probe never publishes it.
	"automation.intent.token":         "intent",
	"automation.intentVersions.token": "intent",
	// The intent's recorded plans: the ambiguous token is the intent's, and the list is empty for a
	// draft the probe never publishes.
	"automation.intentPlans.token": "intent",
	// The intent's configuration counts: a draft the probe never publishes answers NOT_OBSERVING from the
	// stored lifecycle alone, with no observation demand marked and nothing written.
	"automation.intentConfigurationCounts.token": "intent",
	// The intent's events feed: the same intent read as a page of its journal (empty for the probe's draft).
	"automation.intentEvents.token": "intent",
	// The intent's permission to act: null for a draft, which was never reviewed.
	"device-management.intentExecution.intentToken": "intent",
	// Both protection reads are keyed by the protected profile, including the empty
	// break-glass ledger. The policy receipt's own key is not a separate resource.
	"device-management.automationReviewPolicy.profileToken":     "device-profile",
	"device-management.automationReviewBreakGlass.profileToken": "device-profile",
	// The asset-hierarchy reads take an ambiguous `token`, and it is an ASSET's.
	// They belong in this sweep for the reason the version doors do: each reads a
	// STORED RELATIONSHIP EDGE rather than the row the drill just wrote, so a
	// read-back of the probe's own writes cannot see them break.
	"device-management.assetParent.token":                    "asset",
	"device-management.assetAncestors.token":                 "asset",
	"device-management.deviceProfileVersions.token":          "device-profile",
	"device-management.assetTypeVersions.token":              "asset-type",
	"device-management.activeAssetTypeVersion.token":         "asset-type",
	"device-management.entityGroupVersions.token":            "entity-group",
	"device-management.resolveDeviceGroupTargets.groupToken": "entity-group",
	"device-management.maintenanceWindowOpening.token":       "maintenance-window",
	"device-management.localFrameRevisions.token":            "local-frame",
	"device-management.integration.token":                    "integration",
	// Query the seeded device to exercise the lookup for a live token.
	"device-management.deviceTokenQuarantine.token": "device",
	// The revoked certificates of a trust anchor: a stored revocation store the drill's seed
	// leaves empty, read through the anchor it did seed.
	"device-management.deviceRevokedCertificates.anchorToken": "device-trust-anchor",
	// The calculated-metric backfill doors read the seeded profile's PUBLISHED version
	// snapshot and compile its formulas (the version is optional: omitted, it is the active
	// one, which the publish table makes exist), and walk the devices of its types. A
	// snapshot that no longer decodes or compiles after an upgrade is an error here.
	"device-management.calculatedMetricPlan.profileToken":     "device-profile",
	"device-management.calculatedBackfillRoster.profileToken": "device-profile",
	"dashboard-management.dashboardVersions.token":            "dashboard",
	"dashboard-management.dashboardVersion.token":             "dashboard",
	"outbound-connectors.connectorVersions.token":             "connector",
	// The by-token read of the seeded service account, which its row reads back through
	// the list (see the service-account row for why).
	"user-management.serviceAccount.token": "service-account",
	// The seeded rollout's targets: a join of its frozen target rows to the attempts their
	// assignments name, which the rollout's own read-back does not select.
	"update-management.updateRolloutTargets.token": "update-rollout",
	// The seeded campaign's cycles: it is created switched off, so the list is empty, and the
	// read still has to decode the campaign it names after an upgrade.
	"command-delivery.campaignCycles.campaignToken": "campaign",
	// The seeded bulk change's lines: its one line, frozen at create, which the change's own
	// read-back does not select.
	"device-management.bulkChangeLines.token":          "bulk-change",
	"device-management.bulkChangeEvidenceExport.token": "bulk-change",
	// The seeded fleet target snapshot's devices: its one member, frozen at create, which the
	// snapshot's own read-back does not select.
	"device-management.fleetTargetSnapshotMembers.token": "fleet-target-snapshot",
}

const alarmOwnersOff = "the probe runs with the alarm owners Preview off, so user-management refuses " +
	"these reads. They check a live human session and read existing memberships, with no owner rows of their own."

// sweepFieldExemptions names fields with a switch of their own, as "Type.field". The sweep
// selects every field of a door, so one switched-off field would fail a door that answers.
var sweepFieldExemptions = map[string]string{
	"BuildingPlan.roomFences": "room fences have a separate Preview switch, which also needs the zones " +
		"Preview; the seeded instance leaves both off, and the field refuses by design",
}

// sweepExemptions names the served doors this sweep will NOT call, and why.
//
// 🔑 IT IS KEYED BY area.field AND CARRIES A REASON FOR THE SAME REASON tenantpurge's
// exemption registry does: "we do not check this" and "there is nothing here to check"
// are different facts, and collapsing them into silence is how a hole becomes invisible.
// A reader scanning the sweep's output sees each one printed, with its sentence.
var sweepExemptions = map[string]string{
	"device-management.exportAutomationPackage": packagesPreviewOff,
	"device-management.planAutomationPackage":   packagesPreviewOff,
	"dashboard-management.dashboardShareLinks": "it lists a dashboard's public share links and is refused " +
		"unless the deployment lists the tenant in DC_DASHBOARD_SHARE_LINK_TENANTS (an environment setting of the " +
		"dashboard-management pods, off by default), so on a drill instance it answers with an error by design, not a " +
		"row; the drill seeds no link for the same reason (see unprobedCreates), and the door is covered by the " +
		"dashboard-management model and graphql tests",
	"dashboard-management.dashboardNotes": "its criteria names the dashboard as a required input FIELD, and the " +
		"planner supplies tokens to top-level arguments only; the dashboard-note entity reads its row back " +
		"through the SAME door",
	"device-management.planBulkChange": "it computes what a bulk change WOULD do from a request the caller " +
		"supplies and writes nothing, so it holds no stored row to read back; the devices and the published " +
		"configuration declaration it reads are read back through their own entities, and the change the " +
		"seed did create is read back through bulkChange and bulkChangeLines",
	"device-management.previewBulkChangeResume": "it previews resuming a PAUSED bulk change, and the seeded " +
		"change is READY and never started, because a drill must never command a device: there is no " +
		"paused change to name, and calling it on the READY one is refused by design; the change is read " +
		"back through bulkChange",
	"device-management.previewBulkChangeReversal": "it previews reversing a DISPATCHED or ABORTED bulk " +
		"change, and the seeded change is READY and never started, because a drill must never command a " +
		"device: calling it on the READY one is refused by design (ORIGINAL_STILL_DISPATCHING); the change " +
		"is read back through bulkChange",
	"device-management.alarmAssignmentHistory": "the alarm owners Preview is off in the probe. " +
		"TestAlarmOwnerTarget reads handoffs under the caller's token with the Preview enabled.",
	"device-management.alarmLifecycles": "it reports an alarm's existence and lifecycle state to the " +
		"notification alarm backstop, and is served on the service plane only (a user token is refused, a " +
		"tenant administrator's included), so the sweep, which runs as a tenant administrator, has no standing " +
		"to call it; the alarm rows it reads are read back through alarmsByToken and alarms",
	"device-management.checkDeviceCredential": "it asks whether a device credential would authenticate, for " +
		"the HTTP ingest door, and is served on the service plane only (a user token is refused), so the " +
		"sweep, which runs as a tenant administrator, has no standing to call it and no credential to " +
		"present; the credential rows are read back through the device and its credentials",
	"device-management.checkDeviceCertificate": "it asks whether a client certificate would authenticate a " +
		"device, for a service that ended the device's TLS connection, and is served on the service plane " +
		"only (a user token is refused), so the sweep, which runs as a tenant administrator, has no standing " +
		"to call it; the credential rows are read back through the device and its credentials",
	"command-delivery.campaignElements": "it pages one CYCLE's elements and requires that cycle's key, and " +
		"the seeded campaign is created switched off so that a drill never commands a device: it has no " +
		"cycle, so there is no key to supply; the campaign itself is read back through campaign and its " +
		"(empty) cycle list through campaignCycles",
	"user-management.mfaStatus": "it reads the signed-in person's own second-factor status and takes an " +
		"IDENTITY token, which is the result of a login this sweep does not make (it runs as a tenant " +
		"administrator with an access token), so there is no value to supply; the factor's rows are " +
		"seeded and read back by the store's own tests",
	"device-management.integrationAuth": "it authenticates a bearer token the platform showed once, at " +
		"creation, and stores only a digest of, so the sweep has no value to supply; the integration " +
		"entity reads the stored row back through integration",
	"device-management.authenticateCommandChannel": "it authenticates a device's access token on behalf of " +
		"the HTTP command endpoints; the token is a secret the platform showed once and stores only a " +
		"digest of, so the sweep has no value to supply; the device and its credentials are read back " +
		"through their own entities",
	"device-management.integrationDecoder": "it answers the ingest path's question about a device type's " +
		"decoder for an integration, authenticated with the bearer token the platform showed once and " +
		"stores only a digest of, so the sweep has no value to supply; the decoder itself is read back " +
		"through the device profile and its versions",
	"device-management.deviceDecoder": "it answers the ingest path's question about a device's own payload " +
		"decoder, authenticated with the credential the device presented (an access token or MQTT basic " +
		"secret the platform showed once and stores only a digest of), so the sweep has no value to " +
		"supply; the decoder itself is read back through the device profile and its versions",
	"device-management.brokerAssertedDeviceDecoder": "it answers the ingest path's question about the decoder of " +
		"a device that published on its own raw-payload MQTT topic, for a service token only and keyed by a " +
		"device token the broker asserted, so the sweep has no value to supply; the decoder itself is read " +
		"back through the device profile and its versions",
	"device-management.unregisteredIntegrationDevices": "it lists the sightings of ONE integration, named " +
		"inside its criteria, which are written only by the ingest path's service-plane lookup " +
		"(resolveIntegrationDevice, which needs the integration's bearer token), so the drill has no " +
		"row to seed and nothing to read back through it",
	"command-delivery.bulkCommandOutcomes": "only device-management's bound peer can read what became of a bulk change's lines",
	"update-management.otaAssignmentEligibility": "only device-management with the dedicated service grant " +
		"can check an artifact for OTA assignment. The tenant administrator running this sweep is refused. " +
		"The update-management GraphQL tests cover the service query and its authorization.",
	"update-management.otaFleetReceipt":       "only the bound OTA peer can read a receipt for its original reservation",
	"update-management.otaFleetAttemptStatus": "only the bound OTA peer can read the attempt identified by the receipt and both tokens",
	"update-management.updateAssignment": "an assignment is addressed by a token the platform mints when " +
		"the artifact is assigned, so the sweep has no value to supply; the update-assignment entity " +
		"reads the SAME door back by the token its receipt recorded, and updateAssignments is swept",
	"update-management.artifactSigner": "a signer is addressed by a token the platform derives from its " +
		"public key, so the sweep has no value to supply; the artifact-signer entity reads the SAME " +
		"door back by the token its receipt recorded, and artifactSigners is swept",
	"outbound-connectors.webhookSigningSecret": "it reports whether a signing handle has a key and whether a " +
		"rotation is open; the handle is a name the tenant chooses when it creates the secret, so the sweep " +
		"has no value to supply, and the status holds no secret value (the key is shown once and is never " +
		"readable again), so there is no stored shape for the drill to read back through it",
	"device-management.previewSelector": "an authoring preview: it evaluates a selector expression " +
		"the CALLER writes, so there is no stored row for the drill to reach through it",
	"device-management.reviewZone": "an authoring preview: it canonicalizes a zone document the CALLER is " +
		"drawing, and is refused while the zones Preview is off, which is what the seeded instance runs",
	"device-management.testMetricFormula": "an authoring preview: it evaluates a formula and a sample " +
		"the CALLER writes against a profile's draft, and stores nothing, so there is no stored row for " +
		"the drill to reach through it",
	"device-management.testPayloadDecoder": "an authoring preview: it runs a decoder document and an " +
		"input (a frame, a body or a stored sample) the CALLER writes against a profile's draft metrics, " +
		"and stores nothing, so there is no stored row for the drill to reach through it. Its sampleId " +
		"path reads a sample the resolver stores for a failing uplink, which only a decoded uplink " +
		"through the ingest path can produce, so the drill has none to name",
	"device-management.payloadDecoderHealth": "a profile's decode tally, written by the resolver as it " +
		"decodes uplinks (per replica, once a minute), so the drill has no row to seed; the profile it " +
		"names is swept through deviceProfile. It needs device:write, which the sweep's reads do not rely on",
	"device-management.payloadDecoderSamples": "a profile's stored failing uplinks, written by the resolver " +
		"when a decode fails inside its budget, so the drill has no row to seed; the profile it names is " +
		"swept through deviceProfile. It lists no bytes, and needs device:write",
	"device-management.validateCommandEnqueue": "a pre-flight gate over a command the CALLER is about " +
		"to send; it needs a commandKey from the device's own vocabulary, which is a choice, not a token",
	"device-management.validateCommandEnqueueBatch": "the batch form of validateCommandEnqueue, and " +
		"exempt for the same reason",
	"device-management.customerDevices": "its criteria names a customer and a relationship type as " +
		"required input FIELDS, and the planner supplies tokens to top-level arguments only; the probe " +
		"also seeds no device-to-customer edge, so the call could only read an empty page. The edges it " +
		"reads are swept through entityRelationships and the device rows through devices",
	"device-management.anchorDevices": "its criteria names an anchor kind, an anchor token and an optional " +
		"relationship type as required input FIELDS, and the planner supplies tokens to top-level " +
		"arguments only; it is customerDevices over a customer, an area or an asset, and the rows it " +
		"reads are swept through entityRelationships and devices",
	"device-management.fleetStateSummary": "its target names a fleet target snapshot or a device group as an " +
		"input FIELD, and the planner supplies tokens to top-level arguments only; it stores no row of its " +
		"own, it counts rows the sweep reads elsewhere: the snapshot through fleetTargetSnapshot and " +
		"fleetTargetSnapshotMembers, the devices through devices, and a device's configuration through " +
		"deviceConfiguration",
	"device-management.fleetMeasurementMembers": "its target names a device group, device type or customer " +
		"as an input FIELD, and the planner supplies tokens to top-level arguments only; it stores no row " +
		"of its own, it lists devices the sweep reads elsewhere: the devices through devices, a group's " +
		"edges through entityRelationships, and the device type and customer through their own reads",
	"device-management.commandDispatchSchedule": "a pre-flight decision about a command the CALLER is " +
		"about to send; it needs a commandKey from the device's own vocabulary, which is a choice, not a " +
		"token. The window it reads is swept through maintenanceWindowOpening",
	"device-management.deviceConstantsPage": "an authoring preview's read: it takes the constant NAMES " +
		"a draft formula reads as device.name, which are the author's choice, not a stored token, and " +
		"answers only the numbers device metadata holds under them. The metadata itself is swept " +
		"through devices",

	// The two below are exempt because their argument is a GUESS, and a guess that
	// misses does not fail quietly — `geoFenceSetSnapshot(version:)` on an unknown
	// version is an error BY DESIGN, so the sweep would report the platform working
	// exactly as specified as an upgrade defect. Nothing is lost: currentGeoFenceSet
	// and currentGeoFenceSetManifest reach the SAME hydration path (the one the
	// geometry archive broke) with no version to guess at.
	"device-management.geoFenceSetSnapshot": "takes a fence-set VERSION, and an unknown one is an " +
		"error by design; currentGeoFenceSet reaches the same hydration with nothing to guess",
	"dashboard-management.publishedDashboard": "answers NOT_PUBLISHED, by design, for a dashboard " +
		"whose published pointer was never set; every dashboard seeded by a release that predates " +
		"the pointer is exactly that, so the refusal is the platform working. dashboardVersion " +
		"reaches the same stored snapshots",
	"notification-management.smsPreview": "returns null with SMS Preview off. TestSMSPreviewOnTheWire checks another tenant and a customer-scoped reader.",
	"notification-management.boardReport": "takes a report's token, and the seeded tenant has none: " +
		"board reports are off unless the deployment lists the tenant in DC_BOARD_REPORT_TENANTS. " +
		"boardReports reaches the same rows and is swept",
	"notification-management.boardReportRuns": "takes a report's token, for the reason boardReport is " +
		"exempt",
	"device-management.geoFenceSetManifest": "takes a fence-set VERSION, for the reason " +
		"geoFenceSetSnapshot is exempt; currentGeoFenceSetManifest covers the same path",

	// 🔴 A PERMISSION REFUSAL IS NOT A FINDING, and this door produces one every time.
	// Its schema says so in as many words: it requires `command:claim`, which is
	// system-tier, so it is reachable only by a service or identity token and never by
	// the tenant user this probe deliberately runs as. The refusal is the platform
	// working. Left un-exempt it would fail every drill for a reason that has nothing
	// to do with an upgrade — the cried wolf that teaches everyone to read past a red.
	"command-delivery.drainableCommands": "requires the system-tier command:claim authority, which the " +
		"tenant administrator this probe runs as deliberately does not hold; the refusal is correct behaviour",

	// user-management joined the sweep when the table gained the tenant's own roles and
	// invitations. Two of its doors are system-tier by their own documentation, and two
	// take a value the sweep does not hold.
	"user-management.tenantGovernance": "requires tenant:read, an instance-level authority its schema " +
		"says tenant users do not hold; the refusal to the tenant administrator this probe runs as is " +
		"correct behaviour. It is read by the enforcing services over a service token",
	"device-management.controlAdmissionReadinessEvidence": "requires user-management's readiness evidence credential",
	"command-delivery.controlAdmissionReadinessEvidence":  "requires user-management's readiness evidence credential",
	"update-management.controlAdmissionReadinessEvidence": "requires user-management's readiness evidence credential",
	"user-management.tenantControlAdmissionPolicy": "answers only command-delivery's and device-management's " +
		"service tokens (tenant:read on the service plane), the two areas that enforce the policy, and " +
		"refuses a user token, a tenant administrator's included; the policy rows are read back by the " +
		"store's own tests and through the admin plane's control admission policy",
	"device-management.commandControlEvidence": "answers only command-delivery's service token, which asks " +
		"for the claim evidence of the devices and command points it is about to enqueue or dispatch, and " +
		"refuses a user token; its input names those points, a value only a command in flight supplies, and " +
		"the claims it evaluates are read back through the control claims themselves",
	"device-management.commandControlFloor": "answers only command-delivery's service token, which reads " +
		"the tenant's claim floor to record dispatch evidence, and refuses a user token, a tenant " +
		"administrator's included; the claim heads it reads are read back through the control claims they summarise",
	"user-management.tenantAgentActuationStates": "requires a service token with the system-tier tenant:read; " +
		"the owner query is exercised over service claims in user-management's GraphQL tests",
	"user-management.tenantAdmissions": "requires a service token with the system-tier tenant:read, as " +
		"tenantTokens does; the query is exercised over service claims in user-management's GraphQL tests",
	"user-management.tenantTokens": "requires the system-tier tenant:read, for the reason tenantGovernance " +
		"is exempt: a tenant user, even one with every tenant authority, cannot list tenants",
	"user-management.agentActuationDecision": "answers only an AI agent's token, one that carries a " +
		"proposal authority (which only an act:* OAuth grant or an agent service account's mint derives), " +
		"and refuses a tenant administrator's console token by design; the policy rows it reads are swept " +
		"through agentPolicy and seeded by the agent-policy entity",
	"device-management.previewBuildingPublication": "Requires the separate room fence Preview and a live edit timestamp. The probe binds no room fences.",
	"device-management.previewDelegatedAlarmAck": "requires alarms visible under a selected customer and the " +
		"staged alarm:propose-delegated-ack grant. The probe cannot hold that grant and raises no alarms.",
	"device-management.delegatedAlarmAckReceipt": "reads the caller's own submission by token under the staged " +
		"alarm:propose-delegated-ack grant. The probe can neither submit nor read a receipt.",
	"device-management.delegatedAlarmAckReceipts": "lists only the selected customer membership's submissions. " +
		"The probe cannot hold the staged alarm:propose-delegated-ack grant required to list them.",
	"device-management.delegatedAlarmAckForReview": "requires a submission by another person and a scoped " +
		"reviewer with the staged alarm:review-delegated-ack grant. The probe has neither.",
	"user-management.alarmOwnerSession":    alarmOwnersOff,
	"user-management.alarmOwnerCandidates": alarmOwnersOff,
	"user-management.alarmOwnerMembers":    alarmOwnersOff,
	"user-management.alarmOwnerTarget":     alarmOwnersOff,
	"user-management.delegatedAlarmAckProposalAuthority": "answers null unless the user-management process " +
		"enables delegated alarm acknowledgement, and then only to a person's own console token holding the " +
		"staged alarm:propose-delegated-ack grant for a customer in its scope, which no role can hold yet; it " +
		"holds no row of its own",
	"user-management.delegatedAlarmAckReviewAuthority": "takes a signed proposer proof and the binding a " +
		"proposal recorded, which only delegatedAlarmAckProposalAuthority issues, with a second person's " +
		"console token holding the staged alarm:review-delegated-ack grant; it holds no row of its own",
	"user-management.agentExecutionDecision": "takes what a stored agent proposal recorded (its proposer, " +
		"client and grant session) and is asked by device-management when a person approves one; it holds no " +
		"row of its own, and the policy rows it reads are swept through agentPolicy",
	"automation.agentProposal": "addressed by a server-generated proposal token, and only an AI " +
		"agent's token can propose an intent, so the sweep holds no token it can defend; the ledger is swept " +
		"through agentProposals",
	"command-delivery.agentProposal": "addressed by a server-generated proposal token, and only an AI " +
		"agent's token can create a command proposal (and only while infrastructure.mcp.commandProposals is " +
		"on), so the sweep holds no token it can defend; the ledger is swept through agentProposals",
	"device-management.agentProposal": "addressed by a server-generated proposal token, and only an AI " +
		"agent's token can create a proposal, so the sweep holds no token it can defend; the ledger is swept " +
		"through agentProposals",
	"device-management.controlAdmission": "takes the device tokens, a point key and an effect's origin class inside " +
		"its input, while the planner supplies seeded tokens only to top-level arguments and invents no string; it " +
		"stores nothing of its own, and the claims it judges are swept through controlClaims",
	"device-management.pendingControlHold": "answers only while enforcement is on and a hold is waiting for " +
		"commands already being sent to finish; this release enforces nothing, so it has no row to read back",
	"device-management.automationReview": "addressed by a server-generated review token from a completed " +
		"recorded-input comparison; the probe seeds neither replay inputs nor review evidence, so it has no token to supply",
	"device-management.automationReviews": "requires a profile token inside its criteria, while the planner " +
		"supplies seeded tokens only to top-level arguments; the probe also seeds no recorded-input comparison evidence",
	"user-management.controlHoldAccess": "Only the device-management service may check the holder against the tenant membership and stamped scope. An administrator probe cannot use that service identity.",
	"user-management.principalStanding": "answers only device-management's own SERVICE token, which asks it under a " +
		"profile lock when a protected profile publishes; every other caller, the tenant administrator this probe runs " +
		"as included, is refused by design. It holds no row of its own: it reads the memberships members already sweeps",
	"user-management.intentReviewStanding": "requires automation's SERVICE token with tenant:read. The probe's tenant " +
		"administrator cannot call it. It checks existing memberships and sign-ins and stores no rows of its own.",
	"user-management.principalSessionStanding": "answers only device-management's own SERVICE token, exactly as " +
		"principalStanding does; every other caller, the tenant administrator this probe runs as included, is refused " +
		"by design. It holds no row of its own: it reads the sign-in records and memberships principalStanding and members already read",
	"user-management.principalIncarnationStanding": "answers only device-management's own SERVICE token, exactly as " +
		"principalStanding does; every other caller, the tenant administrator this probe runs as included, is refused " +
		"by design. It holds no row of its own: it reads the identities and memberships principalStanding and members already read",
	"automation.intentShadowReport":                 "takes a REQUIRED time window (`from`) that no value this tool can defend: a window the probe invents reads a draft intent that never ran and answers an all-zero report, which is a clean sweep that read nothing. It holds no row of its own: it aggregates the intent_events, intent_evaluation_events and intent_plans rows the sweep reads through intent, intentPlans and intentVersions",
	"automation.previewIntent":                      "takes an intent DOCUMENT rather than a stored token, and answers what device-management says about that document's target at the moment it is asked; it holds no row of its own and writes none. The rows it reads are swept through intent, intents and intentVersions",
	"automation.previewIntentActivation":            "takes a token AND a published version and refuses unless the tenant has opted in and the intent has held SHADOW on that version for at least 24 hours with a fresh completed observation; the seed holds only a DRAFT intent and never publishes it, so every value the probe could send answers a refusal and reads nothing. It holds no row of its own and writes none. The rows it reads are swept through intent, intentVersions and intentPlans",
	"device-management.configurationKeyStateDigest": "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it reads devices, attributes, profile versions and group versions, which the sweep reads through their own doors",
	"device-management.configurationKeyStateCounts": "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it counts the desired records and reported configuration of devices the sweep reads through their own doors",
	"automation.outcomeIntents":                     "The probe has no published outcome versions or trial evidence to read.",
	"automation.checkOutcomeIntent":                 "The outcome preview is disabled and the probe has no qualified equipment.",
	"device-management.inspectOutcomeTarget":        "Only the area-bound automation service can inspect an outcome target.",
	"device-management.observeOutcomes":             "Only the automation service may observe retained outcome evidence. The user sweep has no service token.",
	"device-management.configurationKeyState":       "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it pages the rows configurationKeyStateDigest summarizes",
	"device-management.groupTargetsIntersect":       "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it reads the devices and group versions the sweep reads through their own doors",
	"device-management.previewIntentExecution":      "answers only the automation service, so the tenant administrator running this sweep is refused. It owns no rows and reads the same group, device, configuration and claim evidence as the individual queries",
	"device-management.intentPermits":               "answers only the automation service, so the tenant administrator running this sweep is refused. The rows are the permissions intentExecution reads through its own door",
	"device-management.outcomeExecutions":           "The sweep has no frozen outcome review. Only automation can seed the offers covered by the tenant purge drill.",
	"device-management.outcomeStopTargets":          "The sweep starts no outcome permits. These are the open runs from outcomeExecutions.",
	"device-management.outcomePermits":              "Only the automation service may page outcome leases. The user sweep has no service token.",
	"device-management.previewIntentBulkChange":     "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it runs the planner planBulkChange runs, and writes nothing",
	"device-management.bulkChangeGranteeStanding":   "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it asks user-management's principalStanding, which is itself exempt",
	"device-management.intentBulkChangeReadiness":   "answers only a SERVICE token whose subject is the automation service (the intent observation seam); the tenant administrator this probe runs as is refused by design. It holds no row of its own: it reads the database catalog and the orphaned-attribute probe that bulkChangeReadiness also reports",
	"user-management.identityMemberships": "takes the IDENTITY token login returns — a credential, not a " +
		"stored row's token — so the sweep has no value it can defend; me and members are swept",
	"user-management.member": "addressed by email, and a missing one is a NOT_FOUND error by design; " +
		"members is swept and the member-invitation entity reads the same rows back through it",
}
