// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The six observation-seam queries executed as the automation area executes them: through the
// served schema, as the automation service token, against a real PostgreSQL migrated by the real
// chain, so what is pinned is the served answer (argument parsing, the cursor's round trip,
// nullability, error extensions), not only the model call beneath it. The internal/intentseam
// integration suite covers the statements themselves; TestTheSeamAnswersOnlyTheAutomationService
// covers every refused caller.

type seamExec struct {
	t      *testing.T
	api    *model.Api
	schema *gql.Schema
	ctx    context.Context // the tenant, for the fixture's own writes
	call   context.Context // the tenant, the automation service token and the api
	tenant string
}

func newSeamExec(t *testing.T) *seamExec {
	t.Helper()
	api := newSeamExecApi(t)
	tenant := fmt.Sprintf("seam-exec-%d", time.Now().UnixNano())
	// Fixture writes carry their own human identity, separate from the automation reader.
	ctx := auth.WithClaims(core.WithTenant(context.Background(), tenant),
		&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: "tester"})
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant, Username: "automation",
		Authorities: []string{string(auth.DeviceRead)}}
	claims.Subject = "automation"
	call := context.WithValue(auth.WithClaims(ctx, claims), gqlcore.ContextApiKey, api)
	return &seamExec{t: t, api: api, schema: gql.MustParseSchema(SchemaContent, &SchemaResolver{}),
		ctx: ctx, call: call, tenant: tenant}
}

// newSeamExecApi migrates a database of this test's own (dcintentseamgql), so nothing another
// suite does to its database is visible here. A missing or unreachable PostgreSQL fails.
func newSeamExecApi(t *testing.T) *model.Api {
	t.Helper()
	env := func(name, fallback string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return fallback
	}
	port, err := strconv.Atoi(env("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user, password := env("DC_IT_PGHOST", "localhost"), env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, password, "dcintentseamgql", ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: "dcintentseamgql", FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type:          "postgres95",
			Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": password},
		},
	}
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	t.Cleanup(func() {
		db, err := mgr.Database.DB()
		require.NoError(t, err)
		require.NoError(t, db.Close())
	})
	return model.NewApi(mgr)
}

// fleet seeds, through the real write paths:
//
//	lamp-1..lamp-5  type t-long, profile p-long (dim LONG), zone quay; lamp-1..3 hold dim = 40+i
//	lamp-6          type t-none, no profile, zone quay: declares nothing, holds nothing
//	lamp-7          type t-long, zone east: in neither quay group
//
// and publishes "quay" (zone == quay, 6 members) and "east" (zone == east, 1 member).
func (s *seamExec) fleet() (quay, east int32) {
	s.t.Helper()
	api, ctx := s.api, s.ctx
	_, err := api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: "p-long"})
	require.NoError(s.t, err)
	_, err = api.SetDeviceProfileConfigurationDeclaration(ctx, "p-long", []model.ConfigurationKey{{Key: "dim", ValueType: "LONG"}})
	require.NoError(s.t, err)
	_, err = api.PublishDeviceProfile(ctx, "p-long", nil, nil, "tester")
	require.NoError(s.t, err)
	profile := "p-long"
	_, err = api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "t-long", ProfileToken: &profile})
	require.NoError(s.t, err)
	_, err = api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "t-none"})
	require.NoError(s.t, err)
	attr := func(device, key, valueType, value string) {
		_, err := api.SetEntityAttribute(ctx, &model.EntityAttributeSetRequest{
			EntityType: "device", Entity: device, Scope: "SHARED", AttrKey: key, ValueType: valueType, Value: &value})
		require.NoError(s.t, err, "set %s on %s", key, device)
	}
	device := func(token, typ, zone string) {
		_, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: token, DeviceTypeToken: typ})
		require.NoError(s.t, err, "create %s", token)
		attr(token, "zone", "STRING", zone)
	}
	for i := 1; i <= 5; i++ {
		device(fmt.Sprintf("lamp-%d", i), "t-long", "quay")
	}
	for i := 1; i <= 3; i++ {
		attr(fmt.Sprintf("lamp-%d", i), "dim", "LONG", strconv.Itoa(40+i))
	}
	device("lamp-6", "t-none", "quay")
	device("lamp-7", "t-long", "east")
	group := func(token, selector string) int32 {
		dynamic := "dynamic"
		_, err := api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{
			Token: token, MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
		require.NoError(s.t, err, "create group %s", token)
		v, err := api.PublishEntityGroup(ctx, token, nil, nil, "tester")
		require.NoError(s.t, err, "publish group %s", token)
		return v.Version
	}
	return group("quay", `attr["zone"] == "quay"`), group("east", `attr["zone"] == "east"`)
}

