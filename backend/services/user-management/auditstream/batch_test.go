// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func journal(t *testing.T, rows ...rdb.AuditEvent) *rdb.RdbManager {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.WithContext(core.WithSystemContext(t.Context())).Create(&rows).Error)
	return &rdb.RdbManager{Database: db}
}

func TestFailedEmailNeverExported(t *testing.T) {
	db := journal(t, rdb.AuditEvent{ID: 1, Category: rdb.AuditCategoryAuth,
		Operation: rdb.AuditOpLoginFailed, Actor: "failed@example.invalid"})
	b := Batch{Incarnation: "first", IDs: []uint{1}, IncludeActors: true}
	body, err := b.Encode(core.WithSystemContext(t.Context()), db)
	require.NoError(t, err)
	require.Contains(t, string(body), `"operation":"login_failed"`)
	require.NotContains(t, string(body), "failed@example.invalid")
	require.NotContains(t, string(body), `"actor"`)
}

func TestMistypedTenantNeverExported(t *testing.T) {
	row := rdb.AuditEvent{Category: rdb.AuditCategoryAuth, Operation: rdb.AuditOpLoginFailed, TenantId: "someone@example.invalid"}
	require.Nil(t, exportEvent(&row, true).Tenant)
	row.TenantId = "green"
	require.Nil(t, exportEvent(&row, true).Tenant)
	require.Nil(t, exportEvent(&row, false).Tenant)
	row.Operation = rdb.AuditOpLogin
	require.Equal(t, new("green"), exportEvent(&row, true).Tenant)
}

