// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	graphql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
)

// 🔴 THE COUNTERWEIGHT, and the only test here that can tell a working filter
// from one that rejects everything. Pointed at the CURRENT tree, the baseline
// must support every single row: this is the same schema the table was written
// against, so anything skipped is the filter misreading it, not the platform
// missing something.
//
// Without this, a `supports` that always answered no would look like a healthy
// upgrade drill — a receipt with nothing on it, and a verify that passes
// instantly having checked nothing.
//
// 🔴 RUN WITH -count=1 AFTER TOUCHING A SCHEMA: the files live outside this
// module and Go's test cache does not track them.
func TestTheCurrentTreeSupportsEveryEntity(t *testing.T) {
	b, err := loadBaseline(filepath.Join("..", "..", "services"))
	if err != nil {
		t.Fatalf("load the current tree as a baseline: %v", err)
	}
	// 🔑 allEntities(), NOT entities. The publish ops and the after-publish rows are
	// seeded by the same loop and filtered by the same supports(), so a row that only
	// the wider list contains is one this counterweight would never have looked at —
	// and since Requires arrived, a TYPO in one ("propertySchemaX") would make that row
	// skip against the CURRENT release, silently, which is the fail-open this test
	// exists to prevent one level up.
	for _, e := range allEntities() {
		if ok, why := b.supports(e); !ok {
			t.Errorf("the current tree does not support %q: %s", e.Name, why)
		}
	}
}

// The other half of the same claim: a baseline that is genuinely missing
// something must say so. Together with the test above, this pins the filter to
// the schema rather than to a constant answer.
func TestAMissingMutationIsUnsupported(t *testing.T) {
	dir := writeBaseline(t, map[string]string{
		"device-management": `
type Mutation {
    createAsset(request: AssetCreateRequest): Asset!
}
type Query {
    assetsByToken(tokens: [String!]!): [Asset!]!
}
input AssetCreateRequest {
    token: String!
}
type Asset {
    token: String!
}
`,
	})
	b, err := loadBaseline(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	asset, _ := entityNamed("asset")
	if ok, why := b.supports(asset); !ok {
		t.Errorf("asset should be supported by a schema that declares it: %s", why)
	}

	// Everything else in device-management is absent from this stub.
	deviceType, _ := entityNamed("device-type")
	ok, why := b.supports(deviceType)
	if ok {
		t.Error("device-type was supported by a schema that never declares createDeviceType")
	}
	if !strings.Contains(why, "createDeviceType") {
		t.Errorf("the reason does not name what is missing: %q", why)
	}
}

// Each of the three checks has to be able to fail on its own. A `supports` that
// only ever consulted the mutation would pass every test above while letting an
// entity through whose read query or input type is gone — and the seed would
// then be refused mid-run, which is the outcome the filter exists to prevent.
func TestEachHalfOfTheCheckCanFailAlone(t *testing.T) {
	asset, _ := entityNamed("asset")
	const full = `
type Mutation {
    createAsset(request: AssetCreateRequest): Asset!
}
type Query {
    assetsByToken(tokens: [String!]!): [Asset!]!
}
input AssetCreateRequest {
    token: String!
}
type Asset {
    token: String!
}
`
	// Each case RENAMES one declaration, which is how a release lacks it while still
	// being a valid schema (the baseline is parsed, so a dangling reference would be a
	// load error rather than an unsupported row).
	cases := []struct{ name, from, to, wantReason string }{
		{"the mutation is gone", "createAsset(", "createAssetV0(", "createAsset"},
		{"the read query is gone", "assetsByToken(", "assetsByTokenV0(", "assetsByToken"},
		{"the input type is gone", "AssetCreateRequest", "AssetCreateRequestV0", "input AssetCreateRequest"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			planted := strings.ReplaceAll(full, c.from, c.to)
			if planted == full {
				t.Fatal("the plant did not apply, so this case proves nothing")
			}
			b, err := loadBaseline(writeBaseline(t, map[string]string{"device-management": planted}))
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			ok, why := b.supports(asset)
			if ok {
				t.Fatalf("asset was supported with %q renamed", c.from)
			}
			if !strings.Contains(why, c.wantReason) {
				t.Errorf("reason %q does not mention %q", why, c.wantReason)
			}
		})
	}
}

