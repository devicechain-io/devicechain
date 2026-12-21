// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewCommandOwnerV20())

type commandControlBindingV20Snapshot struct {
	TenantID                                      string
	Incarnation                                   int64
	PlacementGroup                                int32
	PlacementEpoch, ErasureEpoch, Epoch, Revision int64
	RequestID, Target                             string
	BindingHash                                   []byte
}

type commandControlIdentityV20Snapshot struct {
	commandControlBindingV20Snapshot
	State                   string
	PreparedAt              time.Time
	CommittedAt, ReleasedAt *time.Time
}

type commandControlReleaseV20Snapshot struct {
	commandControlBindingV20Snapshot
	ReleaseHash, Authorization []byte
	ReleasedAt                 time.Time
}

const ownerColumnsV20 = `
  tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
  incarnation bigint NOT NULL CHECK (incarnation > 0),
  placement_group integer NOT NULL CHECK (placement_group >= 0),
  placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
  erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
  epoch bigint NOT NULL CHECK (epoch > 0),
  revision bigint NOT NULL CHECK (revision > 0),
  request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
  target varchar(16) NOT NULL CHECK (target IN ('SHADOW','ENFORCE')),
  binding_hash bytea NOT NULL CHECK (octet_length(binding_hash) = 32),`

const ownerTablesV20 = `CREATE TABLE "command-delivery".control_activation_identities (` + ownerColumnsV20 + `
  state varchar(16) NOT NULL CHECK (state IN ('PREPARED','COMMITTED','RELEASED')),
  prepared_at timestamptz NOT NULL CHECK (isfinite(prepared_at)),
  committed_at timestamptz,
  released_at timestamptz,
  PRIMARY KEY (tenant_id),
  CHECK ((state IN ('COMMITTED','RELEASED')) = (committed_at IS NOT NULL)),
  CHECK ((state = 'RELEASED') = (released_at IS NOT NULL)),
  CHECK (committed_at IS NULL OR (isfinite(committed_at) AND committed_at >= prepared_at)),
  CHECK (released_at IS NULL OR (isfinite(released_at) AND released_at >= committed_at))
);
CREATE TABLE "command-delivery".control_activation_releases (` + ownerColumnsV20 + `
  release_hash bytea NOT NULL CHECK (octet_length(release_hash) = 32),
  "authorization" bytea NOT NULL CHECK (octet_length("authorization") BETWEEN 1 AND 65536),
  released_at timestamptz NOT NULL CHECK (isfinite(released_at)),
  PRIMARY KEY (tenant_id, incarnation, epoch),
  UNIQUE (tenant_id, incarnation, request_id)
)`

func NewCommandOwnerV20() *gormigrate.Migration {
	return commandMigrationV20("20270405000106", func(tx *gorm.DB) error {
		var empty bool
		if err := tx.Raw(`SELECT to_regclass('"command-delivery".control_activation_identities') IS NULL
			AND to_regclass('"command-delivery".control_activation_releases') IS NULL`).Scan(&empty).Error; err != nil {
			return err
		}
		if empty {
			if err := tx.Exec(ownerTablesV20).Error; err != nil {
				return err
			}
		}
		// Partial storage is drift, never complete it silently.
		if err := tx.Exec(`LOCK TABLE "command-delivery".control_activation_identities,
			"command-delivery".control_activation_releases IN SHARE ROW EXCLUSIVE MODE`).Error; err != nil {
			return err
		}
		return verifyCommandShapes(tx, ownerShapesV20)
	})
}

// Both IDs have the bounded retry envelope of the frozen arm migration.
// Only retry a lock conflict, never retry a catalog mismatch.
func commandMigrationV20(id string, install func(*gorm.DB) error) *gormigrate.Migration {
	return boundedCommandMigration(id, 3, install)
}

func boundedCommandMigration(id string, attempts int, install func(*gorm.DB) error) *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: id,
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, 30*time.Second)
			defer cancel()
			for attempt := 1; ; attempt++ {
				err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if err := tx.Exec("SET LOCAL lock_timeout = '200ms'; SET LOCAL statement_timeout = '10s'").Error; err != nil {
						return err
					}
					return install(tx)
				})
				if attempt == attempts || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
					return err
				}
				select {
				case <-ctx.Done():
					return errors.Join(ctx.Err(), err)
				case <-time.After(100*time.Millisecond + rand.N(200*time.Millisecond)):
				}
			}
		},
		Rollback: func(*gorm.DB) error { return errors.New("command activation proofs must survive rollback") },
	}
}
