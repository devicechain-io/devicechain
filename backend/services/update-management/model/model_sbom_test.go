// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSBOMLiveRowsStayTenantScoped(t *testing.T) {
	store := newTestEnv(t).api.RDB
	left := store.DB(tenantCtx("left"))
	right := store.DB(tenantCtx("right"))
	rows := func() []any {
		return []any{
			&SBOMRevision{Revision: "sample", ArtifactID: 1},
			&SBOMComponent{Revision: "sample", Ordinal: 1},
			&SBOMHead{ArtifactID: 1, Revision: "sample"},
			&SBOMFeedGeneration{Generation: 1},
			&SBOMAdvisoryPair{Generation: 1, PackageURL: "pkg:generic/part@1", AdvisoryID: "example"},
			&SBOMFeedHead{Generation: 1},
			&SBOMImportAttempt{RequestID: "sample"},
		}
	}
	for _, db := range []*gorm.DB{left, right} {
		for _, row := range rows() {
			require.NoErrorf(t, db.Create(row).Error, "%T", row)
		}
	}
	for i, row := range rows() {
		require.NoError(t, left.First(row).Error)
		removed := left.Delete(row)
		require.NoError(t, removed.Error)
		require.EqualValues(t, 1, removed.RowsAffected, "%T", row)
		require.NoError(t, right.First(rows()[i]).Error)
	}
}

func TestSBOMOneLeasePerTenant(t *testing.T) {
	store := newTestEnv(t).api.RDB
	until := time.Now().UTC()
	attempt := func(tenant, id string) error {
		return store.DB(tenantCtx(tenant)).Create(&SBOMImportAttempt{
			RequestID: id, LeaseUntil: &until,
		}).Error
	}
	require.NoError(t, attempt("left", "one"))
	require.NoError(t, attempt("right", "one"))
	require.Error(t, attempt("left", "two"))
	require.NoError(t, store.DB(tenantCtx("left")).Model(&SBOMImportAttempt{}).
		Where("request_id = ?", "one").Update("lease_until", nil).Error)
	require.NoError(t, attempt("left", "two"))
}
