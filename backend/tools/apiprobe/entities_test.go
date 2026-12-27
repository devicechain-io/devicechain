// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
)

// mutationNames returns the names of the Mutation root fields one served schema file
// declares that start with prefix followed by an upper-case letter ("create" ->
// createDevice), or every Mutation root field when prefix is empty.
//
// 🔴 PARSED, NOT GREPPED. These used to be regexes over the file text, which is a
// claim about FORMATTING: a """description""" can start a line with a word that
// reads like a field, and a ")" inside one ends a signature early. The schemas
// describe every element now, so only the parsed root type says what is declared.
func mutationNames(t *testing.T, path, prefix string) []string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	parsed, err := graphql.ParseSchema(string(body), nil, graphql.UseFieldResolvers())
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	root, ok := parsed.AST().RootOperationTypes["mutation"].(*ast.ObjectTypeDefinition)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range root.Fields {
		rest, found := strings.CutPrefix(f.Name, prefix)
		if !found || (prefix != "" && (rest == "" || !unicode.IsUpper(rune(rest[0])))) {
			continue
		}
		out = append(out, f.Name)
	}
	return out
}

// parsedArea parses one functional area's served tenant-plane schema.
func parsedArea(t *testing.T, area string) *ast.Schema {
	t.Helper()
	parsed, err := graphql.ParseSchema(schemaFor(t, area), nil, graphql.UseFieldResolvers())
	if err != nil {
		t.Fatalf("parse the %s schema: %v", area, err)
	}
	return parsed.AST()
}

// servedSchemas returns every tenant-plane schema file in the tree. The
// identity-token schemas — the admin API and the settings API — are excluded
// deliberately: they are a separate surface with their own principal, and folding
// them into one number would make the coverage claim mean two different things at
// once.
//
// The plane comes from schemaplane rather than from a substring of the filename.
// "settings_schema" contains no "admin" and is nonetheless an identity-token
// surface, so the substring test put it on the wrong side of exactly this
// distinction.
func servedSchemas(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..", "services")
	areas, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}
	var out []string
	for _, a := range areas {
		if !a.IsDir() {
			continue
		}
		dir := filepath.Join(root, a.Name(), "graphql")
		if _, serr := os.Stat(dir); serr != nil {
			continue
		}
		found, cerr := schemaplane.Dir(dir)
		if cerr != nil {
			t.Fatalf("classify %s: %v", dir, cerr)
		}
		for _, s := range found {
			if s.Mount == schemaplane.MountTenant {
				out = append(out, s.Path)
			}
		}
	}
	// A walk that found nothing would make every coverage assertion below vacuous.
	if len(out) == 0 {
		t.Fatalf("no tenant-plane schema found under %s", root)
	}
	sort.Strings(out)
	return out
}

// schemaFor returns the served schema text of one functional area.
func schemaFor(t *testing.T, area string) string {
	t.Helper()
	var body []byte
	for _, s := range servedSchemas(t) {
		if !strings.Contains(s, string(os.PathSeparator)+area+string(os.PathSeparator)) {
			continue
		}
		part, err := os.ReadFile(s)
		if err != nil {
			t.Fatalf("read %s: %v", s, err)
		}
		body = append(body, part...)
	}
	if len(body) == 0 {
		t.Fatalf("no served schema found for area %q", area)
	}
	return string(body)
}

// The denominator in the coverage message is the difference between "5 entities
// pass" and "5 of 26 pass", and only the second tells a reader what a green run
// does not cover. A number typed into a constant drifts the moment somebody adds
// a create mutation, and nothing would fail when it did — so it is measured.
//
// 🔴 RUN THIS WITH -count=1 AFTER TOUCHING A SCHEMA. The files it reads live
// OUTSIDE this module, and Go's test cache does not track them: edit a schema,
// re-run, and a stale PASS is served from cache. That is a general trap in this
// repo, not a quirk of this test.
func TestCoverageDenominatorMatchesTheSchemas(t *testing.T) {
	schemas := servedSchemas(t)
	// A vacuous pass here would look exactly like a thorough one: if the walk
	// found nothing, the count is 0, and 0 != 26 would fail for the wrong
	// reason — or worse, a future refactor could make both sides 0 and agree.
	if len(schemas) < 5 {
		t.Fatalf("found only %d served schema files; the probe is broken, not the constant", len(schemas))
	}

	counted := 0
	perFile := map[string]int{}
	for _, s := range schemas {
		n := len(mutationNames(t, s, "create"))
		if n > 0 {
			perFile[s] = n
			counted += n
		}
	}

	if counted != tenantCreateMutations {
		t.Errorf("tenantCreateMutations = %d, schemas actually declare %d", tenantCreateMutations, counted)
		for f, n := range perFile {
			t.Logf("  %2d  %s", n, f)
		}
	}
}

