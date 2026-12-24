// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"github.com/devicechain-io/dc-microservice/control"
	"gorm.io/gorm"
)

// ReadCommitted is the only isolation level at which a read after the owner fence
// sees what the fence waited for. An older snapshot can predate it.
const ReadCommitted = "read committed"

// One statement reads one snapshot, and a statement's snapshot is older than any
// lock it waits for. The caller must therefore take the owner fence in a statement
// of its own first. Every step that adds a stage, identity, release or hold takes that
// fence exclusively, so none can change between this read and the caller's commit.
const (
	shadowPolicyRead  = `WITH policy AS MATERIALIZED (SELECT * FROM control_admission_policies WHERE tenant_id = @tenant`
	shadowTenantProof = `)
SELECT NOT EXISTS (SELECT 1 FROM policy WHERE (effective = @shadow AND requested IN (@shadow, @inherit)
  AND activation_epoch IS NULL AND revision >= 0) IS NOT TRUE)
 AND NOT EXISTS (SELECT 1 FROM control_activation_stages WHERE tenant_id = @tenant)
 AND NOT EXISTS (SELECT 1 FROM control_activation_identities WHERE tenant_id = @tenant)
 AND NOT EXISTS (SELECT 1 FROM control_activation_releases WHERE tenant_id = @tenant)`
	shadowDeliveryOpen = `
 AND NOT EXISTS (SELECT 1 FROM control_delivery_holds WHERE tenant_id = @tenant AND returned_epoch IS NULL)`
)

// ShadowTenant is an ordinary tenant's whole admission in one read: its policy row
// says SHADOW and is now locked, or was never mirrored; no activation was ever staged,
// bound or released; and, for a new delivery, no hold is open. A missing row cannot be
// locked, but the step that writes an ENFORCE row takes the owner fence exclusively.
// Any other tenant gets false, one back from ENFORCE included. False proves nothing:
// the caller makes the full checks, which also name the refusal. True holds only in
// the transaction that read it under the owner fence. The isolation level is returned
// for those checks.
func ShadowTenant(tx *gorm.DB, tenant string, delivery bool) (shadow bool, isolation string, err error) {
	return shadowTenant(tx, tenant, delivery, " FOR SHARE")
}

// ShadowTenantHint asks the same before an admission, with no lock. It grants
// nothing: the admission asks ShadowTenant under the fence.
func ShadowTenantHint(db *gorm.DB, tenant string) (bool, error) {
	shadow, _, err := shadowTenant(db, tenant, true, "")
	return shadow, err
}

func shadowTenant(tx *gorm.DB, tenant string, delivery bool, lock string) (shadow bool, isolation string, err error) {
	query := shadowPolicyRead
	level := "'" + ReadCommitted + "'" // SQLite has no levels or row locks and serializes transactions.
	if tx.Dialector.Name() == "postgres" {
		query += lock
		level = "current_setting('transaction_isolation')"
	}
	query += shadowTenantProof
	if delivery {
		query += shadowDeliveryOpen
	}
	err = tx.Raw(query+", "+level, map[string]any{"tenant": tenant,
		"shadow": control.ModeShadow, "inherit": control.ModeInherit}).Row().Scan(&shadow, &isolation)
	return err == nil && shadow && isolation == ReadCommitted, isolation, err
}
