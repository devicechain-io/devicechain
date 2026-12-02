// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
)

// The fall floors' second home (model.DetectSnapshot.FallFloors).
//
// The engine's last-clear instants live in the snapshot payload, and a v1.10.0 pod that takes the
// lead back during a rolling upgrade rewrites that payload without them (its snapshot type has no
// such section). So every checkpoint also writes them to a column of the same row that a v1.10.0
// pod never names, and every restore folds that column back into the payload before the engine is
// built from it, per series the later of the two (detectcore.AdoptFallFloors says why later, and
// why not "the column wins").
//
// GUARANTEES. The column is written by the same Save as the payload: one UPDATE, inside the
// transaction that holds the row lock and has already passed the backward-move guards. So it has
// exactly the checkpoint's atomicity and ordering. A refused or failed checkpoint moves neither,
// and a committed one leaves both describing the same engine at the same sequence. Nothing weaker
// is being accepted here.
//
// DELETION. Removing a tenant, a rule or a device sweeps the engine, marks the loop dirty, and the
// next checkpoint writes payload and column alike from the swept engine; a tenant eviction does
// not answer clean until that checkpoint has committed. Resetting the checkpoint deletes the row.
// So nothing a pod of this release deletes survives in the column.
//
// 🔴 A POD THAT DOES NOT WRITE THE COLUMN CANNOT CLEAR IT, and during a roll such a pod can lead
// (v1.10.0, and equally any release that writes the payload's section but predates the column).
// What it deletes leaves the payload and stays in the column until a pod of this release next
// checkpoints. Left alone, the fold below would hand those floors back to the engine: state for a
// tenant whose deletion record says it is gone. So a floor is only adopted for a rule the durable
// rule projection still holds, and owned by this partition. A purged tenant has no rows there (the
// purge deletes them), nor has a removed rule. A deleted device's rule is still there, and its
// floors are adopted; reconcileDetectionState, which runs later in the same term build, drops
// every series of a tombstoned device, floors included, as it already does for anything else a
// deletion left in a restored snapshot. Whenever the column held something the payload did not,
// adopted or refused, the loop is marked dirty so the first checkpoint of the term rewrites both
// from the engine and the column stops holding it.

// storedFallFloors serializes the live engine's floors for the checkpoint row.
func (rp *ResolvedEventsProcessor) storedFallFloors() ([]byte, error) {
	return detectcore.EncodeFallFloors(rp.engine.FallFloors())
}

// adoptStoredFallFloors returns the payload to restore the engine from: the checkpoint's, with
// every floor the row's own column holds beyond it folded in. A row no pod of this release has
// written has no column value and restores from the payload alone.
func (rp *ResolvedEventsProcessor) adoptStoredFallFloors(ctx context.Context, snap *model.DetectSnapshot) ([]byte, error) {
	floors, err := detectcore.DecodeFallFloors(snap.FallFloors)
	if errors.Is(err, detectcore.ErrFallFloorsVersion) {
		// A later release's format. Starting without it loses only the floors that column alone
		// held; refusing would crash-loop this pod beside the newer one for the whole roll.
		log.Warn().Err(err).Str("partition", rp.partitionID()).
			Msg("Ignoring the stored DETECT fall floors; restoring the floors the snapshot itself carries.")
		return snap.Payload, nil
	}
	if err != nil {
		return nil, err
	}
	var durable map[string]struct{}
	keep := func(rule string) (bool, error) {
		if rp.RuleStore == nil {
			return true, nil // the scaffold path: no projection to hold a floor against
		}
		if durable == nil {
			if durable, err = rp.durableOwnedRuleIDs(ctx); err != nil {
				return false, err
			}
		}
		_, ok := durable[rule]
		return ok, nil
	}
	payload, adopted, refused, err := detectcore.AdoptFallFloors(snap.Payload, floors, keep)
	if err != nil {
		return nil, err
	}
	if adopted > 0 || refused > 0 {
		rp.dirty = true
		log.Warn().Str("partition", rp.partitionID()).Int("adopted", adopted).Int("refused", refused).
			Msg("The DETECT snapshot was last written without some of the stored fall floors (a pod of an " +
				"earlier release led this partition); restored the ones whose rule still exists.")
	}
	return payload, nil
}

// durableOwnedRuleIDs is the id of every rule in the durable projection that this partition
// owns: the rules a stored floor may still belong to. It reads the rows rather than the registry,
// which on a term after the first is as stale as the standby was long and is only reconciled
// after restore.
func (rp *ResolvedEventsProcessor) durableOwnedRuleIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := rp.RuleStore.LoadAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("load the rule projection: %w", err)
	}
	ids := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if rp.ruleRouting != nil {
			tenant, ok := runtime.RuleTenant(r.RuleId)
			if !ok {
				continue
			}
			owner, err := rp.ruleWorker(tenant)
			if err != nil {
				return nil, err
			}
			if owner != rp {
				continue
			}
		}
		ids[r.RuleId] = struct{}{}
	}
	return ids, nil
}