// The table claims to cover every create mutation, and that claim is what
// `apiprobe coverage` prints. A row short of the denominator is a real gap and
// says so; a row PAST it means the table counts something twice.
func TestTheTableCoversEveryCreateMutation(t *testing.T) {
	declared := declaredCreateMutations(t)
	if len(declared) == 0 {
		t.Fatal("no create mutations were found in the schemas; the probe is broken, not the table")
	}

	// Every phase is the drill: a create that needs a published parent or an uploaded artifact
	// (createUpdateRollout needs both) lives in the after-publish tail and is seeded and
	// verified like any other row.
	covered := map[string]bool{}
	for _, e := range allEntities() {
		covered[e.Mutation] = true
	}
	for name := range declared {
		if reason, ok := unprobedCreates[name]; ok {
			if covered[name] {
				t.Errorf("%s is listed in unprobedCreates (%s) but also has a row; drop one", name, reason)
			}
			continue
		}
		if !covered[name] {
			t.Errorf("%s has no row in the table, so nothing this drill does would notice it break", name)
		}
	}
	for name, reason := range unprobedCreates {
		if !declared[name] {
			t.Errorf("unprobedCreates names %s, which no served schema declares", name)
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("unprobedCreates names %s with no reason", name)
		}
	}

	// 🔴 THE OTHER DIRECTION, which is what the count used to give for free. The check
	// used to be len(entities) == the denominator, which caught a row for a mutation
	// that does not exist as arithmetic. It cannot any more: the table now carries MORE
	// than one row for a mutation on purpose (a static AND a dynamic entity group are
	// two membership mechanisms, not two settings) and rows for tenant writes that are
	// not creates at all. So the claim is checked by NAME instead, in both directions,
	// which is strictly stronger than the count ever was — a typo'd mutation was
	// previously invisible as long as the total still came out right.
	for _, e := range entities {
		if !strings.HasPrefix(e.Mutation, "create") {
			continue
		}
		if !declared[e.Mutation] {
			t.Errorf("entity %q creates via %q, which no served schema declares", e.Name, e.Mutation)
		}
	}
}

// declaredCreateMutations is the set of create-mutation NAMES the served schemas declare.
func declaredCreateMutations(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, s := range servedSchemas(t) {
		for _, m := range mutationNames(t, s, "create") {
			out[m] = true
		}
	}
	return out
}

// Every non-create tenant write in the table must also name something real. These are
// the mutations the create denominator never counted — setFacetKey, setEntityAttribute,
// initiateDeviceClaim — and "26 of 26 create mutations" was true and much narrower than
// it sounded while they sat outside it entirely.
func TestEveryNonCreateWriteNamesAMutationTheSchemasDeclare(t *testing.T) {
	declared := map[string]bool{}
	for _, s := range servedSchemas(t) {
		for _, m := range mutationNames(t, s, "") {
			declared[m] = true
		}
	}
	if len(declared) < 50 {
		t.Fatalf("only %d mutation names were found; the probe is broken, not the table", len(declared))
	}
	for _, e := range allEntities() {
		if !declared[e.Mutation] {
			t.Errorf("entity %q writes via %q, which no served schema declares", e.Name, e.Mutation)
		}
	}
}

