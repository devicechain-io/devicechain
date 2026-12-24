// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRecoverySchema())

type recoveryKeySnapshot struct {
	TenantId           string
	Incarnation, Epoch int64
	BindingHash        []byte
}

const recoveryKeyDDL = `
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 binding_hash bytea NOT NULL CHECK (octet_length(binding_hash) = 32),`

type recoveryUndoSnapshot struct {
	recoveryKeySnapshot
	Previous, PreviousHash []byte
}

func (recoveryUndoSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_activation_undo (` + recoveryKeyDDL + `
 previous bytea NOT NULL CHECK (octet_length(previous) BETWEEN 1 AND 65536),
 previous_hash bytea NOT NULL CHECK (previous_hash = sha256(previous)),
 PRIMARY KEY (tenant_id)
)`
}

type recoveryAbortSnapshot struct {
	recoveryKeySnapshot
	RequestID     string
	Authorization []byte
}

func (recoveryAbortSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_activation_aborts (` + recoveryKeyDDL + `
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 "authorization" bytea NOT NULL CHECK (octet_length("authorization") BETWEEN 1 AND 65536),
 PRIMARY KEY (tenant_id, incarnation, epoch),
 CONSTRAINT control_abort_request UNIQUE (tenant_id, incarnation, request_id)
)`
}

type recoveryHoldSnapshot struct {
	recoveryKeySnapshot
	ReturnedEpoch *int64
}

func (recoveryHoldSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".control_delivery_holds (` + recoveryKeyDDL + `
 returned_epoch bigint CHECK (returned_epoch > epoch),
 PRIMARY KEY (tenant_id)
)`
}

func NewControlRecoverySchema() *gormigrate.Migration {
	// Match the v1.18 purge's catalog order.
	tables := []string{
		writerSchema + "control_activation_aborts",
		writerSchema + "control_activation_undo",
		writerSchema + "control_delivery_holds",
	}
	install := func(tx *gorm.DB) error {
		for _, ddl := range []string{recoveryUndoSnapshot{}.ddl(), recoveryAbortSnapshot{}.ddl(), recoveryHoldSnapshot{}.ddl(),
			"LOCK TABLE " + strings.Join(tables, ", ") + " IN SHARE ROW EXCLUSIVE MODE"} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return CheckControlRecovery(tx)
	}
	m := commandMigrationV20("20270410000032", install)
	fenced := m.Migrate
	m.Migrate = func(db *gorm.DB) error {
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open || db.Dialector.Name() != "postgres" {
			return fenced(db)
		}
		// The advisory lock serializes creators. Only relations already
		// visible before this transaction can be busy with a purge.
		var existing []string
		for _, table := range tables {
			var exists bool
			if err := db.Raw("SELECT pg_catalog.to_regclass(?) IS NOT NULL", table).Row().Scan(&exists); err != nil {
				return err
			}
			if exists {
				existing = append(existing, table)
			}
		}
		if len(existing) == 0 {
			return fenced(db)
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive, existing, func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL statement_timeout = '10s'`).Error; err != nil {
				return err
			}
			return install(tx)
		})
	}
	return m
}

// CheckControlRecovery pins keys, checks, indexes and column shapes on replay
// and before an owner attests to the transaction.
func CheckControlRecovery(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_undo", "08e833ae0c2571f52d0239c5ac3996527eb604bb737307139502b1d3e11ab2ba"); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_aborts", "b7cd9f79105ac9e2244c0d821134d259f79ad1e102d098b9d2924cadde4a9a4c"); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_delivery_holds", "5bb68350954023eea98f7145aac313b18685cc092df822285fe662e10e86a184"); err != nil {
		return err
	}
	return nil
}

const recoveryTableCatalog = `WITH rel AS (
 SELECT c.* FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='command-delivery' AND c.relname=?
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

func checkControlTable(tx *gorm.DB, table, want string) error {
	if checked, _ := tx.Statement.Context.Value(checkedCatalogKey{}).(bool); checked {
		return nil
	}
	var digest string
	query := recoveryTableCatalog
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
	if digest != want {
		return fmt.Errorf("unexpected command recovery catalog for %s (%s)", table, digest)
	}
	return nil
}

// checkedCatalogKey marks a read whose tables a release check inspected within the last second
// (Journal.CheckRelease). Everything else inspects the catalog in its own snapshot.
type checkedCatalogKey struct{}