// An area the baseline does not serve at all is unsupported, and says which —
// the shape of a release that predates a whole service.
func TestAnAreaTheBaselineDoesNotServeIsUnsupported(t *testing.T) {
	b, err := loadBaseline(writeBaseline(t, map[string]string{
		"device-management": "type Query { placeholder: String }\n",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	dashboard, _ := entityNamed("dashboard")
	ok, why := b.supports(dashboard)
	if ok {
		t.Error("dashboard was supported by a baseline with no dashboard-management schema")
	}
	if !strings.Contains(why, "dashboard-management") {
		t.Errorf("the reason does not name the missing area: %q", why)
	}
}

// A baseline directory holding no schemas at all would mark every entity
// unsupported — the receipt-with-nothing-on-it failure. Refused where the path
// is still in hand to name, rather than several minutes later as an empty run.
func TestAnEmptyBaselineIsRefused(t *testing.T) {
	_, err := loadBaseline(t.TempDir())
	assertCode(t, err, exitSetup)

	_, err = loadBaseline(filepath.Join(t.TempDir(), "not-there"))
	assertCode(t, err, exitSetup)
}

// The read is matched the way readDoc SPELLS it. A single lookup and a list
// lookup take differently-named arguments, so a baseline serving the other shape
// is unsupported rather than being read with a document that cannot match it.
func TestTheReadArgumentSpellingIsPartOfTheCheck(t *testing.T) {
	b, err := loadBaseline(writeBaseline(t, map[string]string{
		"dashboard-management": `
type Mutation {
    createDashboard(request: DashboardCreateRequest): Dashboard!
}
type Query {
    dashboard(tokens: [String!]!): [Dashboard!]!
}
input DashboardCreateRequest {
    token: String!
}
type Dashboard {
    token: String!
}
`,
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	dashboard, _ := entityNamed("dashboard")
	if ok, _ := b.supports(dashboard); ok {
		t.Error("a list-shaped dashboard query satisfied an entity that reads a single object")
	}
}

// 🔴 THE ENVELOPE ADAPTATION, both ways. `createCommand` returned `Command!` in
// v0.11.0 and returns `CreateCommandResult!` at HEAD, so an entity selecting
// THROUGH `command{…}` cannot be sent to the older release — while the mutation
// name, the argument name and the input type all still match, which is everything
// the rest of `supports` looks at.
//
// The row is adapted rather than skipped, because the envelope is the ONLY thing
// that differs: same input type, same selectable fields, same read query. Skipping
// would cost command-delivery every row it contributes, since its other entity
// does not exist in v0.11.0 at all.
//
// Both directions are asserted because only the pair distinguishes a working
// adaptation from one that answers the same way regardless. Stripping always would
// send HEAD a bare document its own schema refuses; stripping never would put the
// row back where it started. The third and fourth assertions are the ones that
// matter most: adaptation must change the envelope and NOTHING else — not the
// selection, not the input, and never the read document, which no baseline
// difference justifies touching.
func TestAnUnenvelopedBaselineDropsTheEnvelopeRatherThanTheRow(t *testing.T) {
	const enveloped = `
type Mutation {
    createCommand(request: CommandCreateRequest!): CreateCommandResult!
}
type Query {
    commandsByToken(tokens: [String!]!): [Command!]!
}
type CreateCommandResult {
    command: Command
    rejection: CommandRejection
}
type Command {
    token: String!
}
type CommandRejection {
    code: String!
    reason: String!
}
input CommandCreateRequest {
    token: String!
}
`
	// The v0.11.0 shape: same mutation, same argument, same input — the object
	// itself comes back, with no envelope to select through.
	bare := strings.Replace(enveloped,
		"createCommand(request: CommandCreateRequest!): CreateCommandResult!",
		"createCommand(request: CommandCreateRequest!): Command!", 1)
	if bare == enveloped {
		t.Fatal("the fixture edit did not apply, so both cases below are the same schema")
	}

	command, ok := entityNamed("command")
	if !ok {
		t.Fatal("the coverage table has no \"command\" entity, so this test asserts nothing")
	}
	if command.Wrap == "" {
		t.Fatal("the \"command\" entity no longer declares a Wrap, so this test asserts nothing")
	}

	b, err := loadBaseline(writeBaseline(t, map[string]string{"command-delivery": bare}))
	if err != nil {
		t.Fatalf("load the bare baseline: %v", err)
	}
	if ok, why := b.supports(command); !ok {
		t.Fatalf("the bare baseline was refused outright, so nothing is adapted: %s", why)
	}
	adapted := b.adapt(command)
	if adapted.Wrap != "" || adapted.Reject != "" {
		t.Errorf("the envelope survived adaptation (Wrap=%q Reject=%q), so the create still selects a field the baseline's type does not have",
			adapted.Wrap, adapted.Reject)
	}
	if strings.Contains(adapted.createDoc(), command.Wrap+"{") {
		t.Errorf("the adapted create still wraps its selection: %s", adapted.createDoc())
	}
	// The adaptation must not cost the row anything ELSE. Same selection, same
	// input, same read — only the envelope goes.
	if adapted.Fields != command.Fields || adapted.Input != command.Input || adapted.Read != command.Read {
		t.Error("adaptation changed more than the envelope, so the seeded row is not the row the table describes")
	}
	if adapted.readDoc() != command.readDoc() {
		t.Errorf("adaptation changed the READ document, which no baseline difference justifies:\n  %s\n  %s",
			command.readDoc(), adapted.readDoc())
	}

	b, err = loadBaseline(writeBaseline(t, map[string]string{"command-delivery": enveloped}))
	if err != nil {
		t.Fatalf("load the enveloped baseline: %v", err)
	}
	if ok, why := b.supports(command); !ok {
		t.Errorf("an enveloped createCommand was refused: %s", why)
	}
	if got := b.adapt(command); got.Wrap != command.Wrap || got.Reject != command.Reject {
		t.Errorf("an enveloped baseline had its envelope stripped anyway (Wrap=%q Reject=%q), so the adaptation fires on everything and the HEAD path is dead",
			got.Wrap, got.Reject)
	}
}

// A nil baseline is a seed against the current release, which must write the table
// exactly as written — an adaptation there would silently change what a fresh
// install is verified against.
func TestNoBaselineAdaptsNothing(t *testing.T) {
	var b *baseline
	for _, e := range entities {
		if got := b.adapt(e); got.Wrap != e.Wrap || got.Reject != e.Reject {
			t.Errorf("entity %q was adapted with no baseline in hand", e.Name)
		}
	}
}

// 🔴 THE COUNTERWEIGHT for adapt, matching the one supports already has: pointed
// at the CURRENT tree, nothing may be adapted. The table is written against these
// schemas, so an entity that loses its envelope here is the detector misreading
// the tree — and it would seed a document HEAD refuses, reported as the platform
// declining a row it has always accepted.
func TestTheCurrentTreeAdaptsNothing(t *testing.T) {
	b, err := loadBaseline(filepath.Join("..", "..", "services"))
	if err != nil {
		t.Fatalf("load the current tree as a baseline: %v", err)
	}
	wrapped := 0
	for _, e := range entities {
		if e.Wrap != "" {
			wrapped++
		}
		if got := b.adapt(e); got.Wrap != e.Wrap || got.Reject != e.Reject {
			t.Errorf("entity %q lost its envelope against the tree its own selection was written from", e.Name)
		}
	}
	// Without an enveloped entity in the table the loop above passes vacuously,
	// and would keep passing if adapt were changed to strip everything.
	if wrapped == 0 {
		t.Fatal("no entity in the table declares a Wrap, so this test asserts nothing")
	}
}

// A bulk entry names its type inside brackets, and only the bare name is ever
// declared. Getting this wrong would make every bulk row unsupported against
// every baseline — a silent halving of the drill on the rows that carry more
// than one object each.
func TestABulkInputResolvesToItsBareTypeName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"AssetCreateRequest!", "AssetCreateRequest"},
		{"[EntityRelationshipCreateRequest!]!", "EntityRelationshipCreateRequest"},
		{"DeviceBulkCreateRequest!", "DeviceBulkCreateRequest"},
	} {
		if got := inputTypeName(c.in); got != c.want {
			t.Errorf("inputTypeName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The identity-token schemas are excluded, so an entity declared ONLY on one of
// them is not treated as available on the tenant plane the probe writes through.
// The fixture uses the real filename convention: the classifier resolves a mount
// from the exact name, so `admin.graphql` is not a schema this platform serves and
// is refused rather than silently read as one.
func TestAdminSchemasDoNotCount(t *testing.T) {
	dir := t.TempDir()
	area := filepath.Join(dir, "device-management", "graphql")
	if err := os.MkdirAll(area, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `
type Mutation {
    createAsset(request: AssetCreateRequest): Asset!
}
type Query {
    assetsByToken(tokens: [String!]!): [Asset!]!
}
input AssetCreateRequest {
    token: String!
}
`
	if err := os.WriteFile(filepath.Join(area, "admin_schema.graphql"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(area, "schema.graphql"), []byte("type Query { placeholder: String }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := loadBaseline(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	asset, _ := entityNamed("asset")
	if ok, _ := b.supports(asset); ok {
		t.Error("an entity declared only in an admin schema was treated as available on the tenant plane")
	}
}

// 🔑 THE SKIP THAT MUST NOT BE A SKIP. An entity whose token later rows
// reference cannot be dropped: the dependents would send an empty token and be
// refused for a reason that names them rather than the hole. Both entities the
// v0.11.0 baseline actually drops — geo-fence and command-batch — are leaves,
// and this pins that property rather than leaving it to have been true once.
func TestTheEntitiesAV011BaselineDropsAreLeaves(t *testing.T) {
	for _, name := range []string{"geo-fence", "command-batch"} {
		e, ok := entityNamed(name)
		if !ok {
			t.Errorf("no entity %q", name)
			continue
		}
		if e.Record != nil {
			t.Errorf("%q feeds the shared state, so a baseline that cannot express it cannot skip it either — "+
				"the seed must refuse instead, and this drill would stop working against v0.11.0", name)
		}
	}
}

// ---------------------------------------------------------------------------
// plan — what a seed does with an entity the baseline cannot express
// ---------------------------------------------------------------------------

// No baseline means no filtering: a seed against the current release writes the
// whole table. A `plan` that filtered anyway would silently shrink every fresh
// install's coverage, and the receipt would still look complete.
//
// The one exception is a row the build under test withholds by design, and that set is
// pinned by name: a Withheld added anywhere else, or left behind once the write is
// available again, fails here rather than quietly shrinking the sweep.
func TestWithNoBaselineEverythingIsWritten(t *testing.T) {
	withheld := map[string]bool{"device-replacement": true}
	for _, e := range entities {
		write, why, err := plan(e, nil)
		if withheld[e.Name] {
			if write || err != nil || !strings.Contains(why, e.Withheld) || e.Withheld == "" {
				t.Errorf("plan(%q, nil) = %v, %q, %v; want it skipped as withheld", e.Name, write, why, err)
			}
			continue
		}
		if !write || err != nil || why != "" {
			t.Errorf("plan(%q, nil) = %v, %q, %v; want everything written", e.Name, write, why, err)
		}
	}
	for _, e := range allEntities() {
		if e.Withheld != "" && !withheld[e.Name] {
			t.Errorf("%s is withheld but not in this test's set", e.Name)
		}
		if (e.Withheld != "") != (e.WithheldSince != "") {
			t.Errorf("%s: Withheld and WithheldSince must be set together", e.Name)
		}
	}
}

// A drill from v1.18 still writes the replacement; one from a release that already asks
// for a confirmation skips it by name, because that release refuses the seed too.
func TestAWithheldRowIsWrittenOnlyBeforeTheReleaseThatRefusesIt(t *testing.T) {
	e, ok := entityNamed("device-replacement")
	if !ok {
		t.Fatal("no device-replacement entity")
	}
	old := `
type Mutation { replaceDevice(request: DeviceReplaceRequest!): DeviceReplaceResult! }
type Query { deviceReplacements(criteria: DeviceReplacementSearchCriteria!): DeviceReplaceResult! }
type DeviceReplaceResult { replacement: String }
input DeviceReplacementSearchCriteria { device: String }
input DeviceReplaceRequest { deviceToken: String! }
`
	current := strings.Replace(old, "deviceToken: String!", "deviceToken: String! confirmation: String", 1)
	for _, c := range []struct {
		name, sdl string
		write     bool
	}{{"v1.18", old, true}, {"v2.0", current, false}} {
		b, err := loadBaseline(writeBaseline(t, map[string]string{"device-management": c.sdl}))
		if err != nil {
			t.Fatalf("%s: load: %v", c.name, err)
		}
		write, why, err := plan(e, b)
		if err != nil || write != c.write || (!c.write && !strings.Contains(why, e.Withheld)) {
			t.Errorf("%s: plan = %v, %q, %v; want write=%v", c.name, write, why, err, c.write)
		}
	}
}

// A leaf the baseline cannot express is SKIPPED — not an error, because there is
// nothing downstream to break and an old release genuinely could not hold it.
func TestAnUnsupportedLeafIsSkipped(t *testing.T) {
	b, err := loadBaseline(writeBaseline(t, map[string]string{
		"device-management": "type Query { placeholder: String }\n",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	geo, ok := entityNamed("geo-fence")
	if !ok {
		t.Fatal("no geo-fence entity")
	}
	write, why, err := plan(geo, b)
	if err != nil {
		t.Errorf("skipping a leaf was an error: %v", err)
	}
	if write {
		t.Error("an entity the baseline cannot express was written anyway")
	}
	if why == "" {
		t.Error("the skip carries no reason, so the seed would print a bare name")
	}
}

// 🔴 THE ONE THAT IS NOT A SKIP. An entity other rows depend on cannot be
// dropped: the dependents would send an empty token and be refused for a reason
// that names THEM, several rows after the decision that caused it. The run has
// to stop where the cause is still in hand.
func TestAnUnsupportedDEPENDENCYIsRefusedRatherThanSkipped(t *testing.T) {
	b, err := loadBaseline(writeBaseline(t, map[string]string{
		"device-management": "type Query { placeholder: String }\n",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// device-type publishes its token for device to adopt.
	deviceType, ok := entityNamed("device-type")
	if !ok {
		t.Fatal("no device-type entity")
	}
	if deviceType.Record == nil {
		t.Fatal("device-type no longer feeds the state; this test is aimed at the wrong entity")
	}
	write, _, err := plan(deviceType, b)
	if write {
		t.Error("an unsupported dependency was written anyway")
	}
	assertCode(t, err, exitSetup)
	if err == nil || !strings.Contains(err.Error(), "later entities reference it") {
		t.Errorf("the message does not say why this one cannot simply be skipped: %v", err)
	}
}

// olderRelease builds the stand-in for a release that predates a feature: the CURRENT
// parsed tree with exactly the named input/object fields and root fields (doors) removed.
// It fails the test if either list matched nothing, because a stand-in that no longer
// stands in for anything turns every assertion made against it into "the current tree
// supports everything".
func olderRelease(t *testing.T, newFields, doors map[string]bool) *baseline {
	t.Helper()
	b, err := loadBaseline(filepath.Join("..", "..", "services"))
	if err != nil {
		t.Fatalf("load the current tree: %v", err)
	}
	dm := b.schemas["device-management"]
	if dm == nil {
		t.Fatal("the current tree serves no device-management schema")
	}
	var droppedFields, droppedDoors int
	for _, nt := range dm.Types {
		switch typ := nt.(type) {
		case *ast.InputObject:
			kept := typ.Values[:0]
			for _, v := range typ.Values {
				if newFields[v.Name.Name] {
					droppedFields++
					continue
				}
				kept = append(kept, v)
			}
			typ.Values = kept
		case *ast.ObjectTypeDefinition:
			kept := typ.Fields[:0]
			for _, f := range typ.Fields {
				switch {
				case newFields[f.Name]:
					droppedFields++
				case doors[f.Name]:
					droppedDoors++
				default:
					kept = append(kept, f)
				}
			}
			typ.Fields = kept
		}
	}
	// If the schema is reshaped so these no longer match, this test would silently become
	// "the current tree supports everything", which the test above already says.
	if droppedFields == 0 || droppedDoors != len(doors) {
		t.Fatalf("the stand-in removed %d field(s) and %d of %d door(s); it is no longer "+
			"standing in for a release without them", droppedFields, droppedDoors, len(doors))
	}
	return b
}

// 🔴 THE TEST THAT WOULD HAVE CAUGHT IT, AND DID NOT EXIST. Everything else here
// either points the baseline at the CURRENT tree (where nothing may be skipped) or at
// a two-line stub (where everything is). Neither shape is what a drill actually runs:
// a PREVIOUS RELEASE's schema, which declares the mutation, the read and the input
// type this table names — and not the FIELD a new row sends through them.
//
// That gap is why the asset-property rows reached CI green and died in the upgrade
// drill with `Field "propertySchema" is not defined by type "AssetTypeCreateRequest"`.
// supports() answered yes, because it matches names and the names were all there.
//
// The stand-in is built from the real current schema with exactly the lines a release
// predating this feature would not have: the two field declarations and the four
// version doors. That makes it a faithful older release rather than a hand-written
// fiction that could agree with the code by construction.
//
// It asserts BOTH directions, which is what makes it a control rather than a hope:
// the three field-gated rows are skipped, and every other row in the whole table is
// still supported. A Requires that matched nothing would fail the second half.
func TestAReleaseWithoutTheNewFieldsSkipsExactlyTheRowsThatNeedThem(t *testing.T) {
	// Built on the PARSED tree, not by deleting lines of text: a line filter depends on
	// how the schema is formatted, and a description or an argument list spread over
	// several lines would leave it removing half a declaration. Every other area stays
	// exactly as the current tree serves it (tenant plane only, as loadBaseline reads
	// it): this is a release missing ONE feature, not a tree missing every area, and a
	// row skipped for the wrong reason must not be able to hide behind a missing schema.
	newFields := map[string]bool{"propertySchema": true, "properties": true}
	doors := map[string]bool{"publishAssetType": true, "rollbackAssetType": true,
		"assetTypeVersions": true, "activeAssetTypeVersion": true}
	b := olderRelease(t, newFields, doors)

	wantSkipped := map[string]bool{
		"asset-type-schema":     true,
		"asset-type-version":    true,
		"asset-with-properties": true,
	}
	for _, e := range allEntities() {
		ok, why := b.supports(e)
		if wantSkipped[e.Name] {
			if ok {
				t.Errorf("%q is supported by a baseline that lacks the field it sends; "+
					"the seed would be REFUSED by the server instead of skipping the row", e.Name)
			}
			// A skipped row must also be SKIPPABLE. plan() refuses rather than skips a row
			// other rows read a token from, so a Requires on a recorded row turns the
			// escape hatch into a hard failure — the exact shape this is here to avoid.
			write, reason, err := plan(e, b)
			if err != nil {
				t.Errorf("%q could not be skipped: %v", e.Name, err)
			}
			if write {
				t.Errorf("%q was planned for writing despite being unsupported", e.Name)
			}
			if reason == "" {
				t.Errorf("%q skipped with no reason", e.Name)
			}
			continue
		}
		if !ok {
			t.Errorf("%q is skipped by a baseline that only lacks the asset-property "+
				"fields: %s", e.Name, why)
		}
	}
}

// The narrow unit under the test above: the field lookup itself, including the ways a
// text match would say yes when it must say no — a commented-out declaration, a longer
// field name, the name inside a DESCRIPTION, and the field on another type.
func TestDeclaresField(t *testing.T) {
	parsed, err := graphql.ParseSchema(`
type Query { asset: Asset }

input AssetTypeCreateRequest {
    token: String!
    # propertySchema: String  -- mentioned in a comment, not declared
    """
    propertySchema: the version of it (named in a description, not declared)
    """
    propertySchemaVersion: String
}

type Asset {
    token: String!
    properties: String
}
`, nil, graphql.UseFieldResolvers())
	if err != nil {
		t.Fatal(err)
	}
	s := parsed.AST()
	if declaresField(s, "AssetTypeCreateRequest", "propertySchema") {
		t.Error("a commented-out declaration, a description, or a longer field name was read as the field")
	}
	if !declaresField(s, "Asset", "properties") {
		t.Error("a real declaration on a `type` was not found")
	}
	if !declaresField(s, "AssetTypeCreateRequest", "propertySchemaVersion") {
		t.Error("a real declaration on an `input` was not found")
	}
	if declaresField(s, "Asset", "propertySchema") {
		t.Error("a field declared on ANOTHER type was attributed to this one")
	}
	if declaresField(s, "NoSuchType", "properties") {
		t.Error("a type the schema does not declare answered yes")
	}
}

// writeBaseline lays out a throwaway `backend/services`-shaped tree.
func writeBaseline(t *testing.T, schemas map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for area, body := range schemas {
		path := filepath.Join(dir, area, "graphql")
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "schema.graphql"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// 🔴 DESCRIPTIONS ARE PROSE, NOT DECLARATIONS. A """description""" sits between a
// field's opening parenthesis and its first argument, and may itself contain a ")".
// Matched as text, both made a declared mutation read as absent — the row skipped,
// silently — and hid a create's result envelope. Parsed, neither can.
func TestDescriptionsDoNotHideDeclarations(t *testing.T) {
	b, err := loadBaseline(writeBaseline(t, map[string]string{
		"dashboard-management": `
type Mutation {
    """Creates a dashboard (and returns it)."""
    createDashboard(
        """The new dashboard's fields (token, name)."""
        request: DashboardCreateRequest!
    ): Dashboard!
}
type Query {
    """Returns one dashboard (or null)."""
    dashboard(
        """Token of the dashboard (case-sensitive)."""
        token: String!
    ): Dashboard
}
"""Fields for a new dashboard."""
input DashboardCreateRequest {
    """Unique token."""
    token: String!
}
type Dashboard {
    token: String!
}
`,
		"command-delivery": `
type Mutation {
    createCommand(
        """The command (and its target)."""
        request: CommandCreateRequest!
    ): CreateCommandResult!
}
type Query {
    commandsByToken(tokens: [String!]!): [Command!]!
}
type CreateCommandResult {
    """The created command (null when refused)."""
    command: Command
    rejection: CommandRejection
}
type Command { token: String! }
type CommandRejection { code: String! }
input CommandCreateRequest { token: String! }
`,
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	dashboard, _ := entityNamed("dashboard")
	if ok, why := b.supports(dashboard); !ok {
		t.Errorf("a described dashboard schema does not support the dashboard row: %s", why)
	}
	command, _ := entityNamed("command")
	if ok, why := b.supports(command); !ok {
		t.Errorf("a described command schema does not support the command row: %s", why)
	}
	if adapted := b.adapt(command); adapted.Wrap != command.Wrap {
		t.Errorf("the envelope was dropped although the described baseline declares it (Wrap %q -> %q)",
			command.Wrap, adapted.Wrap)
	}
}

// A release that predates the signer registry cannot express the four signer rows, and must skip
// them AS A GROUP: the signer row is a leaf (its token is computed, not recorded), and its
// dependents carry the same Requires, so none is left writing against a registry that is not there.
// Every other row stays supported.
func TestAReleaseWithoutTheSignerRegistrySkipsTheSignerGroupTogether(t *testing.T) {
	b, err := loadBaseline(filepath.Join("..", "..", "services"))
	if err != nil {
		t.Fatalf("load the current tree: %v", err)
	}
	um := b.schemas["update-management"]
	if um == nil {
		t.Fatal("the current tree serves no update-management schema")
	}
	gone := map[string]bool{"registerArtifactSigner": true, "revokeArtifactSigner": true,
		"addArtifactSignature": true, "artifactSigner": true, "artifactSigners": true}
	var dropped int
	for name, nt := range um.Types {
		switch typ := nt.(type) {
		case *ast.ObjectTypeDefinition:
			kept := typ.Fields[:0]
			for _, f := range typ.Fields {
				if gone[f.Name] {
					dropped++
					continue
				}
				kept = append(kept, f)
			}
			typ.Fields = kept
			if name == "ArtifactSigner" {
				typ.Fields = nil // the type itself is new, and so is its keyId
				dropped++
			}
		}
	}
	if dropped != len(gone)+1 {
		t.Fatalf("the stand-in removed %d declaration(s), want %d; it no longer stands in for a release without the registry",
			dropped, len(gone)+1)
	}

	group := map[string]bool{"artifact-signer": true, "artifact-available-signature": true,
		"artifact-signed": true, "artifact-signature": true}
	seen := 0
	for _, e := range allEntities() {
		write, reason, err := plan(e, b)
		if group[e.Name] {
			seen++
			if err != nil {
				t.Errorf("%q could not be skipped: %v", e.Name, err)
			}
			if write || reason == "" {
				t.Errorf("%q: write=%v reason=%q; want skipped with a reason", e.Name, write, reason)
			}
			if e.Record != nil {
				t.Errorf("%q feeds the shared state, so a baseline cannot skip it", e.Name)
			}
			continue
		}
		if err != nil || (!write && !b.withholds(e)) {
			t.Errorf("%q is not written by a release that only lacks the signer registry: write=%v err=%v", e.Name, write, err)
		}
	}
	if seen != len(group) {
		t.Fatalf("saw %d of the %d signer rows", seen, len(group))
	}
}

// The token the dependents compute is the one the platform derives: "signer-" plus the first 16
// hex digits of the SHA-256 of the key's SPKI DER.
func TestTheComputedSignerTokenIsTheKeyIdPrefix(t *testing.T) {
	tok := probeSignerToken()
	if !strings.HasPrefix(tok, "signer-") || len(tok) != len("signer-")+16 {
		t.Fatalf("unexpected signer token %q", tok)
	}
}

// The same control for the maintenance-window group: a release that predates windows and
// command impact has the create mutations' names and the device type and command definition
// inputs, but not the fields the three new rows send through them. Exactly those rows must
// be skipped — as a group, each skippable — and everything else must still be supported.
func TestAReleaseWithoutMaintenanceWindowsSkipsExactlyTheWindowGroup(t *testing.T) {
	newFields := map[string]bool{"maintenanceWindowToken": true, "maintenanceWindow": true, "impact": true}
	doors := map[string]bool{"createMaintenanceWindow": true, "updateMaintenanceWindow": true,
		"deleteMaintenanceWindow": true, "maintenanceWindowsById": true,
		"maintenanceWindowsByToken": true, "maintenanceWindows": true}
	b := olderRelease(t, newFields, doors)

	wantSkipped := map[string]bool{
		"maintenance-window":            true,
		"device-type-windowed":          true,
		"command-definition-disruptive": true,
	}
	seen := 0
	for _, e := range allEntities() {
		ok, why := b.supports(e)
		if wantSkipped[e.Name] {
			seen++
			if ok {
				t.Errorf("%q is supported by a baseline without maintenance windows; the seed "+
					"would be REFUSED by the server instead of skipping the row", e.Name)
			}
			write, reason, err := plan(e, b)
			if err != nil {
				t.Errorf("%q could not be skipped: %v", e.Name, err)
			}
			if write || reason == "" {
				t.Errorf("%q: planned for writing=%v with reason %q", e.Name, write, reason)
			}
			continue
		}
		if !ok {
			t.Errorf("%q is skipped by a baseline that only lacks maintenance windows: %s", e.Name, why)
		}
	}
	if seen != len(wantSkipped) {
		t.Fatalf("found %d of the %d window rows in the entity table", seen, len(wantSkipped))
	}
}

// A release that predates dashboard sharing cannot express the dashboard-share row, and must skip
// it — and only it — rather than send shareDashboard to a server that refuses it. The row is a
// leaf, so the skip strands nothing; the dashboard it writes onto is still seeded. This is what lets
// the coverage tenant on the new release fill dashboard_shares while the drill still seeds a
// baseline from before sharing existed.
func TestAReleaseWithoutDashboardSharingSkipsExactlyTheShareRow(t *testing.T) {
	b, err := loadBaseline(filepath.Join("..", "..", "services"))
	if err != nil {
		t.Fatalf("load the current tree: %v", err)
	}
	dash := b.schemas["dashboard-management"]
	if dash == nil {
		t.Fatal("the current tree serves no dashboard-management schema")
	}
	var dropped int
	for _, nt := range dash.Types {
		if typ, ok := nt.(*ast.ObjectTypeDefinition); ok {
			kept := typ.Fields[:0]
			for _, f := range typ.Fields {
				if f.Name == "shareDashboard" {
					dropped++
					continue
				}
				kept = append(kept, f)
			}
			typ.Fields = kept
		}
	}
	if dropped != 1 {
		t.Fatalf("the stand-in removed %d shareDashboard declaration(s), want 1; it no longer stands in for a release without sharing", dropped)
	}

	seen := 0
	for _, e := range allEntities() {
		write, reason, err := plan(e, b)
		if e.Name == "dashboard-share" {
			seen++
			if err != nil {
				t.Errorf("%q could not be skipped: %v", e.Name, err)
			}
			if write || reason == "" {
				t.Errorf("%q: write=%v reason=%q; want skipped with a reason", e.Name, write, reason)
			}
			if e.Record != nil {
				t.Errorf("%q feeds the shared state, so a baseline cannot skip it", e.Name)
			}
			continue
		}
		if err != nil || (!write && !b.withholds(e)) {
			t.Errorf("%q is not written by a release that only lacks dashboard sharing: write=%v err=%v", e.Name, write, err)
		}
	}
	if seen != 1 {
		t.Fatalf("saw %d dashboard-share rows, want 1: nothing seeds dashboard_shares", seen)
	}
}

// 🔴 PROVISIONING PROFILES CHANGED INPUT AND RESULT SHAPE TOGETHER. A release before the server
// generated the provision secret takes one the caller chose and returns the profile itself; a
// drill seeds THAT release. The row must therefore send provisionSecret to a baseline whose input
// still declares it, drop the result envelope for it, and do neither for the current release.
func TestTheProvisioningProfileRowFollowsTheBaselinesShape(t *testing.T) {
	const old = `
type Mutation {
    createProvisioningProfile(request: ProvisioningProfileCreateRequest): ProvisioningProfile!
}
type Query {
    provisioningProfilesByToken(tokens: [String!]!): [ProvisioningProfile!]!
}
type ProvisioningProfile {
    token: String!
}
input ProvisioningProfileCreateRequest {
    token: String!
    provisionKey: String!
    provisionSecret: String!
}
`
	current := strings.NewReplacer(
		"provisionSecret: String!\n", "",
		"): ProvisioningProfile!\n}\ntype Query", "): ProvisioningProfileSecretResult!\n}\ntype Query",
		"type ProvisioningProfile {", "type ProvisioningProfileSecretResult {\n    profile: ProvisioningProfile!\n    issuedSecret: String!\n}\ntype ProvisioningProfile {",
	).Replace(old)
	if current == old {
		t.Fatal("the fixture edit did not apply, so both cases below are the same schema")
	}

	row, ok := entityNamed("provisioning-profile")
	if !ok {
		t.Fatal("the coverage table has no \"provisioning-profile\" entity")
	}
	build := func(t *testing.T, sdl string) (entity, map[string]any) {
		t.Helper()
		b, err := loadBaseline(writeBaseline(t, map[string]string{"device-management": sdl}))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if ok, why := b.supports(row); !ok {
			t.Fatalf("the baseline was refused outright: %s", why)
		}
		e := b.adapt(row)
		vars := e.Vars(newState("t"))
		e.BaselineInput(b, e, vars)
		return e, vars["req"].(map[string]any)
	}

	e, req := build(t, old)
	if req["provisionSecret"] == nil {
		t.Error("an older release that requires provisionSecret was sent none")
	}
	if e.Wrap != "" {
		t.Errorf("the older release returns the bare profile, but the row still selects through %q", e.Wrap)
	}

	e, req = build(t, current)
	if _, sent := req["provisionSecret"]; sent {
		t.Error("the current release was sent a provisionSecret its input does not declare")
	}
	if e.Wrap != "profile" {
		t.Errorf("the current release returns {profile, issuedSecret}, but the row selects Wrap=%q", e.Wrap)
	}
}
