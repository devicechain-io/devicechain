// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const (
	AffinityPurgeSchema = "device-state"
	AffinityPurgeMarker = "projection_affinity_bootstrap"
	AffinityPlantFence  = "plant_tenant_fence"
	AffinityLiftFence   = "lift_tenant_fence"
	AffinitySweep       = "sweep_tenant"
)

const affinitySchemaSQL = `"device-state".`

func affinityTenantLockKey(tenant string) int64 {
	return AdvisoryLockKey("device-state/projection-affinity/tenant/" + tenant)
}

// LockAffinityTenantWrite holds a shared erasure boundary until the bucket
// transaction ends. Mutations in different buckets can still run together.
func LockAffinityTenantWrite(tx *gorm.DB, tenant string) error {
	return tx.Exec("SELECT pg_catalog.pg_advisory_xact_lock_shared(?)", affinityTenantLockKey(tenant)).Error
}

// LockAffinityTenantPurge lets erasure wait for earlier writes before changing
// the tenant's fence or sweeping its rows.
func LockAffinityTenantPurge(tx *gorm.DB, tenant string) error {
	return tx.Exec("SELECT pg_catalog.pg_advisory_xact_lock(?)", affinityTenantLockKey(tenant)).Error
}

// The bodies qualify their table names. The pinned path makes their operators
// resolve in pg_catalog even when another role can create objects in device-state.
const affinityPurgeSearchPath = `pg_catalog`

const affinityPurgeForeignExecute = `a.privilege_type = 'EXECUTE' AND a.grantee <> p.proowner
	AND NOT EXISTS (SELECT 1 FROM pg_roles r WHERE r.oid = a.grantee AND r.rolname = current_database())`

// Check 11 approves these exact routine bodies with the pinned search path.
// The routines take just the tenant token. The purge transaction supplies its
// timestamps through local settings to preserve fence history and audit rekeying.
// Neither setting controls which tenant or table the routines can affect.
//
// The plant's conflict arm writes only a LIFTED fence (completed_at IS NOT NULL), so a
// pass that finds its fence standing writes no new row version; see tenantpurge.PlantFence.
//
// 🔴 A BODY CHANGE HERE IS A ROLLING-UPGRADE CHANGE. Check 11 approves only these exact
// bodies, so a pod refuses to start over any other. The bootstrap Job re-installs them
// (CREATE OR REPLACE) on every install and upgrade, before any pod of the release starts,
// and checks them in the same transaction, so this release's pods never meet an older body.
// The other direction is the hazard: a previous release's pod that restarts mid-roll meets
// THIS body and refuses unless its own list names it. The plant's state-change predicate
// was added before any tagged release shipped these routines, so no previous release holds
// an older body to approve. A body change is therefore approved by one release
// (affinityPurgeApprovedAhead) and installed by the next, which may stop approving the old
// one only once no release it can run beside installs it.
var affinityPurgeRoutines = []affinityPurgeRoutine{
	{name: AffinityPlantFence, result: "void", language: "sql", body: `
		INSERT INTO "device-state".purged_tenants (token, epoch, planted_at, completed_at)
		SELECT $1, pg_catalog.current_setting('devicechain.purge_epoch')::pg_catalog.timestamptz,
			pg_catalog.current_setting('devicechain.purge_at')::pg_catalog.timestamptz, NULL
		WHERE pg_catalog.btrim($1) <> ''
		ON CONFLICT (token, epoch) DO UPDATE SET completed_at = NULL
		WHERE purged_tenants.completed_at IS NOT NULL;
	`},
	{name: AffinityLiftFence, result: "void", language: "sql", body: `
		UPDATE "device-state".purged_tenants
		SET completed_at = pg_catalog.current_setting('devicechain.purge_at')::pg_catalog.timestamptz
		WHERE token = $1 AND completed_at IS NULL AND pg_catalog.btrim($1) <> '';
	`},
	{name: AffinitySweep, result: "jsonb", language: "plpgsql", body: affinitySweepBody()},
}

// affinityPurgeApprovedAhead are bodies check 11 approves that this release does NOT install:
// the next release's. A body change is approved one release before it is installed, so a pod
// of this release that restarts while the next one rolls out still starts over it.
//
// The next release keeps a device-state ownership fact that precedes the device's first
// report in a table of its own, pending_ownerships; the tenant purge must then delete it
// with the rest of the tenant's device-state rows, which changes the sweep body. This
// release neither creates that table nor installs that body.
var affinityPurgeApprovedAhead = []affinityPurgeRoutine{
	{name: AffinitySweep, result: "jsonb", language: "plpgsql", body: affinitySweepBodyFor(affinityPurgeTablesAhead)},
}

