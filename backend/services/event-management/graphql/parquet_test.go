// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func parquetAPI(t *testing.T) (*model.Api, *gorm.DB) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Migrator().CreateTable(&rdb.PurgedTenant{}, &model.ParquetExport{}, &model.ParquetMarker{}))
	require.NoError(t, model.NewParquetLifecycleSchema().Migrate(db))
	require.NoError(t, model.NewParquetRunsSchema().Migrate(db))
	require.NoError(t, model.NewParquetPartsSchema().Migrate(db))
	require.NoError(t, model.NewParquetGapsSchema().Migrate(db))
	require.NoError(t, model.NewParquetDestinationSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	return model.NewApi(&rdb.RdbManager{Database: db}), db.WithContext(core.WithSystemContext(t.Context()))
}

func parquetCtx(api *model.Api, tenant string, grants ...string) context.Context {
	ctx := scopedCtx(api, tenant, nil, grants...)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Subject = claims.Username
	return ctx
}

func TestParquetAuthority(t *testing.T) {
	api, _ := parquetAPI(t)
	r := &SchemaResolver{}
	ctx := parquetCtx(api, "a", "event:read")
	_, err := r.ParquetExport(ctx)
	require.ErrorIs(t, err, auth.ErrForbidden)
	for _, grant := range []string{"*", "event:export"} {
		ctx = parquetCtx(api, "a", grant)
		_, err = r.ParquetExport(ctx)
		require.NoError(t, err)
		c, _ := auth.ClaimsFromContext(ctx)
		c.ClientId = "delegate"
		_, err = r.ParquetExport(ctx)
		require.ErrorIs(t, err, auth.ErrForbidden)
	}
}

func TestParquetScopedWildcard(t *testing.T) {
	api, _ := parquetAPI(t)
	ctx := scopedCtx(api, "a", []string{"customer:acme"}, "*")
	c, _ := auth.ClaimsFromContext(ctx)
	c.Subject = c.Username
	require.ErrorIs(t, authorizeParquet(ctx), auth.ErrScopeUnsupported)
}

func TestParquetCredentialBoundary(t *testing.T) {
	api, db := parquetAPI(t)
	require.NoError(t, db.Create(&model.ParquetDestination{TenantId: "a", DestinationID: "d", Generation: 2,
		ParquetTarget: model.ParquetTarget{Endpoint: "https://example.org", Region: "west", Bucket: "data"},
		Prefix:        "exports/d/", CredentialRef: "parquet/d/2", ProbedGeneration: 1}).Error)
	s := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := parquetCtx(api, "a", "event:export")
	resp := s.Exec(ctx, `{parquetExport{available state expected target{endpoint region bucket prefix credentialConfigured tested}}}`, "", nil)
	require.Empty(t, resp.Errors)
	require.NotContains(t, string(resp.Data), "parquet/d/2")
	require.Contains(t, string(resp.Data), `"available":false`)
	require.Contains(t, string(resp.Data), `"state":"NONE"`)
	require.Contains(t, string(resp.Data), `"credentialConfigured":true`)
	require.Contains(t, string(resp.Data), `"tested":false`)
	require.NotEmpty(t, s.Exec(ctx, `{parquetExport{target{credentialRef}}}`, "", nil).Errors)
}

func TestParquetTenantPages(t *testing.T) {
	api, db := parquetAPI(t)
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, db.Create(&model.ParquetDestination{TenantId: tenant, DestinationID: "new", Prefix: "exports/new/"}).Error)
		require.NoError(t, db.Create(&model.ParquetExport{TenantId: tenant, Token: "x", Delivery: model.ParquetClosed, Generation: 1}).Error)
		for part := range 2 {
			r := model.ParquetRun{TenantId: tenant, RunID: tenant + string(rune('0'+part)), ExportID: "x",
				Revision: 1, DestinationID: tenant, Cycle: time.Unix(10, 0).UTC(), Part: part, State: model.ParquetRunPublished}
			require.NoError(t, db.Create(&r).Error)
			require.NoError(t, db.Model(&r).Update("root_key", r.RunID).Error)
			require.NoError(t, db.Create(&model.ParquetGap{TenantId: tenant, RunID: r.RunID, BatchID: 1,
				Missing: 3, Reason: "SOURCE_MISSING"}).Error)
		}
	}
	s := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	query := `query($after:String,$n:Int!){parquetExport{rootKey runs(first:$n,after:$after){
		nodes{rootKey gaps(first:1){nodes{missing}}} nextCursor}}}`
	ctx := parquetCtx(api, "a", "event:export")
	resp := s.Exec(ctx, query, "", map[string]any{"n": 1})
	require.Empty(t, resp.Errors)
	require.Equal(t, 2, strings.Count(string(resp.Data), `"rootKey":"exports/a/x/a1"`), string(resp.Data))
	require.Contains(t, string(resp.Data), `"missing":3`)
	var page struct {
		ParquetExport struct{ Runs struct{ NextCursor string } }
	}
	require.NoError(t, json.Unmarshal(resp.Data, &page))
	cursor := page.ParquetExport.Runs.NextCursor
	require.NotEmpty(t, cursor)
	vars := map[string]any{"n": 1, "after": cursor}
	next := s.Exec(ctx, query, "", vars)
	require.Empty(t, next.Errors)
	require.Contains(t, string(next.Data), `"rootKey":"exports/a/x/a0"`)
	require.NotEmpty(t, s.Exec(parquetCtx(api, "b", "*"), query, "", vars).Errors)
	for _, n := range []int{0, 51} {
		require.NotEmpty(t, s.Exec(ctx, query, "", map[string]any{"n": n}).Errors)
	}
}

