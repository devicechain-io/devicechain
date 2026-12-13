// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package writerslot

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"
)

// WithFakeDestroy authorizes one operator request in the integration harness.
// Pin the reviewed tofurun/testdata/roots/fakecloud tree and its fake credential
// independently of the incoming run. A change to the fixture requires review.
func (c Config) WithFakeDestroy(clusterUID, requestID string, observed ObservedCluster, operator Actor, expiresAt time.Time) Config {
	if testing.Testing() {
		c.destroy = &fakeDestroy{
			clusterUID: clusterUID, requestID: requestID, observed: observed, operator: operator, expiresAt: expiresAt,
			moduleDigest: "4076b9f51c6f1f72b8b32bd690fafd286e03b48ec16acc648492a584f3e5e19d",
			principal:    "fleet-destroy@example",
		}
	}
	return c
}

// FinishFakeDestroy consumes no new authorization and runs no tofu command.
// A retry rechecks the latest listing, the exit and the head. Role removal,
// lifecycle, reconciliation and the audited release commit together.
func (m *Manager) FinishFakeDestroy(ctx context.Context, runUID string, applied StateHead) error {
	a := m.cfg.destroy
	if a == nil {
		return ErrDestroyNotImplemented
	}
	var quarantined bool
	err := m.do(ctx, func(tx *gorm.DB) error {
		slot, err := lockSlot(tx, a.clusterUID)
		if err != nil {
			return err
		}
		if slot == nil || slot.State != StateHeld || slot.HolderRunUID == nil || *slot.HolderRunUID != runUID {
			return transitionRefused("DESTROY must still hold the slot")
		}

		// Lock order after the slot: observation, identity, head, run, operations.
		var e destroyEvidence
		if err := tx.Raw(`SELECT observer_list_complete AS complete, observer_error IS NOT NULL AS has_error,
			cluster_status AS status, observer_listed_at AS listed
			FROM cluster_observations WHERE cluster_uid = ? FOR SHARE`, slot.ClusterUID).Scan(&e).Error; err != nil {
			return err
		}
		id, err := lockIdentity(tx, slot.ClusterUID)
		if err != nil {
			return err
		}
		head, err := lockHead(tx, slot.ClusterUID)
		if err != nil {
			return err
		}
		run, err := loadRun(tx, runUID)
		if err != nil {
			return err
		}
		row := tx.Raw(`SELECT r.ended_at, h.recorded_run_uid, clock_timestamp()
			FROM runs r JOIN state_heads h USING (cluster_uid)
			WHERE r.run_uid = ? AND r.cluster_uid = ? AND r.request_id = ? AND r.ended_at IS NOT NULL
			AND h.recorded_run_uid IS NOT NULL`, runUID, slot.ClusterUID, a.requestID).Row()
		if err := row.Scan(&e.Ended, &e.RecordedRun, &e.Now); err != nil {
			return transitionRefused("no recorded exit and state head for the authorized request: %v", err)
		}
		if err := e.verify(run, id, head, applied, m.cfg.ObservationFreshness); err != nil {
			return err
		}
		if quarantined, err = m.settleCheck(tx, slot, runUID); quarantined || err != nil {
			return err
		}
		role, err := StateRoleName(runUID)
		if err != nil {
			return err
		}
		if err := dropStateRole(tx, run, role); err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE cloud_identities SET lifecycle = 'DESTROYED', updated_at = clock_timestamp()
			WHERE cluster_uid = ?`, slot.ClusterUID).Error; err != nil {
			return err
		}
		return m.freeSlot(tx, slot, runUID, "verified fake destruction")
	})
	if err == nil && quarantined {
		return ErrQuarantined
	}
	return err
}
