// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlIdentityV20Schema())

type deviceControlBindingV20Snapshot struct {
	TenantId                                      string
	Incarnation                                   int64
	PlacementGroup                                int32
	PlacementEpoch, ErasureEpoch, Epoch, Revision int64
	RequestID, Target                             string
	BindingHash                                   []byte
}
type deviceControlIdentityV20Snapshot struct {
	deviceControlBindingV20Snapshot
	State                   string
	PreparedAt              time.Time
	CommittedAt, ReleasedAt *time.Time
}
type deviceControlReleaseV20Snapshot struct {
	deviceControlBindingV20Snapshot
	ReleaseHash, Authorization []byte
	ReleasedAt                 time.Time
}

const ownerBindingDDL = `
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 placement_group integer NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 revision bigint NOT NULL CHECK (revision > 0),
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 target varchar(16) NOT NULL CHECK (target IN ('SHADOW','ENFORCE')),
 binding_hash bytea NOT NULL CHECK (octet_length(binding_hash) = 32),`

func (deviceControlIdentityV20Snapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_activation_identities (` + ownerBindingDDL + `
 state varchar(16) NOT NULL CHECK (state IN ('PREPARED','COMMITTED','RELEASED')),
 prepared_at timestamptz NOT NULL CHECK (isfinite(prepared_at)),
 committed_at timestamptz,
 released_at timestamptz,
 PRIMARY KEY (tenant_id),
 CONSTRAINT control_commit_stamp CHECK ((state IN ('COMMITTED','RELEASED')) = (committed_at IS NOT NULL)
   AND (committed_at IS NULL OR (isfinite(committed_at) AND committed_at >= prepared_at))),
 CONSTRAINT control_release_stamp CHECK ((state = 'RELEASED') = (released_at IS NOT NULL)
   AND (released_at IS NULL OR (isfinite(released_at) AND released_at >= committed_at)))
)`
}
func (deviceControlReleaseV20Snapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_activation_releases (` + ownerBindingDDL + `
 release_hash bytea NOT NULL CHECK (octet_length(release_hash) = 32),
 "authorization" bytea NOT NULL CHECK (octet_length("authorization") BETWEEN 1 AND 65536 AND sha256("authorization") = release_hash),
 released_at timestamptz NOT NULL CHECK (isfinite(released_at)),
 PRIMARY KEY (tenant_id, incarnation, epoch),
 UNIQUE (tenant_id, incarnation, request_id)
)`
}

// ownerMigrationAttempts bounds the retries of a migration that lost its
// short lock wait to live writers (55P03) or a deadlock (40P01). Each attempt
// is a whole transaction, so a retry replays from a clean catalog.
const ownerMigrationAttempts = 3

const (
	ownerSearchPath       = `SET LOCAL search_path = pg_catalog, "device-management", pg_temp`
	ownerStatementTimeout = "SET LOCAL statement_timeout = '10s'"
)

func ownerMigration(id string, install func(*gorm.DB) error) *gormigrate.Migration {
	return &gormigrate.Migration{ID: id, Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, 30*time.Second)
		defer cancel()
		return retryOwnerMigration(ctx, func() error {
			return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				for _, q := range []string{ownerSearchPath, "SET LOCAL lock_timeout = '500ms'", ownerStatementTimeout} {
					if err := tx.Exec(q).Error; err != nil {
						return err
					}
				}
				return install(tx)
			})
		})
	}, Rollback: func(*gorm.DB) error { return errors.New("control owner proofs must survive rollback") }}
}

// retryOwnerMigration runs attempt until it succeeds, fails with anything but
// a lock timeout or deadlock, or has used ownerMigrationAttempts, with a
// jittered pause between attempts.
func retryOwnerMigration(ctx context.Context, attempt func() error) error {
	for n := 1; ; n++ {
		err := attempt()
		if n == ownerMigrationAttempts || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100*time.Millisecond + rand.N(200*time.Millisecond)):
			log.Warn().Err(err).Int("attempt", n+1).Msg("Retrying rolled-back device-management migration transaction")
		}
	}
}

