// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDispatchGateSchema())

type dispatchGateSnapshot struct {
	TenantID, State, IntentID                                                            string
	Incarnation, Epoch, Revision, Sequence, OperationSequence, Generation, CoverageEpoch int64
	PlacementGroup                                                                       int32
	PlacementEpoch, DMErasureEpoch, CDErasureEpoch                                       int64
	DecisionHash                                                                         []byte
}
type dispatchReservationSnapshot struct {
	TenantID, RequestID, ReservationID, WinningNonce, Device, Attempt, Original, State string
	Incarnation, Sequence, CommandID                                                   int64
	StartBefore                                                                        time.Time
	SendHash                                                                           []byte
	Rejected                                                                           bool
}
type handoffReceiptSnapshot struct {
	TenantID, RequestID, Phase, Producer, Envelope string
	Incarnation, Sequence                          int64
	Digest                                         []byte
}

const gateTables = `CREATE TABLE "command-delivery".command_dispatch_gates (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 placement_group integer NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 dm_erasure_epoch bigint NOT NULL CHECK (dm_erasure_epoch >= 0),
 cd_erasure_epoch bigint NOT NULL CHECK (cd_erasure_epoch >= 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 revision bigint NOT NULL CHECK (revision > 0),
 sequence bigint NOT NULL CHECK (sequence > 0),
 state text NOT NULL CHECK (state IN ('OPEN','SEALED','DRAINED')),
 intent_id text NOT NULL,
 operation_sequence bigint NOT NULL CHECK (operation_sequence >= 0),
 generation bigint NOT NULL CHECK (generation >= 0),
 coverage_epoch bigint NOT NULL CHECK (coverage_epoch >= 0),
 decision_hash bytea CHECK (octet_length(decision_hash) = 32),
 PRIMARY KEY (tenant_id),
 CHECK ((state = 'OPEN') = (intent_id = ''))
);
CREATE TABLE "command-delivery".command_dispatch_reservations (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 request_id uuid NOT NULL,
 reservation_id uuid NOT NULL,
 winning_nonce text NOT NULL CHECK (winning_nonce <> ''),
 sequence bigint NOT NULL CHECK (sequence > 0),
 command_id bigint NOT NULL CHECK (command_id > 0),
 device text NOT NULL CHECK (device <> ''),
 attempt text NOT NULL,
 original text NOT NULL,
 state text NOT NULL CHECK (state IN ('RESERVED','IN_FLIGHT','UNKNOWN','NOT_SENT','HANDED_OFF')),
 start_before timestamptz NOT NULL CHECK (isfinite(start_before)),
 send_hash bytea CHECK (octet_length(send_hash) = 32),
 rejected boolean NOT NULL DEFAULT false,
 PRIMARY KEY (tenant_id, incarnation, request_id),
 CONSTRAINT dispatch_reservation_id UNIQUE (tenant_id, incarnation, reservation_id),
 CONSTRAINT dispatch_winning_nonce UNIQUE (tenant_id, incarnation, winning_nonce),
 CHECK (reservation_id <> request_id),
 CONSTRAINT dispatch_rejected_send CHECK (NOT rejected OR (state = 'NOT_SENT' AND send_hash IS NOT NULL))
);
CREATE UNIQUE INDEX dispatch_unresolved_command ON "command-delivery".command_dispatch_reservations (tenant_id, command_id)
 WHERE state IN ('RESERVED','IN_FLIGHT','UNKNOWN');
CREATE TABLE "command-delivery".control_handoff_receipts (
 tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 request_id uuid NOT NULL,
 phase text NOT NULL CHECK (phase <> ''),
 sequence bigint NOT NULL CHECK (sequence > 0),
 producer text NOT NULL CHECK (producer <> ''),
 envelope text NOT NULL CHECK (envelope <> ''),
 digest bytea NOT NULL CHECK (octet_length(digest) = 32),
 PRIMARY KEY (tenant_id, incarnation, request_id, phase)
);`