// exec runs one document as the automation service and returns its data and errors.
func (s *seamExec) exec(ctx context.Context, doc string, vars map[string]any) (json.RawMessage, []map[string]any) {
	s.t.Helper()
	res := s.schema.Exec(ctx, doc, "", vars)
	var errs []map[string]any
	for _, e := range res.Errors {
		errs = append(errs, map[string]any{"message": e.Message, "extensions": e.Extensions})
	}
	return res.Data, errs
}

// ok runs one document that must succeed and decodes its data into out.
func (s *seamExec) ok(doc string, vars map[string]any, out any) {
	s.t.Helper()
	data, errs := s.exec(s.call, doc, vars)
	require.Empty(s.t, errs, "%s", doc)
	require.NoError(s.t, json.Unmarshal(data, out))
}

func target(group string, version int32) map[string]any {
	return map[string]any{"groupToken": group, "version": version}
}

const seamPageDoc = `query($t: IntentSeamTargetInput!, $after: String, $limit: Int!) {
  configurationKeyState(target: $t, key: "dim", afterId: $after, limit: $limit) {
    rejected code reason resolvedVersion nextCursor
    rows { deviceId token declaredValueType present valueType valueDigest }
  }
}`

type seamRow struct {
	DeviceId          string
	Token             string
	DeclaredValueType *string
	Present           bool
	ValueType         *string
	ValueDigest       *string
}

type seamPage struct {
	Rejected        bool
	Code            *string
	Reason          *string
	ResolvedVersion int32
	NextCursor      *string
	Rows            []seamRow
}

// walk pages the whole target through the served query, feeding each nextCursor back as afterId.
// A cursor that does not advance, or a device seen twice, fails at once rather than looping.
func (s *seamExec) walk(t map[string]any, limit int) (rows []seamRow, pages int) {
	s.t.Helper()
	var after *string
	seen := map[string]bool{}
	var last int64
	for pages = 1; ; pages++ {
		var out struct{ ConfigurationKeyState seamPage }
		vars := map[string]any{"t": t, "limit": limit}
		if after != nil {
			vars["after"] = *after
		}
		s.ok(seamPageDoc, vars, &out)
		page := out.ConfigurationKeyState
		require.False(s.t, page.Rejected, "page %d rejected: %v", pages, page.Code)
		require.Nil(s.t, page.Code)
		require.Nil(s.t, page.Reason)
		for _, r := range page.Rows {
			require.False(s.t, seen[r.Token], "page %d (afterId %v) repeats %s: the cursor was not honoured", pages, after, r.Token)
			seen[r.Token] = true
			id, err := strconv.ParseInt(r.DeviceId, 10, 64)
			require.NoError(s.t, err)
			require.Greater(s.t, id, last, "rows are not ascending by device id")
			last = id
		}
		rows = append(rows, page.Rows...)
		if page.NextCursor == nil {
			return rows, pages
		}
		require.Len(s.t, page.Rows, limit, "a page that is not full must carry no cursor")
		require.Equal(s.t, page.Rows[len(page.Rows)-1].DeviceId, *page.NextCursor, "the cursor is the last row's device id")
		after = page.NextCursor
		require.Less(s.t, pages, 50, "the walk did not end")
	}
}