func NewControlIdentityV20Schema() *gormigrate.Migration {
	return ownerMigration("20270405000104", func(tx *gorm.DB) error {
		for _, ddl := range []string{deviceControlIdentityV20Snapshot{}.ddl(), deviceControlReleaseV20Snapshot{}.ddl(), ownerLock} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return checkOwnerTables(tx)
	})
}

const ownerLock = `LOCK TABLE "device-management".control_activation_identities, "device-management".control_activation_releases IN SHARE ROW EXCLUSIVE MODE`

func checkOwnerTables(tx *gorm.DB) error {
	if err := checkControlTable(tx, "control_activation_identities", "c51c2cf1e5e2b1ccd0bb79ecd4779e7c387d33ea03ef14b086a9496acd1e4abc"); err != nil {
		return err
	}
	return checkControlTable(tx, "control_activation_releases", "e0751835bbb469c6da411b580ca65ce621bca2a0ec5190c7dd999110fc962d73")
}

// Fingerprint the complete, ordered catalog projection, including validated CHECK
// expressions and index keys. No OIDs, schema search path or data enter the digest.
// This is also usable in the read-only readiness transaction.
const controlTableCatalog = `WITH rel AS (
 SELECT c.* FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='device-management' AND c.relname=?
), facts(v) AS (
 SELECT concat_ws('|','table',relkind,relpersistence,relrowsecurity,relforcerowsecurity,relispartition,relhasrules,relhassubclass) FROM rel
 UNION ALL SELECT concat_ws('|','column',attnum,attname,format_type(atttypid,atttypmod),attnotnull,atthasdef,attidentity,attgenerated,attisdropped,attcollation=typcollation)
 FROM rel JOIN pg_catalog.pg_attribute ON attrelid=rel.oid JOIN pg_catalog.pg_type ON atttypid=pg_type.oid WHERE attnum>0
 UNION ALL SELECT concat_ws('|','constraint',conname,convalidated,pg_get_constraintdef(k.oid))
 FROM rel JOIN pg_catalog.pg_constraint k ON conrelid=rel.oid
 UNION ALL SELECT concat_ws('|','index',indisvalid,indisready,indislive,indisunique,indisprimary,indkey,indoption,indnullsnotdistinct,
   indpred IS NULL,indexprs IS NULL,indnkeyatts,indclass,indcollation,amname)
 FROM rel JOIN pg_catalog.pg_index ON indrelid=rel.oid JOIN pg_catalog.pg_class i ON i.oid=indexrelid JOIN pg_catalog.pg_am ON pg_am.oid=i.relam
 UNION ALL SELECT 'trigger|'||tgname FROM rel JOIN pg_catalog.pg_trigger ON tgrelid=rel.oid
)
SELECT coalesce(encode(sha256(convert_to(string_agg(v,E'\n' ORDER BY v COLLATE "C"),'UTF8')),'hex'),'') FROM facts`

func checkControlTable(tx *gorm.DB, table string, accepted ...string) error {
	if checked, _ := tx.Statement.Context.Value(checkedCatalogKey{}).(bool); checked {
		return nil
	}
	var digest string
	query := controlTableCatalog
	if table != "control_writer_admission" && table != "control_writer_generations" {
		var err error
		query, err = writerTableCatalog(tx, query)
		if err != nil {
			return err
		}
	}
	if err := tx.Raw(query, table).Scan(&digest).Error; err != nil {
		return err
	}
	if !slices.Contains(accepted, digest) {
		return fmt.Errorf("unexpected device control catalog for %s (%s)", table, digest)
	}
	return nil
}

type checkedCatalogKey struct{}

// WithCheckedCatalog marks a read whose tables CheckReleaseCatalog inspected within the last
// second. Everything else inspects the catalog in its own snapshot.
func WithCheckedCatalog(ctx context.Context) context.Context {
	return context.WithValue(ctx, checkedCatalogKey{}, true)
}

// CheckReleaseCatalog covers the guard and the route table the release evidence reads.
func CheckReleaseCatalog(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := CheckControlGuardV20(tx); err != nil {
		return err
	}
	return CheckControlRouteExclusions(tx)
}
