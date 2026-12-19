// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlHoldIntentSchema())

// Store the signed messages as bytea. jsonb would rewrite their canonical bytes.
// A terminal answer occupies the slot until CD acknowledges reopen.
type controlHoldIntentSnapshot struct {
	TenantId, RequestID, Phase     string
	StartedAt                      time.Time
	Request, Seal, Drain, Decision []byte
	Blockers                       *int64
	Reopened                       bool
}

func (controlHoldIntentSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_hold_intents (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 request_id uuid NOT NULL,
 phase varchar(16) NOT NULL CHECK (phase IN ('PENDING','COMMITTED','CANCELLED')),
 started_at timestamptz NOT NULL CHECK (isfinite(started_at)),
 request bytea NOT NULL CHECK (octet_length(request) BETWEEN 1 AND 1048576),
 seal bytea NOT NULL CHECK (octet_length(seal) BETWEEN 1 AND 65536),
 drain bytea CHECK (octet_length(drain) BETWEEN 1 AND 65536),
 decision bytea CHECK (octet_length(decision) BETWEEN 1 AND 65536),
 blockers bigint CHECK (blockers >= 0),
 reopened boolean NOT NULL DEFAULT false,
 PRIMARY KEY (tenant_id, request_id),
 CHECK ((phase = 'PENDING') = (decision IS NULL)),
 CHECK (phase <> 'COMMITTED' OR drain IS NOT NULL),
 CHECK (phase <> 'CANCELLED' OR drain IS NULL),
 CHECK (NOT reopened OR phase <> 'PENDING')
)`
}

func NewControlHoldIntentSchema() *gormigrate.Migration {
	return ownerMigration("20270405000120", func(tx *gorm.DB) error {
		if err := tx.Exec(controlHoldIntentSnapshot{}.ddl()).Error; err != nil {
			return err
		}
		if err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS control_hold_outstanding ON "device-management".control_hold_intents (tenant_id) WHERE NOT reopened`).Error; err != nil {
			return err
		}
		return CheckControlHoldIntents(tx)
	})
}

// CheckControlHoldIntents also pins the partial predicate and the default,
// which the shared fingerprint records only as present or absent.
func CheckControlHoldIntents(tx *gorm.DB) error {
	if err := checkControlTable(tx, "control_hold_intents", "6328faebecdba0e825ebbceb2a203226c898b9ab7d1f87d6592222f29e5e460e"); err != nil {
		return err
	}
	var valid bool
	if err := tx.Raw(`SELECT EXISTS (
 SELECT FROM pg_catalog.pg_index i
 JOIN pg_catalog.pg_attrdef d ON d.adrelid=i.indrelid
 JOIN pg_catalog.pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum
 WHERE i.indrelid='"device-management".control_hold_intents'::regclass
 AND i.indexrelid='"device-management".control_hold_outstanding'::regclass
 AND pg_get_expr(i.indpred,i.indrelid)='(NOT reopened)'
 AND a.attname='reopened' AND pg_get_expr(d.adbin,d.adrelid)='false')`).Scan(&valid).Error; err != nil {
		return err
	}
	if !valid {
		return errors.New("invalid control hold outstanding predicate or default")
	}
	return nil
}
