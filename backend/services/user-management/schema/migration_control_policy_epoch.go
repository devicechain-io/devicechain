// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlPolicyEpochGuard())

type controlPolicyEpochSnapshot struct {
	TenantID                 string
	Revision                 int64
	Requested, Actor, Reason string
	CreatedAt                time.Time
}

func (controlPolicyEpochSnapshot) TableName() string {
	return "iam_control_admission_policy_revisions"
}

// A version, not a count. Only the row's MVCC version matters. The NULL
// tenant column lets a v1.18 purge classify the table and match no rows.
// policyEpochVersionTable creates it; the tags restate that DDL so the
// repository's tenant-table derivation sees a model.
type policyEpochVersionSnapshot struct {
	Singleton bool    `gorm:"primaryKey;check:singleton"`
	TenantID  *string `gorm:"size:128;check:tenant_id IS NULL"`
}

func (policyEpochVersionSnapshot) TableName() string { return "iam_control_policy_epoch_version" }

const policyEpochVersionTable = `CREATE TABLE iam_control_policy_epoch_version (
	singleton boolean PRIMARY KEY CHECK (singleton),
	tenant_id varchar(128) CHECK (tenant_id IS NULL)
)`

const markPolicyEpochBody = `
BEGIN
	IF NEW.finished_at IS NULL AND (TG_OP = 'INSERT' OR OLD.finished_at IS NOT NULL OR OLD.tenant_id <> NEW.tenant_id) THEN
		INSERT INTO "user-management".iam_control_policy_epoch_version VALUES (true)
		ON CONFLICT (singleton) DO UPDATE SET singleton = true;
	END IF;
	RETURN NEW;
END;
`

// INSERT's ROW EXCLUSIVE conflicts with the coordinator's SHARE ROW EXCLUSIVE
// from before it reads either revision until PREPARE commits. READ COMMITTED
// sees new requests after that wait. A fixed snapshot can miss an INSERT
// entirely, even with FOR SHARE. Probe the unique version instead: PostgreSQL
// raises 40001 on an ON CONFLICT winner invisible to this snapshot. Before
// the first open, remove the probe so even a snapshot predating installation
// can append. Only an opener leaves a version behind, renewed on every open.
//
// Only the coordinator records COMMIT before its append. Require the
// inserting backend to still own that event's transaction ID, including
// when placement took a savepoint (xmin can be a subtransaction ID).
// An old setter could otherwise match a return to SHADOW exactly.
// An instance append changes every stamp.
const policyEpochBody = `
BEGIN
	IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
		BEGIN
			INSERT INTO "user-management".iam_control_policy_epoch_version VALUES (true)
			ON CONFLICT (singleton) DO NOTHING;
			IF FOUND THEN
				-- Roll back just the probe now, releasing its unique key.
				RAISE SQLSTATE 'ZP001';
			END IF;
		EXCEPTION WHEN SQLSTATE 'ZP001' THEN NULL;
		END;
	END IF;
	IF EXISTS (
		SELECT FROM "user-management".iam_control_activation_requests r
		WHERE r.finished_at IS NULL AND (NEW.tenant_id = '' OR r.tenant_id = NEW.tenant_id)
		AND NOT (
			r.tenant_id = NEW.tenant_id AND r.phase = 'QUIESCE'
			AND r.target = NEW.requested AND r.expected_revision = NEW.revision - 1
			AND r.actor = NEW.actor AND r.reason = NEW.reason
			AND EXISTS (
				SELECT FROM "user-management".iam_control_activation_events e
				WHERE e.tenant_id = r.tenant_id AND e.incarnation = r.incarnation
				AND e.epoch = r.epoch AND e.revision = r.revision AND e.step = 'COMMIT'
				AND EXISTS (
					SELECT FROM pg_locks WHERE locktype = 'transactionid'
					AND transactionid = e.xmin AND pid = pg_backend_pid()
					AND mode = 'ExclusiveLock' AND granted
				)
			)
		)
	) THEN
		RAISE EXCEPTION 'control policy is fenced by an open activation' USING ERRCODE = '23514';
	END IF;
	RETURN NEW;
END;
`

const policyEpochTrigger = `CREATE TRIGGER guard_control_policy_epoch
	BEFORE INSERT ON iam_control_admission_policy_revisions
	FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_policy_epoch()`

const markPolicyEpochTrigger = `CREATE TRIGGER mark_control_policy_epoch
	AFTER INSERT OR UPDATE ON iam_control_activation_requests
	FOR EACH ROW EXECUTE FUNCTION "user-management".mark_control_policy_epoch()`