// Preserve the frozen 107 coverage, policy, enqueue and legacy predicates.
// xmin ties the reservation to this writer, even if a nonce is replayed.
const reservationPredicate = `        AND EXISTS (
          SELECT FROM "command-delivery".command_dispatch_gates g
          JOIN "command-delivery".command_dispatch_reservations a USING (tenant_id, incarnation, sequence)
          JOIN "command-delivery".control_activation_identities i USING (tenant_id, incarnation)
          CROSS JOIN LATERAL (SELECT a.attempt::jsonb AS doc) x
          WHERE g.tenant_id = OLD.tenant_id AND g.state = 'OPEN'
            AND (g.epoch,g.revision,g.placement_group,g.placement_epoch,g.cd_erasure_epoch,g.dm_erasure_epoch)
              = (active_epoch,active_revision,i.placement_group,owner_placement,owner_erasure,f.source_epoch)
            AND f.generation >= g.generation AND f.coverage_epoch >= g.coverage_epoch
            AND a.command_id = OLD.id AND a.device = OLD.device_token AND a.state = 'RESERVED'
            AND a.xmin = pg_current_xact_id()::xid AND a.start_before > checked_at
            AND a.winning_nonce = NEW.dispatch_nonce AND x.doc->>'WinningNonce' = NEW.dispatch_nonce
            AND x.doc->>'ReservationID' = a.reservation_id::text
            AND x.doc#>>'{Request,Binding,RequestID}' = a.request_id::text
            AND x.doc#>>'{Request,Binding,GateSequence}' = g.sequence::text
            AND x.doc#>>'{Request,CommandToken}' = OLD.token
            AND x.doc#>>'{Request,PreviousNonce}' = COALESCE(OLD.dispatch_nonce,'')
            AND x.doc->>'PreviousStatus' = OLD.status AND x.doc->>'CommandID' = OLD.id::text
            AND (x.doc->>'CreatedAt')::timestamptz = OLD.created_at
            AND x.doc->>'DeviceToken' = OLD.device_token AND x.doc->>'Point' = OLD.name
            AND x.doc#>>'{Effect,Kind}' = v.kind AND x.doc#>>'{Effect,Stamp,Class}' = v.class
            AND x.doc#>>'{Effect,Stamp,Writer}' = v.writer
            AND x.doc->'PayloadHash' = to_jsonb(ARRAY(SELECT get_byte(sha256(convert_to(COALESCE(OLD.payload::text,''),'UTF8')),n) FROM generate_series(0,31) n))
            AND x.doc#>>'{Admission,Generation}' = f.generation::text
            AND x.doc#>>'{Admission,FloorCoverageEpoch}' = f.coverage_epoch::text
            AND x.doc#>'{Admission,DeviceCoverage}' = v.decision::jsonb->'DeviceCoverage'
            AND x.doc#>>'{Admission,CoverageEpoch}' = v.decision::jsonb->>'CoverageEpoch'
            AND x.doc#>>'{Admission,Result}' = v.decision::jsonb->>'Result'
            AND (x.doc#>>'{Admission,ObservedAt}')::timestamptz = v.read_at
            AND (x.doc->>'StartBefore')::timestamptz = a.start_before
            AND a.start_before <= expires
          FOR UPDATE OF g
        )
`

const rearmPredicate = `  IF TG_OP = 'UPDATE' AND OLD.status = 'SENT' AND NEW.status IN ('QUEUED','HELD','PARKED')
     AND EXISTS (SELECT FROM "command-delivery".command_dispatch_reservations
       WHERE tenant_id=OLD.tenant_id AND command_id=OLD.id
         AND (state IN ('RESERVED','IN_FLIGHT','UNKNOWN') OR rejected AND winning_nonce=OLD.dispatch_nonce)) THEN
    RETURN NULL;
  END IF;
`

