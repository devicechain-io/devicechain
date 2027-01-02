// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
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