func NewControlPolicyEpochGuard() *gormigrate.Migration {
	const id = "20270410000011"
	fenced := journalMigrationV20(id, func(tx *gorm.DB) error {
		table := controlPolicyEpochSnapshot{}.TableName()
		// Requests first: a tenant purge deletes in catalog order, requests
		// before policy revisions, in one transaction. The other order waits
		// in a cycle with it. No coordinator runs before this migration.
		if err := tx.Exec("LOCK TABLE iam_control_activation_requests, " + table + " IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		return installPolicyEpoch(tx)
	})
	return &gormigrate.Migration{ID: id, Rollback: fenced.Rollback, Migrate: func(db *gorm.DB) error {
		// A provider's lease check and the entire chain share one transaction.
		// Preserve its original callback, including the local search path.
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open || db.Dialector.Name() == "sqlite" {
			return fenced.Migrate(db)
		}
		var installed bool
		if err := db.Raw(`SELECT pg_catalog.to_regclass('"user-management".iam_control_policy_epoch_version') IS NOT NULL`).Row().Scan(&installed); err != nil {
			return err
		}
		if installed {
			return journalMigrationV20(id, verifyPolicyEpoch).Migrate(db)
		}
		// Seed the MVCC witness and publish both ends of the fixed-snapshot
		// protocol together. Purge takes these locks in catalog order.
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive, []string{
			`"user-management".iam_control_activation_requests`, `"user-management".iam_control_admission_policy_revisions`,
		}, func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
				return err
			}
			return installPolicyEpoch(tx)
		})
	}}
}

const epochPolicyDDL = policyTableV20 + policyModeV20 + "))"

func installPolicyEpoch(tx *gorm.DB) error {
	table := controlPolicyEpochSnapshot{}.TableName()
	// The table shape is unchanged from the frozen policy migration.
	// Accept only the predecessor or a complete installation after a lost marker.
	before, err := journalMatches(tx, table, epochPolicyDDL)
	if err != nil {
		return err
	}
	if before {
		for _, stmt := range []string{
			policyEpochVersionTable,
			`INSERT INTO iam_control_policy_epoch_version SELECT true
					WHERE EXISTS (SELECT FROM iam_control_activation_requests WHERE finished_at IS NULL)`,
			`CREATE FUNCTION "user-management".mark_control_policy_epoch()
					RETURNS trigger LANGUAGE plpgsql VOLATILE SET search_path = pg_catalog, pg_temp
					AS $$` + markPolicyEpochBody + `$$`,
			markPolicyEpochTrigger,
			"ALTER TABLE iam_control_activation_requests ENABLE ALWAYS TRIGGER mark_control_policy_epoch",
			`CREATE FUNCTION "user-management".guard_control_policy_epoch()
					RETURNS trigger LANGUAGE plpgsql VOLATILE SET search_path = pg_catalog, pg_temp
					AS $$` + policyEpochBody + `$$`,
			policyEpochTrigger,
			"ALTER TABLE " + table + " ENABLE ALWAYS TRIGGER guard_control_policy_epoch",
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
	}
	return verifyPolicyEpoch(tx)
}

func verifyPolicyEpoch(tx *gorm.DB) error {
	table := controlPolicyEpochSnapshot{}.TableName()
	if err := verifyJournalTable(tx, table, epochPolicyDDL, policyEpochTrigger); err != nil {
		return err
	}
	if err := verifyJournalTable(tx, policyEpochVersionSnapshot{}.TableName(), policyEpochVersionTable); err != nil {
		return err
	}
	for _, guard := range []struct {
		table, name, body string
		mask              int
	}{
		{table, "guard_control_policy_epoch", policyEpochBody, 7},
		{"iam_control_activation_requests", "mark_control_policy_epoch", markPolicyEpochBody, 21},
	} {
		var valid bool
		if err := tx.Raw(`SELECT EXISTS (
				SELECT FROM pg_trigger t JOIN pg_proc p ON p.oid = t.tgfoid
				JOIN pg_language l ON l.oid = p.prolang
				WHERE t.tgrelid = ?::regclass
				AND t.tgname = ? AND t.tgenabled = 'A' AND t.tgtype = ?
				AND t.tgqual IS NULL AND t.tgnargs = 0 AND t.tgattr = '' AND NOT t.tgisinternal
				AND p.oid = ?::regprocedure
				AND l.lanname = 'plpgsql' AND p.provolatile = 'v' AND NOT p.prosecdef
				AND p.proconfig = ARRAY['search_path=pg_catalog, pg_temp'] AND p.prosrc = ?
			)`, guard.table, guard.name, guard.mask, guard.name+"()", guard.body).Scan(&valid).Error; err != nil {
			return err
		}
		if !valid {
			return errors.New("unexpected control policy epoch guard: " + guard.name)
		}
	}
	return nil
}
