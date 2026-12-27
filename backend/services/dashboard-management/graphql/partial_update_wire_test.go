// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
)

// THE WIRE HALF of updateDashboard's partial-update guarantee.
//
// The guarantees split across three layers, and no one of them is sufficient:
//
//   - THE SHAPE OF THE INPUT is only observable here, against the real schema: that
//     `token` is not a member of DashboardUpdateRequest, and — the one this conversion
//     turns on — that `definition` is NULLABLE in the SDL. A model test cannot see
//     either, because both are decisions the schema makes before a resolver runs.
//   - THE THREE STATES REACHING STORAGE live in the model harness
//     (model/partial_update_families_test.go), which drives the real Api against a real
//     database.
//   - THAT THE THREE STATES SURVIVE THE WIRE AT ALL is proved once, generically, in
//     core's graphql.TestOptionalStringCarriesThreeStates. Every field on this input is
//     an OptionalString, so that proof carries here by construction rather than by
//     repetition.
//
// 🔴 WHAT IS DELIBERATELY NOT TESTED HERE: that `request: DashboardUpdateRequest!`
// refuses a null. That is graphql-go's guarantee, not ours, and the Go binding cannot
// even express the alternative — the resolver takes `Request model.DashboardUpdateRequest`
// by value, so a schema declaring the argument nullable would panic in MustParseSchema
// before any test ran. A test for it is a green that no mutant of OUR code can turn red,
// and this arc has now produced three of those; it was written and then deleted rather
// than left as decoration.
//
// 🔴 WHY `definition: String` AND NOT `String!`, WHEN THE COLUMN IS NOT NULL. A non-null
// input field with no default is REQUIRED by validation, which would make the ABSENT
// state — the one that means "leave the definition alone while I rename this" —
// unrepresentable. So the schema admits the null and the MODEL refuses it, which is a
// refusal naming the field rather than a validation error about the document's type. The
// two tests at the bottom are what keep that split from silently reverting: one asserts
// the null reaches the resolver, the other that the resolver refuses it.

const wireDefinitionWithSettings = `{"schemaVersion":3,"title":"Original title","canvas":{"grid":{"columns":12,"minCellSize":56,"gutter":8,"padding":0},"sizing":"fill","breakpoints":{"base":0},"depth":"glass"},"widgets":[],"broadcast":{"scenes":[{"title":"Overview","durationSeconds":12,"transition":"push"}]}}`

const wireDefinition = `{"schemaVersion":1,"widgets":[]}`

