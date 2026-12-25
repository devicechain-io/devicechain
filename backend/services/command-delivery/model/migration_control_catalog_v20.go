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

	"github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// Fingerprint ordered columns, validated constraints and keys without OIDs,
// table data or locale ordering. The same read-only probe runs at ACK.
const commandShapesV20 = `SELECT c.relname AS name, encode(sha256(convert_to(jsonb_build_array(
  (SELECT jsonb_agg(jsonb_build_array(a.attname, format_type(a.atttypid,a.atttypmod),
     a.attnotnull,a.atthasdef,a.attidentity,a.attgenerated,a.attisdropped,a.attcollation=t.typcollation)
     ORDER BY a.attnum) FROM pg_attribute a LEFT JOIN pg_type t ON t.oid=a.atttypid
     WHERE a.attrelid=c.oid AND a.attnum>0),
  (SELECT jsonb_agg(jsonb_build_array(k.conname, k.convalidated, pg_get_constraintdef(k.oid))
     ORDER BY k.conname::text COLLATE "C") FROM pg_constraint k WHERE k.conrelid=c.oid),
  (SELECT jsonb_agg(jsonb_build_array(i.indisprimary,i.indisunique,i.indisvalid,i.indisready,i.indislive,i.indkey::text)
     ORDER BY i.indkey::text COLLATE "C") FROM pg_index i WHERE i.indrelid=c.oid)
)::text,'UTF8')),'hex') AS digest
FROM pg_class c
WHERE c.relnamespace='"command-delivery"'::regnamespace
  AND c.relname IN ('control_activation_identities','control_activation_releases','control_activation_stages','control_admission_policies')
  AND c.relkind='r' AND c.relpersistence='p' AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity
  AND NOT c.relispartition AND NOT c.relhasrules AND NOT c.relhassubclass
  AND NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal
    AND (tgname <> 'dc_admit_control_writer' OR to_regclass('"command-delivery".control_writer_admission') IS NULL))`

var ownerShapesV20 = map[string]string{
	"control_activation_identities": "45e5f73be21b1ff6940732e5661158a30b627735419f80bda6248ded33f44923",
	"control_activation_releases":   "0d6c92d69bbbf7ca5d5df35921712f065fef56c89fd888377642ebb7ccfb57f4",
}

func verifyCommandShapes(tx *gorm.DB, want map[string]string) error {
	if _, err := writerTableCatalog(tx, ""); err != nil {
		return err
	}
	var rows []struct{ Name, Digest string }
	if err := tx.Raw(commandShapesV20).Scan(&rows).Error; err != nil {
		return err
	}
	for table, digest := range want {
		if !slices.ContainsFunc(rows, func(row struct{ Name, Digest string }) bool {
			return row.Name == table && row.Digest == digest
		}) {
			return fmt.Errorf("unexpected command activation catalog for %s", table)
		}
	}
	return nil
}