// Every entry has to be usable: a mutation, an input type, a read query, a
// selection and a variable builder. A half-filled row would seed nothing and
// verify nothing while still counting toward the coverage number printed to an
// operator.
func TestEveryEntityIsComplete(t *testing.T) {
	if len(entities) == 0 {
		t.Fatal("the coverage table is empty")
	}
	seen := map[string]bool{}
	for _, e := range entities {
		if seen[e.Name] {
			// Names are receipt keys. A duplicate would make verify check one of
			// them twice and the other never, silently.
			t.Errorf("duplicate entity name %q", e.Name)
		}
		seen[e.Name] = true

		if e.Name == "" || e.Area == "" || e.Mutation == "" || e.Input == "" ||
			e.Read == "" || e.Fields == "" || e.Vars == nil {
			t.Errorf("entity %q is incomplete", e.Name)
			continue
		}
		// seed reads the token off the created object to address the read-back.
		// An entity that never selects one would fail on a cluster, at the end
		// of a drill, for a reason visible here in milliseconds.
		//
		// Unless it supplies one: a natural-keyed row (an entity attribute is
		// (entityType, entity, scope, attrKey); a facet key is (memberType, key)) has no
		// token to select, and its receipt key comes from TokenFrom instead. The
		// requirement is that ONE of the two holds — never neither, which would leave
		// the receipt keyed by an empty string and verify looking up nothing.
		if !strings.Contains(e.Fields, "token") && e.TokenFrom == nil {
			t.Errorf("entity %q selects no token and supplies no TokenFrom; its receipt row "+
				"would be keyed by an empty string", e.Name)
		}
		// A criteria-addressed read needs both halves. The type without the value sends
		// a null variable the server rejects; the value without the type is never used.
		if (e.ReadInput == "") != (e.ReadVars == nil) {
			t.Errorf("entity %q sets one of ReadInput/ReadVars without the other", e.Name)
		}
		// 🔴 THE "AN ENVELOPE MUST CARRY A REJECTION" HALF OF THIS CHECK MOVED, AND THE
		// REASON IS THAT IT WAS ASSERTING SOMETHING THE SCHEMA DECIDES. It read: a
		// result envelope is only unwrappable if the refusal beside it is asked for
		// too. That is true of {command, rejection} — a STRUCTURED refusal, which
		// arrives as a null object with a reason next to it — and false of an envelope
		// with no rejection field at all, where a refused create is a GraphQL error and
		// there is nothing beside it to select. Requiring Reject there demands a
		// selection the schema cannot serve.
		//
		// It now lives in documents_test.go as TestAnEnvelopeWithARejectionSelectsIt,
		// which asks the SERVED SCHEMA whether the mutation's return type declares a
		// `rejection` field rather than assuming every envelope does. Derived from the
		// type, not from a rule about envelopes in general.
		//
		// The other direction needs no schema and stays here: selecting a rejection
		// with no envelope to unwrap is incoherent whatever the schema says.
		if e.Wrap == "" && e.Reject != "" {
			t.Errorf("entity %q selects a rejection but has no envelope to unwrap", e.Name)
		}
	}
}

// Bulk has to agree with the mutation's RETURN type. A list decoded as one
// object, or the reverse, fails at the far end of an upgrade drill with a JSON
// error — while the schema said which it was all along.
//
// 🔑 THIS IS WHAT IS LEFT of a longer test that also matched each document's
// names against the schema text: the mutation, the read query, the input type,
// the argument name and the read's argument spelling. Every one of those is now
// checked by documents_test.go with the SERVER'S OWN VALIDATOR, which reads the
// selection set too — something string matching never did, and the reason a
// broken document could ship. Two checks of the same claim is one that can drift
// from the other, so the approximation went and the real rule stayed.
//
// The return type does NOT go with it, because it is not a claim about the
// document at all: the document validates either way. It is a claim about how
// this tool DECODES the response, which no validator can make on its behalf.
//
// Skipped for an envelope: there the created object is nested one level down, so
// the outer return type says nothing about it. No entry is both wrapped and bulk
// today, and the check would silently pass if one were.
func TestBulkAgreesWithTheDeclaredReturnType(t *testing.T) {
	byArea := map[string]*ast.Schema{}
	for _, e := range entities {
		if e.Wrap != "" {
			continue
		}
		schema, ok := byArea[e.Area]
		if !ok {
			schema = parsedArea(t, e.Area)
			byArea[e.Area] = schema
		}
		returns, ok := returnTypeOf(schema, e.Mutation)
		if !ok {
			t.Errorf("entity %q: could not read the return type of %s", e.Name, e.Mutation)
			continue
		}
		if isList := strings.HasPrefix(returns, "["); isList != e.Bulk {
			t.Errorf("entity %q: Bulk=%v but %s returns %s", e.Name, e.Bulk, e.Mutation, returns)
		}
	}
}

// returnTypeOf reads the declared result type of a Mutation field, e.g. "[Device!]!".
func returnTypeOf(s *ast.Schema, field string) (string, bool) {
	f := rootField(s, "mutation", field)
	if f == nil {
		return "", false
	}
	return f.Type.String(), true
}