const saveTarget = `saveParquetDestination(expected:$e,target:{endpoint:"https://storage.example",region:"west",bucket:"events"},
	credential:{accessKeyId:"client",secretAccessKey:$k}){expected target{credentialConfigured tested}}`
const probeTarget = `testParquetDestination(expected:$e){result export{expected target{tested}}}`

func TestParquetMutationScopedWildcard(t *testing.T) {
	api, _ := parquetAPI(t)
	s := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	ctx := scopedCtx(api, "a", []string{"customer:acme"}, "*")
	c, _ := auth.ClaimsFromContext(ctx)
	c.Subject = c.Username
	for _, field := range []string{saveTarget, probeTarget, "setParquetExport(expected:$e,action:STOP){state}"} {
		doc := "mutation($e:String!){"
		if field == saveTarget {
			doc = "mutation($e:String!,$k:String!){"
		}
		resp := s.Exec(ctx, doc+field+"}", "", map[string]any{"e": "bad", "k": "ignored"})
		require.Len(t, resp.Errors, 1)
		require.Equal(t, "FORBIDDEN", resp.Errors[0].Extensions["code"])
	}
}

type exportFixture struct {
	t   *testing.T
	ctx context.Context
	api *model.Api
	r   *SchemaResolver
	s   *gqlcore.Schema
}

func exportSetup(t *testing.T) *exportFixture {
	api, db := parquetAPI(t)
	api.ParquetExportEnabled = true
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	r := &SchemaResolver{}
	f := &exportFixture{t, parquetCtx(api, "a", "event:export"), api, r, gqlcore.MustParseSchema(SchemaContent, r)}
	r.Destinations = model.ParquetDestinations{Store: secrets.NewStore(db, kp), Hosts: []string{"storage.example"}}
	r.Probe = func(context.Context, model.ParquetDestinations, model.ParquetDestination) (parquetstore.ProbeResult, error) {
		return parquetstore.ProbeOK, nil
	}
	return f
}

func (f *exportFixture) expected() string {
	s, err := f.api.ParquetStatus(f.ctx)
	require.NoError(f.t, err)
	raw, err := s.Expected.Encode()
	require.NoError(f.t, err)
	return raw
}

func (f *exportFixture) run(field, expected, key, code string) string {
	f.t.Helper()
	doc := "mutation($e:String!){"
	if field == saveTarget {
		doc = "mutation($e:String!,$k:String!){"
	}
	resp := f.s.Exec(f.ctx, doc+field+"}", "", map[string]any{"e": expected, "k": key})
	raw, err := json.Marshal(resp)
	require.NoError(f.t, err)
	require.NotContains(f.t, string(raw), "wire-canary")
	if code != "" {
		require.Len(f.t, resp.Errors, 1)
		require.Equal(f.t, code, resp.Errors[0].Extensions["code"])
	} else {
		require.Empty(f.t, resp.Errors)
		require.Contains(f.t, string(raw), f.expected())
	}
	return string(raw)
}

func TestParquetWriteOnly(t *testing.T) {
	f := exportSetup(t)
	db := f.api.RDB.Database
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	e := f.expected()
	for _, key := range []string{"", "wire-canary\x00", strings.Repeat("x", 4097)} {
		f.run(saveTarget, e, key, "INVALID_VALUE")
	}
	require.Contains(t, f.run(saveTarget, e, "wire-canary", ""), `"credentialConfigured":true`)
	f.run(saveTarget, e, "wire-canary", "STALE_WRITE")
	f.run(probeTarget, f.expected(), "", "")
	f.set("ENABLE", f.expected(), "")
	var rows []rdb.AuditEvent
	require.NoError(t, db.WithContext(f.ctx).Find(&rows).Error)
	var actions []string
	for _, row := range rows {
		require.NotContains(t, row.EntityLabel, "wire-canary")
		require.NotContains(t, row.EntityLabel, "storage.example")
		if strings.HasPrefix(row.TableName, "parquet_") {
			require.NotEmpty(t, row.Actor)
			actions = append(actions, row.EntityLabel)
		}
	}
	require.ElementsMatch(t, []string{"SAVE generation=1 tested=0", "TEST generation=1 tested=1", "ENABLE revision=1 enrollment=1"}, actions)
}