const commandTriggersV20 = `WITH actual AS (
  SELECT c.relname AS "Table", t.tgname AS "Trigger", t.tgtype AS "EventMask", t.tgenabled AS "Enabled",
    p.proname AS "Function", encode(sha256(convert_to(p.prosrc,'UTF8')),'hex') AS "SourceSHA256",
    coalesce(t.tgnewtable::text,'') AS "NewTable",
    CASE WHEN p.proconfig IS NULL THEN '' WHEN p.proconfig=ARRAY['search_path=pg_catalog'] THEN 'pg_catalog' ELSE 'invalid' END AS "SearchPath",
    (NOT t.tgisinternal AND t.tgqual IS NULL AND t.tgattr::text='' AND t.tgnargs=0 AND t.tgoldtable IS NULL
      AND p.pronamespace=c.relnamespace AND p.pronargs=0 AND p.prorettype='trigger'::regtype
      AND p.provolatile='v' AND NOT p.prosecdef AND l.lanname='plpgsql'
      AND c.relkind='r' AND c.relpersistence='p') AS valid
  FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
  JOIN pg_proc p ON p.oid=t.tgfoid JOIN pg_language l ON l.oid=p.prolang
  WHERE c.relnamespace='"command-delivery"'::regnamespace
    AND (t.tgname <> 'dc_admit_control_writer' OR to_regclass('"command-delivery".control_writer_admission') IS NULL)
    AND c.relname IN ('commands','command_batches','command_control_verdicts')
)
SELECT coalesce((SELECT bool_and(valid) FROM actual),false)
  AND (SELECT jsonb_agg(to_jsonb(a)-'valid' ORDER BY "Trigger"::text COLLATE "C") FROM actual a) = ?::jsonb
  AND (SELECT count(*) FROM pg_proc WHERE pronamespace='"command-delivery"'::regnamespace
       AND proname='dc_require_control_enqueue') = ?
  AND (SELECT count(*) FROM pg_attribute WHERE attrelid='"command-delivery".command_control_verdicts'::regclass
       AND attname IN ('activation_epoch','policy_revision') AND NOT attisdropped AND NOT attnotnull
       AND atttypid='bigint'::regtype AND NOT atthasdef AND attidentity='')=2
  AND NOT EXISTS (SELECT FROM pg_db_role_setting s, unnest(s.setconfig) cfg
       WHERE (s.setdatabase=0 OR s.setdatabase=(SELECT oid FROM pg_database WHERE datname=current_database()))
       AND split_part(cfg,'=',1) IN ('dc.dispatch_nonce','dc.control_enqueue','devicechain.control_write','devicechain.attr_purge_tenant'))
  AND coalesce(current_setting('dc.dispatch_nonce',true),'')=''
  AND coalesce(current_setting('dc.control_enqueue',true),'')=''
  AND coalesce(current_setting('devicechain.control_write',true),'')=''
  AND coalesce(current_setting('devicechain.attr_purge_tenant',true),'')=''`

func inspectCommandGuard(tx *gorm.DB, step commandGuardStep) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := verifyCommandShapes(tx, ownerShapesV20); err != nil {
		return err
	}
	triggers, err := controljournal.BridgeTriggersV20(controljournal.CommandDelivery)
	if err != nil {
		return err
	}
	policy := "7aedd13f5d5b38b6069cc3bda9c0f0f433f7f90f837700040e08686babbf780f"
	enqueue := 0
	if step == completeGuard {
		policy = "50a52780702d066ec8c1b488bd5a9d3498037274a5969f4f9a2426e5ae918d7e"
	}
	if step >= dispatchGuard {
		for i, trigger := range triggers {
			if trigger.Function == "dc_require_dispatch_control_v2" {
				triggers[i].SourceSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(dispatchSourceV20)))
			}
		}
	}
	if step >= batchGuard {
		enqueue = 1
		for table, name := range map[string]string{"commands": "dc_require_control_enqueue", "command_batches": "dc_require_control_batch_enqueue"} {
			if step == batchGuard && table == "commands" {
				continue
			}
			triggers = append(triggers, controljournal.BridgeTrigger{
				GuardTrigger: controljournal.GuardTrigger{Table: table, Trigger: name, EventMask: 4},
				Enabled:      "A", Function: "dc_require_control_enqueue", SourceSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(enqueueSourceV20))),
				NewTable: "inserted",
			})
		}
	}
	if err := verifyCommandShapes(tx, map[string]string{
		"control_activation_stages":  "3f1b7dfd9991d4b3b28e5fc8aad537c25e96a97c59068a089e995329583b16e4",
		"control_admission_policies": policy,
	}); err != nil {
		return err
	}
	slices.SortFunc(triggers, func(a, b controljournal.BridgeTrigger) int { return strings.Compare(a.Trigger, b.Trigger) })
	expected, err := json.Marshal(triggers)
	if err != nil {
		return err
	}
	var ok bool
	if err := tx.Raw(commandTriggersV20, string(expected), enqueue).Scan(&ok).Error; err != nil {
		return err
	}
	if !ok {
		return errors.New("unexpected command triggers, verdict stamps or marker defaults")
	}
	return nil
}
