// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewIssuerSchema())

// Frozen snapshots. The NULL-only tenant marker lets old purge planners
// classify the instance-wide registry without ever erasing a process.
type issuerBootSnapshot struct {
	TenantId       *string
	PodUID, BootID string
	Generation     int64
	Retired        bool
}

func (issuerBootSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "update-management".control_issuer_boots (
 tenant_id varchar(128) CHECK (tenant_id IS NULL),
 pod_uid text NOT NULL CHECK (length(btrim(pod_uid)) > 0),
 boot_id text PRIMARY KEY CHECK (length(btrim(boot_id)) > 0),
 generation bigint NOT NULL UNIQUE CHECK (generation > 0),
 retired boolean NOT NULL
)`
}

type issuerFenceSnapshot struct {
	TenantId, State                     string
	Generation, Registry, ProofRound    int64
	BindingHash, CensusHash             []byte
	FencedAt                            time.Time
	QuiescedAt, CommittedAt, ReleasedAt *time.Time
}

func (issuerFenceSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "update-management".control_issuer_fences (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 state text NOT NULL CHECK (state IN ('FENCED','QUIESCED','COMMITTED','RELEASED')),
 generation bigint NOT NULL CHECK (generation > 0),
 registry bigint NOT NULL CHECK (registry > 0),
 proof_round bigint NOT NULL CHECK (proof_round > 0),
 binding_hash bytea NOT NULL CHECK (octet_length(binding_hash) = 32),
 census_hash bytea NOT NULL CHECK (octet_length(census_hash) = 32),
 fenced_at timestamptz NOT NULL,
 quiesced_at timestamptz,
 committed_at timestamptz,
 released_at timestamptz,
 PRIMARY KEY (tenant_id, generation),
 CONSTRAINT issuer_times CHECK (
  (quiesced_at IS NULL) = (state = 'FENCED') AND
  (committed_at IS NOT NULL) = (state IN ('COMMITTED','RELEASED')) AND
  (released_at IS NOT NULL) = (state = 'RELEASED') AND
  quiesced_at >= fenced_at AND committed_at >= quiesced_at + interval '910 seconds' AND released_at >= committed_at)
)`
}

type issuerReceiptSnapshot struct {
	TenantId, PodUID, BootID                   string
	Incarnation, Epoch, ProofRound, Generation int64
	CensusHash, Evidence                       []byte
	ObservedAt, ValidUntil                     time.Time
}

func (issuerReceiptSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "update-management".control_issuer_receipts (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 pod_uid text NOT NULL CHECK (length(btrim(pod_uid)) > 0),
 boot_id text NOT NULL CHECK (length(btrim(boot_id)) > 0),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 proof_round bigint NOT NULL CHECK (proof_round > 0),
 generation bigint NOT NULL CHECK (generation > 0),
 census_hash bytea NOT NULL CHECK (octet_length(census_hash) = 32),
 evidence bytea NOT NULL CHECK (octet_length(evidence) BETWEEN 1 AND 65536),
 observed_at timestamptz NOT NULL,
 valid_until timestamptz NOT NULL CHECK (valid_until > observed_at),
 PRIMARY KEY (tenant_id, incarnation, epoch, proof_round, pod_uid)
)`
}

type issuerWorkSnapshot struct {
	TenantId, WorkID, BootID string
	ErasureEpoch             int64
}

func (issuerWorkSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "update-management".control_issuer_work (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 work_id text NOT NULL CHECK (length(btrim(work_id)) > 0),
 boot_id text NOT NULL CHECK (length(btrim(boot_id)) > 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 PRIMARY KEY (tenant_id, work_id)
)`
}

// NewIssuerSchema installs only new tables. A missing marker replays all
// four CREATEs and checks even pre-existing tables before accepting them.
func NewIssuerSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270415000001", Migrate: func(db *gorm.DB) error {
		// SQLite fixtures run this chain but never participate in activation.
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		return db.Transaction(func(tx *gorm.DB) error {
			for _, q := range []string{
				"SET LOCAL lock_timeout = '500ms'",
				"SET LOCAL intervalstyle = 'postgres'",
				issuerBootSnapshot{}.ddl(), issuerFenceSnapshot{}.ddl(),
				issuerReceiptSnapshot{}.ddl(), issuerWorkSnapshot{}.ddl(),
				`LOCK TABLE "update-management".control_issuer_boots, "update-management".control_issuer_fences, "update-management".control_issuer_receipts, "update-management".control_issuer_work IN SHARE ROW EXCLUSIVE MODE`} {
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
			}
			return CheckIssuerCatalog(tx)
		})
	}}
}

// CheckIssuerCatalog pins the columns, constraints and usable keys as in
// the other activation owners. A disabled or partial catalog cannot attest idle.
func CheckIssuerCatalog(tx *gorm.DB) error {
	var got string
	if err := tx.Raw(issuerCatalog).Row().Scan(&got); err != nil {
		return err
	}
	if got != "eaadae9e3604bae420fcbffb8c97829a907ee8ea3abe70361ed21a42f31dba04" {
		return fmt.Errorf("unexpected OTA issuer catalog %s", got)
	}
	return nil
}

const issuerCatalog = `WITH rel AS (
 SELECT c.* FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='update-management' AND c.relname IN
 ('control_issuer_boots','control_issuer_fences','control_issuer_receipts','control_issuer_work')
), facts(v) AS (
 SELECT concat_ws('|',rel.relname,'table',relkind,relpersistence,relrowsecurity,relforcerowsecurity,relispartition,relhasrules,relhassubclass) FROM rel
 UNION ALL SELECT concat_ws('|',rel.relname,'column',attnum,attname,format_type(atttypid,atttypmod),attnotnull,atthasdef,attidentity,attgenerated,attisdropped,attcollation=typcollation)
 FROM rel JOIN pg_catalog.pg_attribute ON attrelid=rel.oid JOIN pg_catalog.pg_type ON atttypid=pg_type.oid WHERE attnum>0
 UNION ALL SELECT concat_ws('|',rel.relname,'constraint',conname,convalidated,pg_get_constraintdef(k.oid))
 FROM rel JOIN pg_catalog.pg_constraint k ON conrelid=rel.oid
 UNION ALL SELECT concat_ws('|',rel.relname,'index',indisvalid,indisready,indislive,indisunique,indisprimary,indkey,indoption,indnullsnotdistinct,
   indpred IS NULL,indexprs IS NULL,indnkeyatts,indclass,indcollation,amname)
 FROM rel JOIN pg_catalog.pg_index ON indrelid=rel.oid JOIN pg_catalog.pg_class i ON i.oid=indexrelid JOIN pg_catalog.pg_am ON pg_am.oid=i.relam
 UNION ALL SELECT 'trigger|'||tgname FROM rel JOIN pg_catalog.pg_trigger ON tgrelid=rel.oid
)
SELECT coalesce(encode(sha256(convert_to(string_agg(v,E'\n' ORDER BY v COLLATE "C"),'UTF8')),'hex'),'') FROM facts`
