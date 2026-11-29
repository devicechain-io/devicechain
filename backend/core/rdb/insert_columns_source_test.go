// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestColumnUpsertSourceMatchIncludesTenantAndRevision(t *testing.T) {
	db, _ := newColUpDB(t, false)
	parent := db.Model(&sourceParent{})
	require.NoError(t, db.AutoMigrate(&sourceParent{}))
	ctx := tenantCtx("acme")
	require.NoError(t, parent.WithContext(tenantCtx("other")).Create(&sourceParent{Key: "a", Rev: 1}).Error)
	table := NewColumnUpsert(colUpTenant, []string{"tenant_id", "key"},
		Upsert{Set: colUpSet, Source: &SourceMatch{Model: &sourceParent{}, Columns: []string{"key", "rev"}}}, colUpCols...)
	postgresSQL := planSQL(t, "postgres", table)
	require.Contains(t, postgresSQL, `p."tenant_id" = u."tenant_id"`)
	require.Contains(t, postgresSQL, `p."rev" = u."rev"`)
	require.Contains(t, postgresSQL, `t."tenant_id" = $1::text`)
	require.Contains(t, postgresSQL, `ORDER BY u."tenant_id" COLLATE "C" ASC, u."key" COLLATE "C" ASC`)
	n, err := table.Upsert(db.WithContext(ctx), upRows(1, "a"))
	require.NoError(t, err)
	require.Zero(t, n, "another tenant's parent cannot admit this row")
	require.NoError(t, parent.WithContext(ctx).Create(&sourceParent{Key: "a", Rev: 2}).Error)
	n, err = table.Upsert(db.WithContext(ctx), upRows(1, "a"))
	require.NoError(t, err)
	require.Zero(t, n, "a stale revision cannot pass")
	n, err = table.Upsert(db.WithContext(ctx), upRows(2, "a"))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

type sourceParent struct {
	TenantId string `gorm:"size:128;not null"`
	Key      string
	Rev      int64
}

func (sourceParent) TableName() string { return "parents" }

func TestColumnUpsertSourceMatchRefusesInvalidColumns(t *testing.T) {
	db, _ := newColUpDB(t, false)
	for _, source := range []*SourceMatch{
		{Model: &struct{ Key string }{}, Columns: []string{"key"}},
		{Model: &sourceParent{}},
		{Model: &sourceParent{}, Columns: []string{"missing"}},
		{Model: &sourceParent{}, Columns: []string{"key) OR TRUE"}},
	} {
		table := NewColumnUpsert(colUpTenant, []string{"tenant_id", "key"}, Upsert{Set: colUpSet, Source: source}, colUpCols...)
		_, err := table.Upsert(db.WithContext(tenantCtx("acme")), upRows(1, "a"))
		require.ErrorIs(t, err, ErrColumnarModel)
	}
}
