// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func createFacetValueWitnessTestTable(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`CREATE TABLE facet_value_witnesses (
 tenant_id text, entity_type text, attr_key text, value_type text, attribute_id bigint
)`).Error)
}

func TestSetFacetKey_UsesSparseValueWitnesses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tenant   string
		family   string
		key      string
		oldType  string
		conflict bool
	}{
		{"match", "acme", "area", "climate", "STRING", true},
		{"other tenant", "other", "area", "climate", "STRING", false},
		{"other family", "acme", "asset", "climate", "STRING", false},
		{"other key", "acme", "area", "country", "STRING", false},
		{"other type", "acme", "area", "climate", "DOUBLE", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFacetKeyTestApi(t)
			ctx := core.WithTenant(context.Background(), "acme")
			before, err := api.SetFacetKey(ctx, &FacetKeySetRequest{MemberType: "area", Key: "climate", ValueType: "STRING"})
			require.NoError(t, err)
			db := api.RDB.Database
			createFacetValueWitnessTestTable(t, db)
			require.NoError(t, db.Exec(`INSERT INTO facet_value_witnesses VALUES (?, ?, ?, ?, 1)`,
				tc.tenant, tc.family, tc.key, tc.oldType).Error)
			require.NoError(t, db.Migrator().DropTable(&EntityAttribute{}))
			// Execute the production PostgreSQL lookup on the sparse table. The
			// PostgreSQL integration tests cover the advisory lock and triggers.
			db.Dialector = membershipPostgresDialect{db.Dialector}
			got, err := setFacetKeyOnTx(api.RDB.DB(ctx), &FacetKeySetRequest{
				MemberType: "area", Key: "climate", ValueType: "LONG",
			}, nil)
			if tc.conflict {
				require.ErrorContains(t, err, "clear or migrate")
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, before.ID, got.ID)
			require.Equal(t, "LONG", got.ValueType)
		})
	}
}