// A re-pull which never began goes back to the hand-out before it. Only the
// transaction that records that outcome may do so, to exactly that state. The
// nonce stays spent.
const compensatePredicate = `  IF TG_OP = 'UPDATE' AND OLD.status = 'SENT' AND NEW.status = 'SENT'
     AND OLD.delivered_time IS NULL AND NEW.delivered_time IS NULL
     AND NEW.dispatch_nonce = OLD.dispatch_nonce AND NEW.delivery_attempts = OLD.delivery_attempts - 1
     AND EXISTS (SELECT FROM "command-delivery".command_dispatch_reservations a
       CROSS JOIN LATERAL (SELECT a.attempt::jsonb AS doc, a.original::jsonb AS before) x
       WHERE a.tenant_id=OLD.tenant_id AND a.command_id=OLD.id AND a.state='NOT_SENT' AND NOT a.rejected
         AND a.winning_nonce=OLD.dispatch_nonce AND a.xmin = pg_current_xact_id()::xid
         AND x.doc->>'PreviousStatus' = 'SENT' AND x.doc#>>'{Request,Site}' = 'HTTP_PULL'
         AND (x.before#>>'{SentTime,Time}')::timestamptz = NEW.sent_time) THEN
    RETURN NEW;
  END IF;
`

func handoffSource() string {
	const rearm = "  IF TG_OP = 'UPDATE' AND NEW.status <> 'SENT' AND"
	const share = "      FOR SHARE OF f, v"
	const confirm = "  IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce"
	return strings.NewReplacer(rearm, rearmPredicate+rearm, confirm, compensatePredicate+confirm, share, reservationPredicate+share).Replace(dispatchSourceV20)
}

// A tenant purge deletes these rows only once nothing is unresolved. The
// reason and the attempt are in the message, because the purge reports that.
// The gate's own state does not matter then: the purge sends no decision, and
// no reservation can start under its fence.
const protectSource = `
DECLARE
  held uuid;
BEGIN
  IF TG_TABLE_NAME = 'command_dispatch_gates' THEN
    SELECT request_id INTO held FROM "command-delivery".command_dispatch_reservations
      WHERE tenant_id=OLD.tenant_id AND state IN ('RESERVED','IN_FLIGHT','UNKNOWN') ORDER BY sequence, request_id LIMIT 1;
  ELSIF OLD.state IN ('RESERVED','IN_FLIGHT','UNKNOWN') THEN
    held := OLD.request_id;
  END IF;
  IF held IS NOT NULL THEN
    RAISE EXCEPTION 'DISPATCH_ATTEMPT_UNRESOLVED: request %', held USING ERRCODE = '40001';
  END IF;
  RETURN OLD;
END;
`

const protectDDL = `CREATE FUNCTION "command-delivery".dc_protect_dispatch() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER AS $protect$` + protectSource + `$protect$;
CREATE TRIGGER dc_protect_gate BEFORE DELETE ON "command-delivery".command_dispatch_gates
 FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_dispatch();
ALTER TABLE "command-delivery".command_dispatch_gates ENABLE ALWAYS TRIGGER dc_protect_gate;
CREATE TRIGGER dc_protect_attempt BEFORE DELETE ON "command-delivery".command_dispatch_reservations
 FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_dispatch();
ALTER TABLE "command-delivery".command_dispatch_reservations ENABLE ALWAYS TRIGGER dc_protect_attempt;`

func NewDispatchGateSchema() *gormigrate.Migration {
	const id = "20270405000110"
	verified := commandMigrationV20(id, inspectHandoffGuard)
	return &gormigrate.Migration{ID: id, Rollback: verified.Rollback, Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		var fresh bool
		if err := db.Raw(`SELECT to_regclass('"command-delivery".command_dispatch_gates') IS NULL`).Scan(&fresh).Error; err != nil {
			return err
		}
		if !fresh {
			return verified.Migrate(db)
		}
		if err := inspectCommandGuard(db, completeGuard); err != nil {
			return err
		}
		// Only the commands branch changes. Publish the new tables, their
		// protection and the function that uses them in the same transaction.
		return rdb.AlterBusyTable(db.Statement.Context, db, writerSchema+"commands", func(tx *gorm.DB) error {
			if err := tx.Exec(gateTables + protectDDL + `CREATE OR REPLACE FUNCTION "command-delivery".dc_require_dispatch_control_v2() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER AS $control$` + handoffSource() + `$control$`).Error; err != nil {
				return err
			}
			return inspectHandoffGuard(tx)
		})
	}}
}