func TestIntentSeamQueriesExecuteForTheAutomationService(t *testing.T) {
	s := newSeamExec(t)
	quay, east := s.fleet()

	t.Run("configurationKeyState round-trips its cursor", func(t *testing.T) {
		rows, pages := s.walk(target("quay", quay), 2)
		require.Equal(t, 4, pages, "6 rows at 2 a page: three full pages, each with a cursor, then an empty one")
		require.Len(t, rows, 6)
		byToken := map[string]seamRow{}
		for _, r := range rows {
			byToken[r.Token] = r
		}
		for i := 1; i <= 3; i++ {
			r := byToken[fmt.Sprintf("lamp-%d", i)]
			want, err := intent.ValueDigest("LONG", strconv.Itoa(40+i))
			require.NoError(t, err)
			require.True(t, r.Present, r.Token)
			require.Equal(t, "LONG", deref(r.DeclaredValueType), r.Token)
			require.Equal(t, "LONG", deref(r.ValueType), r.Token)
			require.Equal(t, want, deref(r.ValueDigest), r.Token)
		}
		// Declared, holds nothing: present false, value fields null.
		for _, tok := range []string{"lamp-4", "lamp-5"} {
			r := byToken[tok]
			require.False(t, r.Present, tok)
			require.Equal(t, "LONG", deref(r.DeclaredValueType), tok)
			require.Nil(t, r.ValueType, tok)
			require.Nil(t, r.ValueDigest, tok)
		}
		// No profile: the declaration is null too.
		r := byToken["lamp-6"]
		require.Nil(t, r.DeclaredValueType)
		require.False(t, r.Present)
		require.Nil(t, r.ValueType)
		require.Nil(t, r.ValueDigest)
		// The served pages are the model's pages.
		var direct []intentseam.Row
		var after int64
		for {
			page, err := s.api.ConfigurationKeyState(s.ctx, model.IntentSeamTarget{GroupToken: "quay", Version: quay}, "dim", after, 2)
			require.NoError(t, err)
			direct = append(direct, page.Rows...)
			if page.NextCursor == 0 {
				break
			}
			after = page.NextCursor
		}
		require.Len(t, direct, len(rows))
		for i := range direct {
			require.Equal(t, strconv.FormatInt(direct[i].DeviceID, 10), rows[i].DeviceId)
			require.Equal(t, direct[i].Token, rows[i].Token)
		}
		// A page whose rows run out exactly at the limit still carries a cursor, and the page
		// after it is empty with none.
		all, pages := s.walk(target("quay", quay), 3)
		require.Equal(t, 3, pages)
		require.Len(t, all, 6)
	})

	t.Run("configurationKeyState refuses a malformed cursor", func(t *testing.T) {
		for _, bad := range []string{"0", "-1", "abc", "18446744073709551615"} {
			data, errs := s.exec(s.call, seamPageDoc, map[string]any{"t": target("quay", quay), "after": bad, "limit": 2})
			require.NotEmpty(t, errs, "afterId %q answered %s", bad, data)
		}
		_, errs := s.exec(s.call, seamPageDoc, map[string]any{"t": target("quay", quay), "limit": intentseam.MaxPageRows + 1})
		require.NotEmpty(t, errs, "a limit over the maximum answered")
	})

	t.Run("configurationKeyStateDigest", func(t *testing.T) {
		const doc = `query($t: IntentSeamTargetInput!) {
  configurationKeyStateDigest(target: $t, key: "dim") {
    rejected code reason resolvedVersion memberCount digest presentCount oversizeCount
    declarations { declaredValueType count }
  }
}`
		type digest struct {
			Rejected        bool
			Code, Reason    *string
			ResolvedVersion int32
			MemberCount     int32
			Digest          *string
			PresentCount    int32
			OversizeCount   int32
			Declarations    []struct {
				DeclaredValueType *string
				Count             int32
			}
		}
		var out struct{ ConfigurationKeyStateDigest digest }
		s.ok(doc, map[string]any{"t": target("quay", quay)}, &out)
		d := out.ConfigurationKeyStateDigest
		require.False(t, d.Rejected)
		require.Nil(t, d.Code)
		require.Nil(t, d.Reason)
		require.Equal(t, quay, d.ResolvedVersion)
		require.EqualValues(t, 6, d.MemberCount)
		require.EqualValues(t, 3, d.PresentCount)
		require.Zero(t, d.OversizeCount)
		direct, err := s.api.ConfigurationKeyStateDigest(s.ctx, model.IntentSeamTarget{GroupToken: "quay", Version: quay}, "dim")
		require.NoError(t, err)
		require.NotEmpty(t, direct.Digest)
		require.Equal(t, direct.Digest, deref(d.Digest))
		counts := map[string]int32{}
		for _, c := range d.Declarations {
			k := "<null>"
			if c.DeclaredValueType != nil {
				k = *c.DeclaredValueType
			}
			counts[k] = c.Count
		}
		require.Equal(t, map[string]int32{"LONG": 5, "<null>": 1}, counts)

		// A rejection is an answer, not an error: code and reason set, digest null.
		out = struct{ ConfigurationKeyStateDigest digest }{}
		s.ok(doc, map[string]any{"t": target("no-such-group", 1)}, &out)
		d = out.ConfigurationKeyStateDigest
		require.True(t, d.Rejected)
		require.Equal(t, intentseam.CodeGroupNotFound, deref(d.Code))
		require.NotNil(t, d.Reason)
		require.Nil(t, d.Digest)

		// The digest of a large value is served to the document that selects it, beside the same
		// digest an ordinary read answers.
		note := strings.Repeat("n", 2048)
		_, err = s.api.SetEntityAttribute(s.ctx, &model.EntityAttributeSetRequest{
			EntityType: "device", Entity: "lamp-7", Scope: "SHARED", AttrKey: "note", ValueType: "STRING", Value: &note})
		require.NoError(t, err)
		var large struct {
			ConfigurationKeyStateDigest struct{ Digest, OversizeDigest *string }
		}
		s.ok(`query($t: IntentSeamTargetInput!) {
  configurationKeyStateDigest(target: $t, key: "note", observationBound: 10) { digest oversizeDigest }
}`, map[string]any{"t": target("east", east)}, &large)
		direct, err = s.api.ConfigurationKeyStateDigest(s.ctx, model.IntentSeamTarget{GroupToken: "east", Version: east}, "note")
		require.NoError(t, err)
		require.Equal(t, direct.Digest, deref(large.ConfigurationKeyStateDigest.Digest))
		require.NotEmpty(t, deref(large.ConfigurationKeyStateDigest.OversizeDigest))
		require.Empty(t, d.Declarations)

		// A page of a rejected target is rejected the same way, with no rows and no cursor.
		var page struct{ ConfigurationKeyState seamPage }
		s.ok(seamPageDoc, map[string]any{"t": target("quay", quay+10), "limit": 2}, &page)
		require.True(t, page.ConfigurationKeyState.Rejected)
		require.Equal(t, intentseam.CodeGroupVersionNotFound, deref(page.ConfigurationKeyState.Code))
		require.Empty(t, page.ConfigurationKeyState.Rows)
		require.Nil(t, page.ConfigurationKeyState.NextCursor)
	})

	t.Run("groupTargetsIntersect", func(t *testing.T) {
		const doc = `query($a: IntentSeamTargetInput!, $b: IntentSeamTargetInput!) {
  groupTargetsIntersect(a: $a, b: $b) { rejected code reason intersects overlapCount overlapCountCapped }
}`
		type answer struct {
			Rejected     bool
			Code, Reason *string
			Intersects   *bool
			OverlapCount *int32
			Capped       *bool `json:"overlapCountCapped"`
		}
		for _, tc := range []struct {
			name    string
			a, b    map[string]any
			want    *bool
			overlap int32
			code    string
		}{
			{"a target with itself", target("quay", quay), target("quay", quay), boolPtr(true), 6, ""},
			{"disjoint targets", target("quay", quay), target("east", east), boolPtr(false), 0, ""},
			{"a missing group", target("quay", quay), target("no-such-group", 1), nil, 0, intentseam.CodeGroupNotFound},
		} {
			var out struct{ GroupTargetsIntersect answer }
			s.ok(doc, map[string]any{"a": tc.a, "b": tc.b}, &out)
			got := out.GroupTargetsIntersect
			if tc.code == "" {
				require.False(t, got.Rejected, tc.name)
				require.Nil(t, got.Code, tc.name)
				require.Nil(t, got.Reason, tc.name)
				require.NotNil(t, got.Intersects, tc.name)
				require.Equal(t, *tc.want, *got.Intersects, tc.name)
				require.NotNil(t, got.OverlapCount, tc.name)
				require.Equal(t, tc.overlap, *got.OverlapCount, tc.name)
				require.NotNil(t, got.Capped, tc.name)
				require.False(t, *got.Capped, tc.name)
			} else {
				require.True(t, got.Rejected, tc.name)
				require.Equal(t, tc.code, deref(got.Code), tc.name)
				require.Nil(t, got.Intersects, "%s: a rejected intersection must not answer", tc.name)
				require.Nil(t, got.OverlapCount, "%s: a rejected intersection must not count", tc.name)
				require.Nil(t, got.Capped, tc.name)
			}
		}
	})

	t.Run("previewIntentBulkChange", func(t *testing.T) {
		const doc = `query($tokens: [String!]!) {
  previewIntentBulkChange(kind: "config.set", configSet: {key: "dim", value: "45", valueType: "LONG"}, deviceTokens: $tokens) {
    admittedCount refusedCount requestDigest planDigest contractDigest
    refusalCounts { code count }
  }
}`
		tokens := []string{"lamp-1", "lamp-2", "lamp-6", "no-such-device"}
		var out struct {
			PreviewIntentBulkChange struct {
				AdmittedCount, RefusedCount               int32
				RequestDigest, PlanDigest, ContractDigest string
				RefusalCounts                             []struct {
					Code  string
					Count int32
				}
			}
		}
		// Variables arrive as decoded JSON, so a list is []any, never []string.
		wire := make([]any, len(tokens))
		for i, tok := range tokens {
			wire[i] = tok
		}
		s.ok(doc, map[string]any{"tokens": wire}, &out)
		got := out.PreviewIntentBulkChange
		value, vt := "45", "LONG"
		direct, err := s.api.PreviewIntentBulkChange(s.ctx, model.FleetKindConfigSet,
			&model.FleetConfigSetIntent{Key: "dim", Value: &value, ValueType: vt}, tokens)
		require.NoError(t, err)
		require.EqualValues(t, direct.Admitted, got.AdmittedCount)
		require.EqualValues(t, direct.Refused, got.RefusedCount)
		require.Equal(t, direct.PlanDigest, got.PlanDigest)
		require.Equal(t, direct.RequestDigest, got.RequestDigest)
		require.NotEmpty(t, direct.ContractDigest, "the plan carries the contract it was planned under")
		require.Equal(t, direct.ContractDigest, got.ContractDigest)
		require.EqualValues(t, len(tokens), got.AdmittedCount+got.RefusedCount)
		// The planner refuses only a target it cannot find (or a repeat): lamp-6, which declares
		// nothing, is admitted, and the unknown token is the one refusal.
		require.EqualValues(t, 3, got.AdmittedCount)
		require.EqualValues(t, 1, got.RefusedCount)
		type refusalCount struct {
			Code  string
			Count int32
		}
		var served []refusalCount
		for _, c := range got.RefusalCounts {
			served = append(served, refusalCount{c.Code, c.Count})
		}
		require.Equal(t, []refusalCount{{model.FleetLineTargetNotFound, 1}}, served, "the whole refusal-count collection")
		require.Equal(t, map[string]int{model.FleetLineTargetNotFound: 1}, direct.RefusalCounts)
		require.NotEmpty(t, got.PlanDigest)
	})

	t.Run("bulkChangeGranteeStanding answers null with no checker", func(t *testing.T) {
		const doc = `query { bulkChangeGranteeStanding(principal: "ada@example.com") { qualifies } }`
		var out struct {
			BulkChangeGranteeStanding struct{ Qualifies *bool }
		}
		s.ok(doc, nil, &out)
		require.Nil(t, s.api.PrincipalStanding, "this fixture wires no standing checker")
		require.Nil(t, out.BulkChangeGranteeStanding.Qualifies, "no checker is no answer, never yes or no")
		_, errs := s.exec(s.call, `query { bulkChangeGranteeStanding(principal: "  ") { qualifies } }`, nil)
		require.NotEmpty(t, errs, "a standing question about nobody answered")
	})

	t.Run("bulkChangeGranteeStanding answers the checker's yes and no", func(t *testing.T) {
		const doc = `query { bulkChangeGranteeStanding(principal: "ada@example.com") { qualifies } }`
		t.Cleanup(func() { s.api.PrincipalStanding = nil })
		for _, qualifies := range []bool{true, false} {
			checker := &fixedStanding{answer: map[string]bool{"ada@example.com": qualifies}}
			s.api.PrincipalStanding = checker
			data, errs := s.exec(s.call, doc, nil)
			require.Empty(t, errs)
			require.JSONEq(t, fmt.Sprintf(`{"bulkChangeGranteeStanding":{"qualifies":%t}}`, qualifies), string(data))
			require.Equal(t, []string{"ada@example.com"}, checker.asked, "the checker is asked about the principal named")
		}
	})

	t.Run("intentBulkChangeReadiness", func(t *testing.T) {
		data, errs := s.exec(s.call, readinessDoc, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"intentBulkChangeReadiness":{"ready":true}}`, string(data),
			"the migrated chain installs the guard and the tenant has no orphans")
	})
}

const readinessDoc = `query { intentBulkChangeReadiness { ready } }`

// fixedStanding is a standing checker that answers a fixed map and records who it was asked about.
type fixedStanding struct {
	answer map[string]bool
	asked  []string
}

func (f *fixedStanding) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	f.asked = principals
	return f.answer, nil
}

// A device deleted by a previous-release pod, which removed the device row without the device's
// attribute rows, leaves those rows orphaned; the start gate refuses to post over them, so the
// served readiness answer for that tenant is false while every other tenant stays true. A call
// whose facts cannot be read (here, one that reached the resolver without a tenant, which the
// tenant callback refuses on the orphan probe) is null with no error: neither ready nor not.
func TestIntentReadinessServedAnswersAfterAnOldPodsDelete(t *testing.T) {
	orphaned, bystander := newSeamExec(t), newSeamExec(t)
	orphaned.fleet()
	bystander.fleet()
	for _, s := range []*seamExec{orphaned, bystander} {
		data, errs := s.exec(s.call, readinessDoc, nil)
		require.Empty(t, errs)
		require.JSONEq(t, `{"intentBulkChangeReadiness":{"ready":true}}`, string(data), "%s before the delete", s.tenant)
	}

	// The previous release's device delete: the row goes, its attribute rows stay. It is marked as
	// a protocol writer, as every fixture write in these suites is; it touches only the device row.
	err := orphaned.api.RDB.Database.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('devicechain.attr_protocol', '1', true)").Error; err != nil {
			return err
		}
		return tx.Exec(`DELETE FROM "device-management".devices WHERE tenant_id = ? AND token = ?`, orphaned.tenant, "lamp-1").Error
	})
	require.NoError(t, err)
	var left int64
	require.NoError(t, orphaned.api.RDB.Database.Raw(`SELECT count(*) FROM "device-management".entity_attributes
 WHERE tenant_id = ? AND entity_type = 'device' AND NOT EXISTS (SELECT 1 FROM "device-management".devices d WHERE d.id = entity_id)`,
		orphaned.tenant).Scan(&left).Error)
	require.Positive(t, left, "the fixture must leave orphaned attribute rows for this test to mean anything")

	data, errs := orphaned.exec(orphaned.call, readinessDoc, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"intentBulkChangeReadiness":{"ready":false}}`, string(data), "the tenant holding the orphans")
	data, errs = bystander.exec(bystander.call, readinessDoc, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"intentBulkChangeReadiness":{"ready":true}}`, string(data), "another tenant is not answered by those orphans")

	claims, ok := auth.ClaimsFromContext(orphaned.call)
	require.True(t, ok)
	tenantless := context.WithValue(auth.WithClaims(context.Background(), claims), gqlcore.ContextApiKey, orphaned.api)
	data, errs = orphaned.exec(tenantless, readinessDoc, nil)
	require.Empty(t, errs, "facts that cannot be read are no answer, not a refusal")
	require.JSONEq(t, `{"intentBulkChangeReadiness":{"ready":null}}`, string(data))
}

// lockDevices takes an ACCESS EXCLUSIVE lock on the devices table in a transaction of its own,
// so every seam statement that reads devices waits on it. The returned function releases it; it
// is also released when the test ends.
func (s *seamExec) lockDevices() (release func()) {
	s.t.Helper()
	sqlDB, err := s.api.RDB.Database.DB()
	require.NoError(s.t, err)
	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	require.NoError(s.t, err)
	lock, err := conn.BeginTx(ctx, nil)
	require.NoError(s.t, err)
	_, err = lock.ExecContext(ctx, `LOCK TABLE "device-management".devices IN ACCESS EXCLUSIVE MODE`)
	require.NoError(s.t, err)
	var once sync.Once
	release = func() {
		once.Do(func() {
			require.NoError(s.t, lock.Rollback())
			require.NoError(s.t, conn.Close())
		})
	}
	s.t.Cleanup(release)
	return release
}

// awaitLockWaiters waits, at most within, until n statements of this database wait on a lock.
func (s *seamExec) awaitLockWaiters(n int, within time.Duration) {
	s.t.Helper()
	sqlDB, err := s.api.RDB.Database.DB()
	require.NoError(s.t, err)
	deadline := time.Now().Add(within)
	for {
		var waiting int
		require.NoError(s.t, sqlDB.QueryRow(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		if waiting >= n {
			return
		}
		require.True(s.t, time.Now().Before(deadline), "only %d of %d seam statements are waiting on the lock", waiting, n)
		time.Sleep(20 * time.Millisecond)
	}
}

func seamRefusalCode(t *testing.T, errs []map[string]any) string {
	t.Helper()
	require.Len(t, errs, 1, "%v", errs)
	ext, _ := errs[0]["extensions"].(map[string]interface{})
	c, _ := ext["code"].(string)
	return c
}

const seamDigestDoc = `query($t: IntentSeamTargetInput!) {
  configurationKeyStateDigest(target: $t, key: "dim") { rejected memberCount digest }
}`

// TestIntentSeamBusyRefusalCarriesItsCodeInExtensions: two digests take both digest slots and
// wait on a table lock, and a third is refused SEAM_BUSY after the busy wait, in extensions.code
// with null data. The margins are deterministic: the held digests' own budget (DigestTimeout,
// 20 s) is far longer than the wait for them to block (at most 10 s) plus BusyWait (2 s), so
// they are still holding their slots when the third asks, and they answer once the lock goes.
func TestIntentSeamBusyRefusalCarriesItsCodeInExtensions(t *testing.T) {
	s := newSeamExec(t)
	quay, _ := s.fleet()
	const settle = 10 * time.Second
	require.Less(t, settle+intentseam.BusyWait, intentseam.DigestTimeout, "the held digests must outlast the test's waits")
	release := s.lockDevices()
	type result struct {
		data json.RawMessage
		errs []map[string]any
	}
	held := make(chan result, intentseam.MaxDigestStatements)
	for range intentseam.MaxDigestStatements {
		go func() {
			d, e := s.exec(s.call, seamDigestDoc, map[string]any{"t": target("quay", quay)})
			held <- result{d, e}
		}()
	}
	s.awaitLockWaiters(intentseam.MaxDigestStatements, settle)
	data, errs := s.exec(s.call, seamDigestDoc, map[string]any{"t": target("quay", quay)})
	require.Equal(t, intentseam.CodeSeamBusy, seamRefusalCode(t, errs))
	require.JSONEq(t, `null`, string(data), "a refused query answers no data")
	release()
	for range intentseam.MaxDigestStatements {
		r := <-held
		require.Empty(t, r.errs, "a held digest failed once the lock was released")
		var out struct {
			ConfigurationKeyStateDigest struct {
				Rejected    bool
				MemberCount int32
			}
		}
		require.NoError(t, json.Unmarshal(r.data, &out))
		require.False(t, out.ConfigurationKeyStateDigest.Rejected)
		require.EqualValues(t, 6, out.ConfigurationKeyStateDigest.MemberCount)
	}
}

// TestIntentSeamTimeoutRefusalCarriesItsCodeInExtensions: a page blocked on a table lock past
// PageTimeout is refused SEAM_TIMEOUT in extensions.code with null data, never a partial page, and
// the same page answers once the lock is gone.
func TestIntentSeamTimeoutRefusalCarriesItsCodeInExtensions(t *testing.T) {
	s := newSeamExec(t)
	quay, _ := s.fleet()
	release := s.lockDevices()
	start := time.Now()
	data, errs := s.exec(s.call, seamPageDoc, map[string]any{"t": target("quay", quay), "limit": 2})
	require.Equal(t, intentseam.CodeSeamTimeout, seamRefusalCode(t, errs))
	require.JSONEq(t, `null`, string(data), "a timed-out page answers no partial data")
	require.GreaterOrEqual(t, time.Since(start), intentseam.PageTimeout-time.Second, "the refusal came before the page's budget ran out")
	release()
	var page struct{ ConfigurationKeyState seamPage }
	s.ok(seamPageDoc, map[string]any{"t": target("quay", quay), "limit": 2}, &page)
	require.Len(t, page.ConfigurationKeyState.Rows, 2)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func boolPtr(v bool) *bool { return &v }