// newWireFixture builds a real Api over a throwaway database and a context carrying it
// plus dashboard:write, and returns both so a test can seed and read back around a real
// schema.Exec.
//
// The database comes from sqlitetest.OpenMemory, which names it per call — so a
// repeat of this test in one process (`go test -count=2`) starts empty, and the "#" Go
// appends to a repeated subtest name cannot send sqlite to an on-disk file — and closes
// its pool when the test ends.
func newWireFixture(t *testing.T) (*model.Api, context.Context) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	if err := rdb.RegisterTokenGrammar(db); err != nil {
		t.Fatalf("register token grammar: %v", err)
	}
	if err := db.AutoMigrate(&model.Dashboard{}, &model.DashboardVersion{}, &model.DashboardShare{}, &model.DashboardShareLink{}, &model.DashboardShareLinkAudit{}, &model.DashboardNote{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := withAuthorities(core.WithTenant(context.Background(), "acme"),
		auth.DashboardRead, auth.DashboardWrite)
	return api, context.WithValue(ctx, gqlcore.ContextApiKey, api)
}

func seedWireDashboard(t *testing.T, api *model.Api, ctx context.Context, token string) {
	t.Helper()
	name, description := "Original name", "Original description"
	if _, err := api.CreateDashboard(ctx, &model.DashboardCreateRequest{
		Token: token, Name: &name, Description: &description, Definition: wireDefinition,
	}); err != nil {
		t.Fatalf("seed dashboard: %v", err)
	}
}

const updateDashboardDoc = `mutation($token: String!, $request: DashboardUpdateRequest!) {
  updateDashboard(token: $token, request: $request) { token name description definition }
}`

// execUpdate runs the mutation with the given request map and reports the request errors
// (a nil Path) and resolver errors (a non-nil Path) separately. The distinction is the
// whole point of every test below: "there was an error" is satisfied by a not-found
// whether or not the schema refused anything.
func execUpdate(t *testing.T, ctx context.Context, token string, request map[string]any) (requestErrs, resolverErrs []string) {
	t.Helper()
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(ctx, updateDashboardDoc, "", map[string]any{
		"token": token, "request": request,
	})
	for _, e := range res.Errors {
		if e.Path == nil {
			requestErrs = append(requestErrs, e.Message)
		} else {
			resolverErrs = append(resolverErrs, e.Message)
		}
	}
	return requestErrs, resolverErrs
}

// The token is the mutation's own argument and is deliberately not a member of the update
// input, so naming a second dashboard is UNREPRESENTABLE rather than refused. It also
// closes the defect this conversion was built on: the payload token used to be written
// onto the row, and an empty one — legal, since `token: String!` admits "" — blanked the
// dashboard's token and left it addressable by nothing.
//
// The rejection arrives from the unknown-input-field guard, which makes this a check on
// that guard too: a silently dropped field would tell the caller their update succeeded.
func TestUpdateDashboardInputCannotCarryAToken(t *testing.T) {
	_, ctx := newWireFixture(t)
	reqErrs, _ := execUpdate(t, ctx, "whatever", map[string]any{"token": "moved"})
	if len(reqErrs) == 0 {
		t.Fatal("a `token` on DashboardUpdateRequest reached the resolver instead of being " +
			"refused by the schema — either the field was re-added to the input, or an " +
			"undeclared field is being silently dropped again")
	}
}

// THE COUNTERWEIGHT, and it is what makes the two rejections above mean anything: they
// are only safe while a well-formed partial update still parses, reaches the resolver AND
// lands. Without it, renaming the input or mistyping a field would make both pass for
// exactly the wrong reason — every request rejected, the guarantee "held" vacuously.
//
// It also closes the seam between the wire and storage that neither layer can see alone:
// the request names ONE field, and the two it does not name are read back from the
// DATABASE unchanged. Under the full-replace shape this replaces, that same request
// erased both and returned 200.
func TestUpdateDashboardAppliesAWellFormedPartialRequest(t *testing.T) {
	api, ctx := newWireFixture(t)
	seedWireDashboard(t, api, ctx, "dash-a")

	reqErrs, resErrs := execUpdate(t, ctx, "dash-a", map[string]any{"name": "Renamed"})
	if len(reqErrs) > 0 {
		t.Fatalf("a well-formed partial update was rejected before the resolver: %v", reqErrs)
	}
	if len(resErrs) > 0 {
		t.Fatalf("a well-formed partial update was refused by the resolver: %v", resErrs)
	}

	found, err := api.DashboardsByToken(ctx, []string{"dash-a"})
	if err != nil || len(found) != 1 {
		t.Fatalf("reload: %v (%d rows)", err, len(found))
	}
	if got := found[0].Name.String; got != "Renamed" {
		t.Errorf("name = %q, want %q — the field the caller SENT was not written", got, "Renamed")
	}
	if got := found[0].Description.String; got != "Original description" {
		t.Errorf("description = %q, want %q — an update naming only `name` erased it, which "+
			"is the full replace this conversion removes", got, "Original description")
	}
	if got := string(found[0].Definition); got != wireDefinition {
		t.Errorf("definition = %q, want %q — an update naming only `name` overwrote the "+
			"dashboard's entire content", got, wireDefinition)
	}
}

// 🔴 `definition` IS NULLABLE IN THE SDL, SO AN EXPLICIT NULL REACHES THE RESOLVER.
//
// This is the assertion that keeps someone from "fixing" the input by declaring
// `definition: String!` — which reads like the right thing (the column IS NOT NULL) and
// would silently delete the ABSENT state along with the null, making every rename resend
// the whole document. The refusal belongs to the model, and the test below is its other
// half.
func TestUpdateDashboardAdmitsAnExplicitNullDefinitionToTheResolver(t *testing.T) {
	api, ctx := newWireFixture(t)
	seedWireDashboard(t, api, ctx, "dash-a")

	reqErrs, _ := execUpdate(t, ctx, "dash-a", map[string]any{"definition": nil})
	if len(reqErrs) > 0 {
		t.Fatalf("an explicit null on `definition` was refused by the schema (%v) — the field "+
			"has been declared non-null, which deletes the ABSENT state with it and makes "+
			"every rename resend the whole document", reqErrs)
	}
}

// …and the resolver REFUSES it, naming the field, leaving the row alone. A dashboard with
// no definition is not a thing; folding the null to an empty document would store
// something nothing can render and report success.
func TestUpdateDashboardRefusesAnExplicitNullDefinition(t *testing.T) {
	api, ctx := newWireFixture(t)
	seedWireDashboard(t, api, ctx, "dash-a")

	_, resErrs := execUpdate(t, ctx, "dash-a", map[string]any{
		"name": "Renamed", "definition": nil,
	})
	if len(resErrs) == 0 {
		t.Fatal("an explicit null on `definition` was accepted, leaving a dashboard with no content")
	}
	if !strings.Contains(strings.Join(resErrs, " "), "definition") {
		t.Errorf("the refusal does not name the field the caller can act on: %v", resErrs)
	}

	found, err := api.DashboardsByToken(ctx, []string{"dash-a"})
	if err != nil || len(found) != 1 {
		t.Fatalf("reload: %v (%d rows)", err, len(found))
	}
	if got := found[0].Name.String; got != "Original name" {
		t.Errorf("the refused update still applied the rename (name = %q) — a caller who "+
			"retries starts from a half-applied first attempt", got)
	}
}

// updateDashboardNote is the other update mutation: its input cannot move a note to another
// dashboard or device, an explicit null on a required field reaches the resolver and is refused
// by name, and an update naming only the text leaves both times alone.
func TestUpdateDashboardNoteOverTheWire(t *testing.T) {
	f := newShareFixture(t)
	f.dashboard(t, "acme-tenant", "board", true)
	id := f.note(t, "board", "pump replaced", "")
	ctx := f.person("op@acme.invalid", auth.AlarmWrite)
	update := func(request map[string]any) *gql.Response {
		return exec(ctx, `mutation($id: ID!, $request: DashboardNoteUpdateRequest!) {
			updateDashboardNote(id: $id, request: $request) { text } }`, map[string]any{"id": id, "request": request})
	}
	for _, field := range []string{"dashboardToken", "deviceToken", "author"} {
		if res := update(map[string]any{field: "other"}); len(res.Errors) == 0 || res.Errors[0].Path != nil {
			t.Errorf("%s was not refused by the schema: %v", field, res.Errors)
		}
	}
	for _, field := range []string{"text", "startsAt"} {
		res := update(map[string]any{field: nil})
		if len(res.Errors) != 1 || res.Errors[0].Path == nil || !strings.Contains(res.Errors[0].Message, field) {
			t.Errorf("null %s: got %v, want a refusal by the resolver that names it", field, res.Errors)
		}
	}
	if res := update(map[string]any{"endsAt": "2027-01-02T00:00:00Z"}); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if res := update(map[string]any{"text": "pump swapped"}); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	got := readNotes(t, ctx, `dashboardToken: "board"`).Results
	if len(got) != 1 || got[0].Text != "pump swapped" || got[0].StartsAt != "2027-01-01T00:00:00Z" ||
		got[0].EndsAt == nil || *got[0].EndsAt != "2027-01-02T00:00:00Z" {
		t.Errorf("after a text-only update: %+v", got)
	}
}

// 🔴 THE SCHEMA'S UPDATE SURFACE IS DERIVED, NOT LISTED. Everything above drives ONE
// mutation by name, so a second update mutation added to this service tomorrow would be
// covered by nothing here and the file would stay green. The set is taken from the
// server's own introspection — the same rule the server enforces rather than an
// approximation of it — and anything not covered fails on the day it is added.
func TestEveryUpdateMutationIsCoveredByTheWireTests(t *testing.T) {
	covered := map[string]bool{"updateDashboard": true, "updateDashboardNote": true}

	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	mutationType := schema.Inspect().MutationType()
	if mutationType == nil {
		t.Fatal("the schema declares no Mutation type; this guard is reading nothing")
	}
	fields := mutationType.Fields(&struct{ IncludeDeprecated bool }{})
	if fields == nil || len(*fields) == 0 {
		t.Fatal("the Mutation type reports no fields; this guard is reading nothing")
	}

	found := 0
	for _, f := range *fields {
		if !strings.HasPrefix(f.Name(), "update") {
			continue
		}
		found++
		if !covered[f.Name()] {
			t.Errorf("%s is an update mutation the schema serves, but nothing in this file "+
				"sends it a token, a null request or a well-formed partial one", f.Name())
		}
	}
	// The anti-vacuity control. An introspection call that returned an empty or
	// prefix-less field set would certify everything.
	if found < 1 {
		t.Fatal("no update* mutation was found in the schema; this guard has stopped seeing " +
			"the surface it certifies")
	}
}

func TestUpdateDashboardRefusesV118TitleEditDroppingSettings(t *testing.T) {
	api, ctx := newWireFixture(t)
	name := "Original title"
	const legacyEdit = `{"schemaVersion":3,"title":"Renamed","canvas":{"grid":{"columns":12,"minCellSize":56,"gutter":8,"padding":0},"sizing":"fill","breakpoints":{"base":0}},"widgets":[]}`
	before, err := api.CreateDashboard(ctx, &model.DashboardCreateRequest{
		Token: "dash-a", Name: &name, Definition: wireDefinitionWithSettings,
	})
	if err != nil {
		t.Fatal(err)
	}

	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	response := schema.Exec(ctx, `mutation($request: DashboardUpdateRequest!, $expectedUpdatedAt: String) {
		updateDashboard(token: "dash-a", request: $request, expectedUpdatedAt: $expectedUpdatedAt) { token }
	}`, "", map[string]any{
		"request":           map[string]any{"name": "Renamed", "definition": legacyEdit},
		"expectedUpdatedAt": *gqlcore.FormatTime(before.UpdatedAt),
	})
	if len(response.Errors) != 1 {
		t.Errorf("expected one removal refusal, got %v (data %s)", response.Errors, response.Data)
	} else {
		refusal := response.Errors[0]
		if refusal.Extensions["code"] != "DASHBOARD_SETTING_CLEAR_REQUIRED" ||
			!strings.Contains(refusal.Message, "reload") || !strings.Contains(refusal.Message, "preserve") {
			t.Errorf("expected a typed refusal with reload and preservation guidance, got %+v (%v)", refusal, refusal.Extensions)
		}
	}

	found, err := api.DashboardsByToken(ctx, []string{"dash-a"})
	if err != nil || len(found) != 1 {
		t.Fatalf("reload: %v (%d rows)", err, len(found))
	}
	after := found[0]
	if after.Name != before.Name || string(after.Definition) != string(before.Definition) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("refused write changed draft: name=%q definition=%s updatedAt=%s", after.Name.String, after.Definition, after.UpdatedAt)
	}
}