func TestParquetLockRefusal(t *testing.T) {
	f := exportSetup(t)
	e := f.expected()
	db := f.api.RDB.Database
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("blocked", func(tx *gorm.DB) {
		if tx.Statement.Table == "parquet_exports" {
			tx.AddError(&pgconn.PgError{Code: "55P03", Message: "wire-canary"})
		}
	}))
	require.Contains(t, f.run(saveTarget, e, "wire-canary", "UNAVAILABLE"), `"reason":"BUSY"`)
}

func TestParquetDisabledPauseAndStaleStop(t *testing.T) {
	f := exportSetup(t)
	f.api.ParquetExportEnabled = false
	e := f.expected()
	f.run(saveTarget, e, "wire-canary", "UNAVAILABLE")
	f.run(probeTarget, e, "", "UNAVAILABLE")
	f.set("ENABLE", e, "UNAVAILABLE")
	f.api.ParquetExportEnabled = true
	f.run(saveTarget, e, "wire-canary", "")
	f.run(probeTarget, f.expected(), "", "")
	require.Contains(t, f.set("ENABLE", f.expected(), ""), "HOURLY")
	active := f.expected()
	f.api.ParquetExportEnabled = false
	require.Contains(t, f.set("PAUSE", active, ""), "PAUSED")
	f.set("STOP", active, "STALE_WRITE")
	f.set("RESUME", f.expected(), "UNAVAILABLE")
	require.Contains(t, f.set("STOP", f.expected(), ""), "DRAINING")
}

func (f *exportFixture) set(action, e, code string) string {
	return f.run("setParquetExport(expected:$e,action:"+action+"){state schedule expected}", e, "", code)
}

func TestParquetReviewedGeneration(t *testing.T) {
	f := exportSetup(t)
	f.run(saveTarget, f.expected(), "wire-canary", "")
	first := f.expected()
	f.run(saveTarget, first, "replacement", "")
	f.run(probeTarget, f.expected(), "", "")
	f.set("ENABLE", first, "STALE_WRITE")
	f.set("RESUME", f.expected(), "INVALID_VALUE")
	f.set("ENABLE,schedule:DAILY", f.expected(), "")
}

func TestParquetRotateDuringProbe(t *testing.T) {
	f := exportSetup(t)
	f.run(saveTarget, f.expected(), "wire-canary", "")
	e := f.expected()
	f.r.Probe = func(ctx context.Context, s model.ParquetDestinations, d model.ParquetDestination) (parquetstore.ProbeResult, error) {
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		f.run(probeTarget, e, "", "UNAVAILABLE")
		f.run(saveTarget, e, "rotation", "")
		return parquetstore.ProbeOK, nil
	}
	f.run(probeTarget, e, "", "STALE_WRITE")
	s, err := f.api.ParquetStatus(f.ctx)
	require.NoError(t, err)
	require.False(t, s.Tested)
}

func TestParquetProbeBudget(t *testing.T) {
	f := exportSetup(t)
	f.run(saveTarget, f.expected(), "wire-canary", "")
	calls := 0
	f.r.Pressure = func() bool { return true }
	f.run(probeTarget, f.expected(), "", "UNAVAILABLE")
	f.r.Pressure = nil
	f.r.Probe = func(context.Context, model.ParquetDestinations, model.ParquetDestination) (parquetstore.ProbeResult, error) {
		calls++
		return parquetstore.ProbeMismatch, nil
	}
	require.Contains(t, f.run(probeTarget, f.expected(), "", ""), "MISMATCH")
	require.Contains(t, f.run("a:"+probeTarget+" b:"+probeTarget, f.expected(), "", "UNAVAILABLE"), "UNAVAILABLE")
	require.Equal(t, 2, calls)
	s, err := f.api.ParquetStatus(f.ctx)
	require.NoError(t, err)
	require.False(t, s.Tested)
}

func TestParquetAbandonAfterRestore(t *testing.T) {
	f := exportSetup(t)
	f.run(saveTarget, f.expected(), "wire-canary", "")
	f.run(probeTarget, f.expected(), "", "")
	f.set("ENABLE", f.expected(), "")
	f.set("ABANDON", f.expected(), "INVALID_VALUE")
	f.set("ABANDON", f.expected(), "INVALID_VALUE")
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&model.ParquetExport{}).Where("tenant_id = ?", "a").
		Updates(map[string]any{"enabled": false, "delivery": model.ParquetRestoreHold}).Error)
	f.set("STOP", f.expected(), "INVALID_VALUE")
	f.set("ENABLE", f.expected(), "INVALID_VALUE")
	require.Contains(t, f.set("ABANDON", f.expected(), ""), "CLOSED")
	require.Contains(t, f.set("ENABLE", f.expected(), ""), "ACTIVE")
	s, err := f.api.ParquetStatus(f.ctx)
	require.NoError(t, err)
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(&model.ParquetRun{TenantId: "a", ExportID: s.Export.Token,
		Revision: s.Export.Generation, DestinationID: s.Job.DestinationID, State: model.ParquetRunHold}).Error)
	f.set("PAUSE", f.expected(), "")
	f.set("ABANDON", f.expected(), "INVALID_VALUE")
	require.Contains(t, f.set("ABANDON", f.expected(), ""), "CLOSED")
}