// 🔑 THE AREA LIST IS A SPECIFICATION, not a printout. The upgrade rig reads it
// to decide which functional areas to DEPLOY, because outbound-connectors is held
// out of the `default` profile — so an empty or short list means the rig
// bootstraps an instance with no route for a row it is about to write, and the
// refusal that follows looks like the API declining rather than like a service
// that was never installed.
//
// The coverage is computed a second way here rather than read back from the same
// helper: a test that took its expectations from the production list would agree
// with any list at all, including an empty one.
func TestTheAreaListCoversEveryEntityExactlyOnce(t *testing.T) {
	got := probeAreas()

	// allEntities, so a publish in an area no create touches is not silently
	// dropped from what the rig deploys.
	want := map[string]bool{}
	for _, e := range allEntities() {
		want[e.Area] = true
	}
	if len(got) != len(want) {
		t.Errorf("probeAreas returned %d areas for %d distinct areas in the table: %v", len(got), len(want), got)
	}
	seen := map[string]bool{}
	for _, a := range got {
		if seen[a] {
			t.Errorf("%q is listed twice; a rig would pass --enable-area for it twice", a)
		}
		seen[a] = true
		if !want[a] {
			t.Errorf("%q is listed but nothing writes to it", a)
		}
	}
	for a := range want {
		if !seen[a] {
			t.Errorf("no entity's area %q is listed, so a rig would not deploy it and every row there would be refused", a)
		}
	}
	if !sort.StringsAreSorted(got) {
		t.Errorf("the area list is not sorted, so its output is not stable between builds: %v", got)
	}
}

// The documents are generated rather than written, so the create and read
// selections cannot drift apart. This pins the generation itself: both must
// carry Fields verbatim, and the create must ask for the entity by the argument
// name the schema uses.
func TestBothDocumentsCarryTheSameSelection(t *testing.T) {
	for _, e := range entities {
		create, read := e.createDoc(), e.readDoc()
		if !strings.Contains(create, e.Fields) {
			t.Errorf("entity %q: the create document does not carry Fields", e.Name)
		}
		if !strings.Contains(read, e.Fields) {
			t.Errorf("entity %q: the read document does not carry Fields", e.Name)
		}
		if !strings.Contains(create, e.arg()+":$req") {
			t.Errorf("entity %q: the create document does not pass $req as %q", e.Name, e.arg())
		}
		if e.Wrap != "" && !strings.Contains(create, e.Wrap+"{"+e.Fields+"}") {
			t.Errorf("entity %q: the envelope does not wrap Fields", e.Name)
		}
	}
}

// Dependencies travel through the state by token, and the table is ORDERED so
// that a producer runs before its consumers. Nothing in the type system enforces
// that: a reordering leaves the consumer reading an EMPTY string out of the map,
// which most creates accept as an absent optional and store as a half-built
// entity — a silent gap in the drill, not a failure.
func TestEveryEntityCanBeBuiltInTableOrder(t *testing.T) {
	st := newState("apiprobe")
	for _, e := range entities {
		vars := e.Vars(st)
		req, ok := vars["req"]
		if !ok {
			t.Errorf("entity %q builds no $req variable", e.Name)
			continue
		}
		for _, field := range referencedTokens(req) {
			if field.value == "" {
				t.Errorf("entity %q reads an empty %q; its producer runs later in the table (or not at all)",
					e.Name, field.name)
			}
		}
		// Stand in for the platform: record the token this entity would have
		// been given, so the entries that depend on it see a non-empty value.
		if e.Record != nil {
			e.Record(st, map[string]any{"token": e.Name + "-token"})
		}
	}
}

type namedValue struct {
	name  string
	value string
}

// referencedTokens returns the create input's *Token fields plus the few that
// name a token without saying so (a relationship's endpoints, a batch's device
// list), which are exactly the fields fed from the state.
func referencedTokens(req any) []namedValue {
	var out []namedValue
	collect := func(m map[string]any) {
		for k, v := range m {
			switch k {
			case "source", "target", "relationshipType":
			default:
				if !strings.HasSuffix(k, "Token") {
					continue
				}
			}
			if s, ok := v.(string); ok {
				out = append(out, namedValue{name: k, value: s})
			}
		}
		if list, ok := m["deviceTokens"].([]any); ok {
			for i, v := range list {
				if s, ok := v.(string); ok {
					out = append(out, namedValue{name: "deviceTokens[" + string(rune('0'+i)) + "]", value: s})
				}
			}
		}
	}

	switch t := req.(type) {
	case map[string]any:
		collect(t)
	case []any:
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				collect(m)
			}
		}
	}
	return out
}

