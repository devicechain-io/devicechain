// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type facetProbePlan struct {
	Rows     float64 `json:"Actual Rows"`
	Hits     int     `json:"Shared Hit Blocks"`
	Reads    int     `json:"Shared Read Blocks"`
	Children []struct {
		Type  string `json:"Node Type"`
		Index string `json:"Index Name"`
	} `json:"Plans"`
}

func explainFacetProbe(t *testing.T, tx *gorm.DB, statement string, args []any) facetProbePlan {
	t.Helper()
	var raw string
	// Use the probe's connection and bound SQL while its local setting is in effect.
	require.NoError(t, tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context,
		"EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) "+statement, args...).Scan(&raw))
	var result []struct{ Plan facetProbePlan }
	require.NoError(t, json.Unmarshal([]byte(raw), &result))
	require.Len(t, result, 1, raw)
	require.Len(t, result[0].Plan.Children, 1, raw)
	return result[0].Plan
}

func TestFacetTypeChangeProbeUsesRawIndexOnPostgres(t *testing.T) {
	const tenant = "facet-probe"
	mgr := driverPGManager(t)
	api := NewApi(mgr)
	ctx := core.WithTenant(context.Background(), tenant)
	db := mgr.DB(core.WithSystemContext(ctx))
	request := &FacetKeySetRequest{MemberType: "area", Key: "changing", ValueType: "STRING"}
	_, err := api.SetFacetKey(ctx, request)
	require.NoError(t, err)
	require.NoError(t, db.Exec(protocolInsert, tenant, "area", 1, "SHARED", request.Key).Error)
	request.ValueType = "LONG"
	_, err = api.SetFacetKey(ctx, request)
	require.ErrorContains(t, err, "clear or migrate those values first", "a live old-type value blocks the change")

	require.NoError(t, db.Exec(`UPDATE entity_attributes SET deleted_at = now() WHERE tenant_id = ? AND entity_id = 1`, tenant).Error)
	// The target facet is all NULL among live rows. The equally large populated
	// facet makes table-wide statistics predict many early matches under LIMIT 1.
	require.NoError(t, db.Exec(`INSERT INTO entity_attributes
 (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 SELECT now(), now(), ?, 'area', g, 'SHARED',
        CASE WHEN g <= 200000 THEN 'changing' ELSE 'populated' END, 'STRING',
        CASE WHEN g > 200000 THEN 'v' END, now()
 FROM generate_series(2, 400001) g`, tenant).Error)
	require.NoError(t, db.Exec("ANALYZE entity_attributes").Error)

	var statement string
	var args []any
	var pinned facetProbePlan
	require.NoError(t, mgr.Database.Callback().Query().After("gorm:query").Register("test:explain-facet-probe", func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		if tx.Statement.Table == "entity_attributes" && strings.Contains(sql, "value IS NOT NULL") {
			statement = sql
			args = append([]any(nil), tx.Statement.Vars...)
			pinned = explainFacetProbe(t, tx, statement, args)
		}
	}))

	require.NoError(t, mgr.DB(ctx).Transaction(func(tx *gorm.DB) error {
		require.NoError(t, lockFacetKey(ctx, tx, request.MemberType, request.Key))
		facet, err := setFacetKeyOnTx(tx, request, nil)
		require.NoError(t, err, "NULLs and the tombstone must allow the type change")
		require.Equal(t, "LONG", facet.ValueType)
		require.NotEmpty(t, statement, "capture the real tenant-scoped probe")
		require.Zero(t, pinned.Rows)
		require.Equal(t, "Index Scan", pinned.Children[0].Type)
		require.Equal(t, "ix_entity_attributes_facet_value", pinned.Children[0].Index)
		require.LessOrEqual(t, pinned.Hits+pinned.Reads, 12, "index probe buffers")

		// The same SQL and data are the negative control. Replan in this very
		// transaction after the probe has returned, without changing any setting.
		var seqscan string
		require.NoError(t, tx.Raw("SHOW enable_seqscan").Row().Scan(&seqscan))
		require.Equal(t, "on", seqscan, "the probe's setting leaked")
		unpinned := explainFacetProbe(t, tx, statement, args)
		require.Equal(t, "Seq Scan", unpinned.Children[0].Type)
		require.Zero(t, unpinned.Rows)
		require.Greater(t, unpinned.Hits+unpinned.Reads, 1000, "unindexed probe buffers")
		return nil
	}))
}