func inspectHandoffGuard(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := verifyCommandShapes(tx, ownerShapesV20); err != nil {
		return err
	}
	if err := verifyCommandShapes(tx, map[string]string{
		"control_activation_stages":  "3f1b7dfd9991d4b3b28e5fc8aad537c25e96a97c59068a089e995329583b16e4",
		"control_admission_policies": "50a52780702d066ec8c1b488bd5a9d3498037274a5969f4f9a2426e5ae918d7e",
	}); err != nil {
		return err
	}
	const extra = "'command_dispatch_gates','command_dispatch_reservations','control_handoff_receipts'"
	shapes := strings.Replace(commandShapesV20, "'control_activation_identities','control_activation_releases','control_activation_stages','control_admission_policies'", extra, 1)
	shapes = strings.Split(shapes, "AND NOT EXISTS (SELECT FROM pg_trigger")[0]
	var rows []struct{ Name, Digest string }
	if err := tx.Raw(shapes).Scan(&rows).Error; err != nil {
		return err
	}
	want := map[string]string{"command_dispatch_gates": "26c5a023363cc7ba89f832d32da3832cded62bf5a67fa9f2c6967d7122832260", "command_dispatch_reservations": "10d468642ee1bc8429dd6e74ee1f4105f7f58eb1195b8ee249c8a9f59088cbe1", "control_handoff_receipts": "cd15cf959fe64fcc28a07aa083db16b9f43a409e48312c8b7b1f6f3b07309ec9"}
	for _, r := range rows {
		if want[r.Name] == r.Digest {
			delete(want, r.Name)
		}
	}
	if len(want) != 0 {
		return errors.New("unexpected command dispatch storage")
	}
	// The shape covers the index keys, not which rows it constrains.
	var unresolved string
	if err := tx.Raw(`SELECT pg_get_expr(indpred, indrelid) FROM pg_index
 WHERE indexrelid = to_regclass('"command-delivery".dispatch_unresolved_command')`).Scan(&unresolved).Error; err != nil {
		return err
	}
	if unresolved != "(state = ANY (ARRAY['RESERVED'::text, 'IN_FLIGHT'::text, 'UNKNOWN'::text]))" {
		return errors.New("unexpected unresolved dispatch index")
	}
	triggers, err := controljournal.BridgeTriggersV20(controljournal.CommandDelivery)
	if err != nil {
		return err
	}
	for i, t := range triggers {
		if t.Function == "dc_require_dispatch_control_v2" {
			triggers[i].SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(handoffSource())))
		}
	}
	add := func(table, name, fn, src, rows string, mask int) {
		triggers = append(triggers, controljournal.BridgeTrigger{GuardTrigger: controljournal.GuardTrigger{Table: table, Trigger: name, EventMask: mask},
			Enabled: "A", Function: fn, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(src))), NewTable: rows})
	}
	add("commands", "dc_require_control_enqueue", "dc_require_control_enqueue", enqueueSourceV20, "inserted", 4)
	add("command_batches", "dc_require_control_batch_enqueue", "dc_require_control_enqueue", enqueueSourceV20, "inserted", 4)
	add("command_dispatch_gates", "dc_protect_gate", "dc_protect_dispatch", protectSource, "", 11)
	add("command_dispatch_reservations", "dc_protect_attempt", "dc_protect_dispatch", protectSource, "", 11)
	slices.SortFunc(triggers, func(a, b controljournal.BridgeTrigger) int { return strings.Compare(a.Trigger, b.Trigger) })
	expected, err := json.Marshal(triggers)
	if err != nil {
		return err
	}
	probe := strings.Replace(commandTriggersV20, "'commands','command_batches','command_control_verdicts'", "'commands','command_batches','command_control_verdicts',"+extra, 1)
	var ok bool
	if err := tx.Raw(probe, string(expected), 1).Scan(&ok).Error; err != nil {
		return err
	}
	if !ok {
		return errors.New("unexpected handoff triggers, verdict stamps or marker defaults")
	}
	return nil
}