// affinityPurgeTablesAhead is affinityPurgeTables as the next release deletes them.
var affinityPurgeTablesAhead = []string{
	"latest_measurement_texts",
	"latest_measurements",
	"latest_locations",
	"dropped_measurements",
	"pending_ownerships",
	"device_states",
	"projection_affinity_source_dedup",
	"projection_affinity_source_dispositions",
}

// These are the tenant-bearing device-state tables in delete order. The core purge
// checks the returned counts against its live catalog plan before committing.
var affinityPurgeTables = []string{
	"latest_measurement_texts",
	"latest_measurements",
	"latest_locations",
	"dropped_measurements",
	"device_states",
	"projection_affinity_source_dedup",
	"projection_affinity_source_dispositions",
}

func affinitySweepBody() string { return affinitySweepBodyFor(affinityPurgeTables) }

func affinitySweepBodyFor(tables []string) string {
	var body strings.Builder
	body.WriteString(`
		DECLARE
			affected pg_catalog.int8;
			counts pg_catalog.jsonb := '{}'::pg_catalog.jsonb;
			retained pg_catalog.text := $1 || '~' || pg_catalog.current_setting('devicechain.purge_epoch');
		BEGIN
			IF $1 IS NULL OR pg_catalog.btrim($1) = '' OR pg_catalog.strpos($1, '~') <> 0 THEN
				RAISE EXCEPTION 'invalid tenant token for affinity sweep';
			END IF;
	`)
	for _, table := range tables {
		fmt.Fprintf(&body, `
			DELETE FROM %s%s WHERE tenant_id = $1;
			GET DIAGNOSTICS affected = ROW_COUNT;
			counts := counts || pg_catalog.jsonb_build_object('%s', affected);
		`, affinitySchemaSQL, QuoteIdentifier(table), table)
	}
	body.WriteString(`
			UPDATE "device-state".audit_events
			SET tenant_id = retained, actor = '', entity_label = '', on_behalf_of = ''
			WHERE tenant_id = $1 OR (tenant_id = retained AND (actor <> '' OR entity_label <> '' OR on_behalf_of <> ''));
			GET DIAGNOSTICS affected = ROW_COUNT;
			RETURN counts || pg_catalog.jsonb_build_object('audit_events', affected);
		END;
	`)
	return body.String()
}

type affinityPurgeRoutine struct {
	name     string
	result   string
	language string
	body     string
}

func (r affinityPurgeRoutine) signature() string {
	return affinitySchemaSQL + r.name + "(pg_catalog.text)"
}

func (r affinityPurgeRoutine) createSQL() string {
	return "CREATE OR REPLACE FUNCTION " + r.signature() + " RETURNS pg_catalog." + r.result +
		" LANGUAGE " + r.language + " SECURITY DEFINER SET search_path = " + affinityPurgeSearchPath +
		" AS $purge$" + r.body + "$purge$"
}

// InstallAffinityPurge runs in the bootstrap transaction as the device-state
// schema owner. The instance login can run the three tenant-scoped routines and
// read back the sweep's residue.
func InstallAffinityPurge(tx *gorm.DB, legacy string) error {
	role := QuoteIdentifier(legacy)
	for _, routine := range affinityPurgeRoutines {
		for _, stmt := range []string{
			routine.createSQL(),
			"REVOKE ALL ON FUNCTION " + routine.signature() + " FROM PUBLIC",
			"GRANT EXECUTE ON FUNCTION " + routine.signature() + " TO " + role,
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("installing %s: %w", routine.signature(), err)
			}
		}
	}
	if err := tx.Exec(`GRANT USAGE ON SCHEMA "device-state" TO ` + role).Error; err != nil {
		return err
	}
	tables := []string{AffinityPurgeMarker, FenceTable, "audit_events"}
	tables = append(tables, affinityPurgeTables...)
	for i, table := range tables {
		tables[i] = affinitySchemaSQL + QuoteIdentifier(table)
	}
	return tx.Exec("GRANT SELECT ON TABLE " + strings.Join(tables, ", ") + " TO " + role).Error
}

type affinityPurgeDefiner struct {
	Extension      string
	Schema         string
	Signature      string
	Label          string
	Name           string
	OwnerMatches   bool
	OneTextArg     bool
	Pinned         bool
	ForeignExecute bool
	Body           string
	Language       string
	Result         string
	Owner          string
	Database       string
	OwnerLogin     bool
	OwnerPrivate   bool
}

func (r affinityPurgeDefiner) approved() bool {
	if r.Schema != AffinityPurgeSchema || r.Extension != "" || !r.OwnerMatches ||
		!r.OneTextArg || !r.Pinned || r.ForeignExecute {
		return false
	}
	for _, routine := range slices.Concat(affinityPurgeRoutines, affinityPurgeApprovedAhead) {
		if r.Name == routine.name && r.Body == routine.body && r.Language == routine.language && r.Result == routine.result {
			return true
		}
	}
	return false
}