// timestampFieldsThatRoundTrip names selected fields that LOOK like a timestamp and are
// nonetheless safe to compare across an upgrade, with the reason each one is.
//
// 🔴 WHY THIS EXISTS. A server-generated timestamp CANNOT be compared between a create
// response and a read-back, and the reason is not that the field is derived — it is
// stored, and it does not change. What differs is PRECISION: the response carries an
// in-memory time.Time and PostgreSQL stores timestamptz to microseconds, so the value
// handed back was never persisted at the precision it was printed with. Measured on a
// live drill, on publishedAt:
//
//	written: 2026-08-27T17:06:22.615501294Z
//	read:    2026-08-27T17:06:22.615501Z
//
// That reports a healthy instance as MISMATCH — "a migration rewrote data", the most
// alarming code this drill has — on every single run. A check that cries wolf on the
// exact signal it exists to raise is worse than one that is merely narrow.
//
// The three entries below are safe for ONE reason and it is the same reason: nothing in
// the seed sets them and the platform defaults none, so they come back null on both
// sides and the comparison is null == null. That is a property of what the table SEEDS,
// not of the fields, which is exactly why it has to be written down: the day an entry
// starts setting one, the reason stops being true and this list is where somebody
// looks.
var timestampFieldsThatRoundTrip = map[string]string{
	"expiresAt": "null on both sides: no entry sets an expiry on a credential or a " +
		"provisioning profile, and the platform defaults none.",
	"cancelledAt": "null on both sides: nothing cancels a drill batch. The entry's own " +
		"comment says so beside the selection.",
	"startTime": "selected only by alarm-suppression-window, whose interval the probe SENDS as whole " +
		"UTC seconds: there is no sub-microsecond part to lose, so the create response and the stored row " +
		"print the same instant.",
	"endTime":  "selected only by alarm-suppression-window; client-supplied whole UTC seconds, as startTime.",
	"startsAt": "selected only by dashboard-note; client-supplied whole UTC seconds, as startTime.",
	"endsAt":   "selected only by dashboard-note; client-supplied whole UTC seconds, as startTime.",
	"updatedAt": "selected ONLY by semantic-context (TestOnlyTheSemanticContextSelectsUpdatedAt " +
		"holds that), whose presence is judged by it: setSemanticContext answers with the row " +
		"re-read after the write, so the response carries the stored microsecond value.",
}

var timestampLooking = regexp.MustCompile(`(?:At|Time)$`)

// Every timestamp-looking field in any selection must be accounted for. A new one added
// without a reason fails here in microseconds rather than ten minutes into a drill.
func TestEverySelectedTimestampIsAccountedFor(t *testing.T) {
	ident := regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*`)
	seen := map[string]bool{}
	checked := 0

	for _, e := range allEntities() {
		for _, word := range ident.FindAllString(e.Fields, -1) {
			checked++
			if !timestampLooking.MatchString(word) {
				continue
			}
			seen[word] = true
			if _, ok := timestampFieldsThatRoundTrip[word]; !ok {
				t.Errorf("entity %q selects %q, which looks like a timestamp. A server-generated "+
					"one cannot be compared: the create response carries nanoseconds and the row "+
					"stores microseconds, so verify reports MISMATCH on a healthy instance. Either "+
					"drop it from the selection, or add it to timestampFieldsThatRoundTrip with "+
					"the reason it is safe.", e.Name, word)
			}
		}
	}

	// 🔴 A vacuous pass here would look identical to a thorough one: if the selections
	// could not be read, nothing is timestamp-looking and every entity trivially passes.
	if checked < 100 {
		t.Fatalf("only %d field names were examined across %d entities; the test is broken, "+
			"not the table", checked, len(allEntities()))
	}

	// THE COUNTERWEIGHT. An entry for a field nothing selects any more is a standing
	// permission nobody is watching — and it would keep this list looking maintained
	// while covering nothing.
	for field := range timestampFieldsThatRoundTrip {
		if !seen[field] {
			t.Errorf("timestampFieldsThatRoundTrip names %q, which no selection uses; "+
				"delete it while the reason is still known", field)
		}
	}
}
