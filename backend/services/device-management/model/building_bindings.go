// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type bindingPolicy int

const (
	requireLive bindingPolicy = iota
	restoreDraft
	readPublished
)

// After the building, frame, areas and pictures, lock the union of bindings
// and moving pins in device ID order. Pins keep their stronger NOWAIT lock.
// A binding alone never takes a placement or prevents a subsequent delete.
func (plan *buildingPlan) bindingDevices(tx *gorm.DB, policy bindingPolicy, pins map[uint]Placement) ([]*Device, error) {
	type ref struct {
		key     string
		binding *EquipmentBinding
	}
	var refs []ref
	for i := range plan.Equipment {
		e := &plan.Equipment[i]
		refs = append(refs, ref{e.Key, &e.Binding})
	}
	for i := range plan.Pipes {
		p := &plan.Pipes[i]
		refs = append(refs, ref{p.Key, &p.Binding})
	}
	var ids []uint
	for _, r := range refs {
		if d := r.binding.Device; d != nil {
			// readBuildingDocument already checked the canonical positive ID.
			id, _ := strconv.ParseUint(d.ID, 10, strconv.IntSize)
			ids = append(ids, uint(id))
		}
	}
	for id := range pins {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	q := tx.Order("id")
	if len(pins) > 0 {
		q = q.Clauses(clause.Locking{Strength: unitLockStrength, Options: "NOWAIT"})
	} else {
		q = q.Select("id", "token")
		if policy != readPublished {
			if _, err := boundUnitWaits(tx); err != nil {
				return nil, err
			}
			q = q.Clauses(clause.Locking{Strength: "SHARE"})
		}
	}
	devices, err := rdb.LoadByKeyBatches(ids, func(batch []uint) ([]*Device, error) {
		return rdb.FindByIds[Device](q.Session(&gorm.Session{}), batch)
	})
	if rdb.IsLockNotAvailable(err) {
		return nil, ErrBuildingConflict
	}
	if err != nil {
		return nil, err
	}
	live := make(map[planReference]bool, len(devices))
	for _, d := range devices {
		live[planReference{ID: fmt.Sprint(d.ID), Token: d.Token}] = true
	}
	for _, r := range refs {
		d := r.binding.Device
		if d == nil || live[*d] {
			continue
		}
		if policy == requireLive {
			return nil, &InvalidArgumentError{Msg: fmt.Sprintf("unknown device for %s", r.key)}
		}
		r.binding.Device = nil
	}
	return devices, nil
}

// Only the draft or the response is changed. History retains the original identity.
func (plan *buildingPlan) unbindMissing(tx *gorm.DB, raw []byte, policy bindingPolicy) ([]byte, error) {
	if plan.SchemaVersion != 3 {
		return raw, nil
	}
	if _, err := plan.bindingDevices(tx, policy, nil); err != nil {
		return nil, err
	}
	return json.Marshal(plan)
}
