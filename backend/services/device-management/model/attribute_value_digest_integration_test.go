// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/selector"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A hash chain encoded as text is valid UTF-8 with no useful compression. Raw
// random bytes could contain NUL or invalid UTF-8, which Postgres text refuses
// independently of the index entry size.
func attributeDigestIncompressible(n int, seed string) string {
	var raw []byte
	block := sha256.Sum256([]byte(seed))
	for len(raw)*4/3 < n+4 {
		raw = append(raw, block[:]...)
		block = sha256.Sum256(block[:])
	}
	return base64.StdEncoding.EncodeToString(raw)[:n]
}

func TestAttributeValueDigestExpandAndFutureContract(t *testing.T) {
	// Dedicated database: this test models the future contract by dropping the
	// raw index locally. The shipping migration must keep it for rolling pods.
	api := NewApi(driverPGManager(t))
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	tenant := fmt.Sprintf("attrdigest%d", time.Now().UnixNano())
	ctx := attributeTestTenant(tenant)
	device := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "blob", ValueType: "STRING"}})
	set := func(key, scope, value string) error {
		_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: device.Token,
			Scope: scope, AttrKey: key, ValueType: "STRING", Value: &value})
		return err
	}
	// Frozen v1.10/v1.11 upsert shape: old pods update the value without knowing
	// the digest index. Do not replace it with the live model or writer.
	legacySet := func(key, value string) error {
		return protocolTx(t, db, true, func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO "device-management".entity_attributes
 (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
 VALUES (now(), now(), ?, 'device', ?, 'SHARED', ?, 'STRING', ?, now())
 ON CONFLICT (tenant_id, entity_type, entity_id, scope, attr_key) WHERE deleted_at IS NULL
 DO UPDATE SET value_type = EXCLUDED.value_type, value = EXCLUDED.value,
 last_updated = EXCLUDED.last_updated, updated_at = EXCLUDED.updated_at`, tenant, device.ID, key, value).Error
		})
	}

	// Model main's schema, seed live data, and then apply the new appended
	// migration over it, including replay. Only this test removes new objects.
	require.NoError(t, db.Exec(`DROP INDEX "device-management".ix_entity_attributes_facet_digest`).Error)
	require.NoError(t, db.Exec(`DROP STATISTICS "device-management".st_entity_attributes_value_digest`).Error)
	small := attributeDigestIncompressible(2400, "before")
	require.NoError(t, set("blob", "SHARED", small))
	large := attributeDigestIncompressible(3072, "large")
	require.Equal(t, "54000", attributeSQLState(legacySet("probe", large)), "main's raw index refuses the writer-valid value")
	migration := schema.NewAttributeValueDigestIndexSchema()
	for range 2 {
		require.NoError(t, migration.Migrate(api.RDB.Database))
	}
	var indexes []struct{ Indexname, Indexdef string }
	require.NoError(t, db.Raw(`SELECT indexname, indexdef FROM pg_indexes
 WHERE schemaname = 'device-management' AND tablename = 'entity_attributes'
 AND indexname IN ('ix_entity_attributes_facet_value', 'ix_entity_attributes_facet_digest') ORDER BY indexname`).Scan(&indexes).Error)
	require.Len(t, indexes, 2, "expand keeps both access paths for rolling pods")
	require.Equal(t, "ix_entity_attributes_facet_digest", indexes[0].Indexname)
	require.Contains(t, indexes[0].Indexdef, "(tenant_id, entity_type, scope, attr_key, ((md5((value)::text))::uuid), entity_id) WHERE (deleted_at IS NULL)")
	require.Contains(t, indexes[1].Indexdef, "(tenant_id, entity_type, scope, attr_key, value) WHERE (deleted_at IS NULL)")
	var stats []string
	require.NoError(t, db.Raw(`SELECT pg_get_statisticsobjdef(s.oid) FROM pg_statistic_ext s
 JOIN pg_namespace n ON n.oid = s.stxnamespace WHERE n.nspname = 'device-management'
 AND s.stxname = 'st_entity_attributes_value_digest'`).Scan(&stats).Error)
	require.Len(t, stats, 1)
	require.Contains(t, stats[0], "(dependencies) ON value, (md5(value::text)::uuid)")
	var analyzed int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_statistic_ext_data d
 JOIN pg_statistic_ext s ON s.oid = d.stxoid JOIN pg_namespace n ON n.oid = s.stxnamespace
 WHERE n.nspname = 'device-management' AND s.stxname = 'st_entity_attributes_value_digest'
 AND d.stxdexpr IS NOT NULL`).Scan(&analyzed).Error)
	require.Equal(t, 1, analyzed, "migration populates expression statistics before autovacuum")

	// Inserts and conflict updates accepted by main still work for both writers.
	require.NoError(t, set("blob", "SHARED", attributeDigestIncompressible(2400, "live-update")))
	require.NoError(t, set("live", "SHARED", small))
	require.NoError(t, legacySet("blob", small))
	require.NoError(t, legacySet("old", small))
	require.Equal(t, "54000", attributeSQLState(legacySet("probe", large)), "the old index still imposes its limit this release")
	require.Error(t, set("blob", "SHARED", large))

	// Future contract scenario ONLY: prove the digest index can store and find
	// the same incompressible 3 KB value the retained raw index just refused.
	require.NoError(t, db.Exec(`DROP INDEX "device-management".ix_entity_attributes_facet_value`).Error)
	require.NoError(t, set("blob", "SHARED", large))
	require.NoError(t, legacySet("old", large))
	for _, value := range []string{large, large + "different"} {
		source := `attr["blob"] == ` + strconv.Quote(value)
		members, err := api.PreviewSelector(ctx, "device", source, rdb.Pagination{PageNumber: 1, PageSize: 10})
		require.NoError(t, err)
		if value == large {
			require.Equal(t, []EntityMember{{Id: device.ID, Token: device.Token}}, members.Results)
		} else {
			require.Empty(t, members.Results, "a different exact value must not match")
		}
	}
	// SERVER avoids the separate configuration-document size limit on SHARED
	// device values. Exercise the attribute writer's full 64 KiB allowance.
	huge := attributeDigestIncompressible(MaxAttributeValueBytes, "cap")
	require.NoError(t, set("cap", "SERVER", huge))
	require.NoError(t, legacySet("legacycap", huge))
	sel, err := selector.Compile(`attr["cap"] == `+strconv.Quote(huge), "device")
	require.NoError(t, err)
	frag, args, err := sel.Lower(selector.LowerParams{TenantId: tenant, MemberType: "device", MemberTable: "devices",
		FacetScope: "SERVER", NumericCast: numericCastFor(db), ValueDigest: valueDigestFor(db)})
	require.NoError(t, err)
	var ids []uint
	require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where(frag, args...).Pluck("id", &ids).Error)
	require.Equal(t, []uint{device.ID}, ids)
}