func TestBatchWire(t *testing.T) {
	private := "private-canary"
	db := journal(t, rdb.AuditEvent{
		ID: 1, Category: rdb.AuditCategoryMutation, Operation: "update", TenantId: "green",
		OccurredTime: time.Date(2026, 10, 1, 9, 0, 0, 0, time.FixedZone("east", 3600)),
		TableName:    "roles", RowsAffected: 4, Actor: "admin@example.invalid",
		EntityPK: private, EntityLabel: private, SessionId: &private, ClientId: &private,
		OnBehalfOf: &private, Proposal: &private,
	}, rdb.AuditEvent{
		ID: 9007199254740993, Category: rdb.AuditCategoryAuth, Operation: rdb.AuditOpLogin,
		OccurredTime: time.Date(2026, 10, 1, 7, 0, 0, 123000000, time.UTC),
		Actor:        "verified@example.invalid",
	}, rdb.AuditEvent{ID: 2, TenantId: "blue", Actor: private})

	ctx := core.WithSystemContext(t.Context())
	b := Batch{Incarnation: "first", IDs: []uint{9007199254740993, 1}}
	body, err := b.Encode(ctx, db)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"version":1, "source":"user-management", "instanceIncarnation":"first",
		"events":[
			{"id":"9007199254740993","occurredTime":"2026-10-01T07:00:00.123Z","tenant":null,
			 "category":"auth","operation":"login","table":"","rowsAffected":0},
			{"id":"1","occurredTime":"2026-10-01T08:00:00Z","tenant":"green",
			 "category":"mutation","operation":"update","table":"roles","rowsAffected":4}
		]}`, string(body))

	b.IncludeActors = true
	body, err = b.Encode(ctx, db)
	require.NoError(t, err)
	require.Contains(t, string(body), `"actor":"admin@example.invalid"`)
	require.Contains(t, string(body), `"actor":"verified@example.invalid"`)
	require.NotContains(t, string(body), private)
}

func TestPatchCanariesStayOutOfWireAndQueryLogs(t *testing.T) {
	canary := "scim-canary"
	db := journal(t, rdb.AuditEvent{ID: 1, Category: rdb.AuditCategoryAuth,
		Operation: "scim_directory_changed", EntityLabel: "directory " + canary, EntityPK: "digest"},
		rdb.AuditEvent{ID: 2, Category: rdb.AuditCategoryAuth, Operation: "saml_trust_changed"},
		rdb.AuditEvent{ID: 3, Category: rdb.AuditCategoryMutation, Operation: "update",
			TableName: "parquet_targets", EntityLabel: "wire-canary", EntityPK: "storage.example"})
	ctx := core.WithSystemContext(t.Context())
	logs := rdbtest.NewStatementCounter("audit_events")
	logs.Record(true)
	db.Database = db.Database.Session(&gorm.Session{Logger: logs})
	b := Batch{Incarnation: "first", IDs: []uint{1, 2, 3}, IncludeActors: true}
	body, err := b.Encode(ctx, db)
	require.NoError(t, err)
	require.Len(t, logs.MarkedSQL(), 1)
	rows, err := rdb.FindByIds[rdb.AuditEvent](db.DB(ctx), b.IDs)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.Empty(t, row.Actor)
		require.Empty(t, row.TenantId)
	}
	require.ElementsMatch(t, []string{"directory " + canary, "", "wire-canary"},
		[]string{rows[0].EntityLabel, rows[1].EntityLabel, rows[2].EntityLabel})
	for _, value := range []string{canary, "digest", "wire-canary", "storage.example"} {
		require.NotContains(t, string(body), value)
		require.NotContains(t, logs.MarkedSQL()[0], value)
	}
	require.Contains(t, string(body), "scim_directory_changed")
	require.Contains(t, string(body), "saml_trust_changed")
}

func TestVerifiedSignInsOnly(t *testing.T) {
	for _, op := range []string{rdb.AuditOpSsoLogin, rdb.AuditOpSsoRefused, rdb.AuditOpRefresh,
		"saml_trust_changed", "scim_directory_changed", "future_auth"} {
		row := rdb.AuditEvent{ID: 1, Category: rdb.AuditCategoryAuth, Operation: op, Actor: "example"}
		require.Equal(t, op == rdb.AuditOpSsoLogin, exportEvent(&row, true).Actor != "", op)
	}
}

func TestConsentCannotRestoreRetainedAttribution(t *testing.T) {
	row := rdb.AuditEvent{ID: 1, Category: rdb.AuditCategoryMutation,
		Actor: "example", Operation: "update", TenantId: "green"}
	require.Empty(t, exportEvent(&row, false).Actor)
	row.TenantId = tenantpurge.RetainedTenant("green", time.Now())
	e := exportEvent(&row, true)
	require.Nil(t, e.Tenant)
	require.Empty(t, e.Actor)
}

func TestPurgeBetweenAttemptsAndTokenReuse(t *testing.T) {
	db := journal(t, rdb.AuditEvent{ID: 1, TenantId: "green", Actor: "before@example.invalid",
		Category: rdb.AuditCategoryMutation, Operation: "update"})
	checkRetry(t, db, "main")
}

func checkRetry(t *testing.T, db *rdb.RdbManager, schema string) {
	t.Helper()
	ctx := core.WithSystemContext(t.Context())
	b := Batch{Incarnation: "first", IDs: []uint{1}, IncludeActors: true}
	before, err := b.Encode(ctx, db)
	require.NoError(t, err)
	require.Contains(t, string(before), `"tenant":"green"`)
	require.Contains(t, string(before), "before@example.invalid")

	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{
		Table: tenantpurge.Table{Schema: schema, Name: "audit_events"}, Class: tenantpurge.ClassRedacted,
		Column: "tenant_id", Redact: []string{"actor", "entity_label", "on_behalf_of"},
	}}}
	_, err = tenantpurge.Sweep(ctx, db.Database, plan, "green", time.Now().UTC(), nil)
	require.NoError(t, err)
	require.NoError(t, db.RecordAuthEvent(ctx, rdb.AuditOpLogin, "later@example.invalid", "green"))

	retry, err := b.Encode(ctx, db)
	require.NoError(t, err)
	require.Contains(t, string(retry), `"tenant":null`)
	require.NotContains(t, string(retry), "green")
	require.NotContains(t, string(retry), "example.invalid")
	require.NotContains(t, string(retry), `"actor"`)
	var want envelope
	require.NoError(t, json.Unmarshal(before, &want))
	require.Len(t, want.Events, 1)
	want.Events[0].Tenant = nil
	want.Events[0].Actor = ""
	redacted, err := json.Marshal(want)
	require.NoError(t, err)
	require.JSONEq(t, string(redacted), string(retry))
}

func TestBatchRefusesPartialOrUnscopedReads(t *testing.T) {
	db := journal(t, rdb.AuditEvent{ID: 1, TenantId: "green"})
	ctx := core.WithSystemContext(t.Context())
	for _, b := range []Batch{
		{IDs: []uint{1}}, {Incarnation: "first"},
		{Incarnation: "first", IDs: []uint{1, 2}}, {Incarnation: "first", IDs: []uint{1, 1}},
	} {
		body, err := b.Encode(ctx, db)
		require.Error(t, err)
		require.Nil(t, body)
	}
	b := Batch{Incarnation: "first", IDs: []uint{1}}
	for _, scoped := range []context.Context{t.Context(), core.WithTenant(t.Context(), "green"), core.WithTenant(ctx, "green")} {
		body, err := b.Encode(scoped, db)
		require.Error(t, err)
		require.Nil(t, body)
	}
	require.NoError(t, db.Database.WithContext(ctx).Migrator().DropTable(&rdb.AuditEvent{}))
	body, err := b.Encode(ctx, db)
	require.Error(t, err)
	require.Nil(t, body)
}