func TestUpdateDashboardClearSettings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stored     string
		definition string
		clears     []any
		version    string
		wantCode   string
	}{
		{
			name:       "explicitly clears both settings",
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[]}`,
			clears:     []any{"CANVAS_DEPTH", "BROADCAST"}, version: "current",
		},
		{
			name:       "explicitly clears depth and preserves broadcast",
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[],"broadcast":{"scenes":[{"title":"Overview","durationSeconds":12,"transition":"push"}]}}`,
			clears:     []any{"CANVAS_DEPTH"}, version: "current",
		},
		{
			name:       "explicit null without intent",
			definition: `{"schemaVersion":3,"canvas":{"depth":null},"widgets":[],"broadcast":null}`,
			version:    "current", wantCode: "DASHBOARD_SETTING_CLEAR_REQUIRED",
		},
		{
			name:       "naming only one clear does not authorize both",
			definition: `{"schemaVersion":3,"canvas":{"depth":null},"widgets":[],"broadcast":null}`,
			clears:     []any{"BROADCAST"}, version: "current", wantCode: "DASHBOARD_SETTING_CLEAR_REQUIRED",
		},
		{
			name:       "explicit clear needs a timestamp",
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[]}`,
			clears:     []any{"CANVAS_DEPTH", "BROADCAST"}, wantCode: "DASHBOARD_SETTING_CLEAR_REQUIRED",
		},
		{
			name:       "explicit clear needs a matching timestamp",
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[]}`,
			clears:     []any{"CANVAS_DEPTH", "BROADCAST"}, version: "stale", wantCode: "STALE_WRITE",
		},
		{name: "metadata-only update preserves both settings"},
		{
			name:       "legacy empty broadcast and unknown depth are already absent",
			stored:     `{"schemaVersion":3,"canvas":{"depth":"future"},"broadcast":{},"widgets":[]}`,
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[]}`,
			version:    "current",
		},
		{
			name:       "invalid scenes are already absent",
			stored:     `{"schemaVersion":3,"canvas":{},"broadcast":{"scenes":[{"title":"Overview","durationSeconds":12,"transition":"push","widgetIds":null}]},"widgets":[]}`,
			definition: `{"schemaVersion":3,"canvas":{},"widgets":[]}`,
			version:    "current",
		},
		{
			name:       "a malformed replacement cannot hide an implicit clear",
			definition: `{"schemaVersion":3,"canvas":{"depth":false},"broadcast":{"scenes":[]},"widgets":[]}`,
			version:    "current", wantCode: "DASHBOARD_SETTING_CLEAR_REQUIRED",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx := newWireFixture(t)
			name := "Original title"
			stored := tc.stored
			if stored == "" {
				stored = wireDefinitionWithSettings
			}
			before, err := api.CreateDashboard(ctx, &model.DashboardCreateRequest{
				Token: "dash-a", Name: &name, Definition: stored,
			})
			if err != nil {
				t.Fatal(err)
			}

			request := map[string]any{"name": "Renamed"}
			if tc.definition != "" {
				request["definition"] = tc.definition
			}
			var timestamp any
			switch tc.version {
			case "current":
				timestamp = *gqlcore.FormatTime(before.UpdatedAt)
			case "stale":
				timestamp = "2000-01-01T00:00:00Z"
			}
			schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
			var clears any
			if tc.clears != nil {
				clears = tc.clears
			}
			response := schema.Exec(ctx, `mutation($request: DashboardUpdateRequest!, $ts: String, $clears: [DashboardSetting!]) {
				updateDashboard(token: "dash-a", request: $request, expectedUpdatedAt: $ts, clearSettings: $clears) { token }
			}`, "", map[string]any{"request": request, "ts": timestamp, "clears": clears})

			found, err := api.DashboardsByToken(ctx, []string{"dash-a"})
			if err != nil || len(found) != 1 {
				t.Fatalf("reload: %v (%d rows)", err, len(found))
			}
			after := found[0]
			if tc.wantCode != "" {
				if len(response.Errors) != 1 || response.Errors[0].Extensions["code"] != tc.wantCode {
					t.Errorf("expected %s, got %v", tc.wantCode, response.Errors)
				}
				if after.Name != before.Name || string(after.Definition) != string(before.Definition) || !after.UpdatedAt.Equal(before.UpdatedAt) {
					t.Error("refusal changed the draft")
				}
				return
			}
			if len(response.Errors) != 0 {
				t.Fatalf("update refused: %v", response.Errors)
			}
			wantDefinition := tc.definition
			if wantDefinition == "" {
				wantDefinition = wireDefinitionWithSettings
			}
			if after.Name.String != "Renamed" || string(after.Definition) != wantDefinition || !after.UpdatedAt.After(before.UpdatedAt) {
				t.Errorf("unexpected draft after update: name=%q definition=%s updatedAt=%s", after.Name.String, after.Definition, after.UpdatedAt)
			}
		})
	}
}
