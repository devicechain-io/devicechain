// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// configurationAdmission is consulted only for a new revision, after taking the
// configuration lock and computing the document. Nil is the dormant path.
type configurationAdmission func(*gorm.DB, *ConfigurationDocument, *DeviceConfigurationRevision) error

// Take the policy, family and claim locks after the device owner and before the
// configuration lock, as for ordinary attribute writes. The savepoint allows
// replay even if obtaining the evidence locks or activation fails. Read coverage
// only when minting, so repair sees membership it recomputed in this transaction.
func (api *Api) prepareConfigurationAdmission(tx *gorm.DB, deviceID uint, caller control.Effect, written []string) configurationAdmission {
	if !attributeClaimsEnabled {
		return nil
	}
	var active control.Activation
	lockErr := tx.Transaction(func(evidence *gorm.DB) error {
		var err error
		active, err = api.attributeActivation(evidence, api.RDB.EvidencePlacementOf(evidence.Statement.Context))
		if err != nil || !active.Verified {
			return err
		}
		return api.lockAttributeControl(evidence, deviceID, active)
	})
	if lockErr == nil && !active.Verified {
		return nil
	}
	return func(tx *gorm.DB, doc *ConfigurationDocument, latest *DeviceConfigurationRevision) error {
		if lockErr != nil {
			return fmt.Errorf("%w: %w", errControlDeferred, lockErr)
		}
		var before, after map[string]json.RawMessage
		if latest != nil {
			if err := json.Unmarshal([]byte(latest.Document), &before); err != nil || before == nil {
				return errControlDeferred
			}
		}
		if err := json.Unmarshal(doc.Canonical, &after); err != nil || after == nil {
			return errControlDeferred
		}
		var keys []string
		for key, value := range before {
			if string(value) != string(after[key]) {
				keys = append(keys, key)
			}
		}
		for key := range after {
			if _, present := before[key]; !present {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		// An empty first document changes no key. Any other mint changes at least one.
		if len(keys) == 0 && latest != nil {
			return errControlDeferred
		}
		origins, err := rdb.LoadByKeyBatches(keys, func(batch []string) ([]AttributeGeneration, error) {
			var heads []AttributeGeneration
			err := tx.Where("device_id = ? AND scope = ? AND attr_key IN ?", deviceID, string(AttributeScopeShared), batch).Find(&heads).Error
			return heads, err
		})
		if err != nil {
			return fmt.Errorf("%w: %w", errControlDeferred, err)
		}
		// A profile or membership change can bring along a key the caller
		// did not write, including a removal. Neither the old writer nor
		// the caller is acting directly on it. Sync and repair write no
		// attributes and have no caller class, so take the lowest class.
		effects := make(map[string]control.Effect, len(keys))
		for _, head := range origins {
			if stamp, recorded := head.Origin(); recorded {
				class := stamp.Class
				if caller.Stamp.Class.Rank() < class.Rank() {
					class = caller.Stamp.Class
				}
				effects[head.AttrKey] = control.Effect{Stamp: control.Stamp{Class: class}, Kind: control.KindBulk}
			}
		}
		for _, key := range written {
			effects[key] = caller
		}
		capture, err := api.readLockedAttributeControl(tx, deviceID, active)
		if err != nil {
			return err
		}
		rows := make(map[string]controljournal.Row, len(keys))
		for _, key := range keys {
			effect := effects[key]
			if !effect.Stamp.Class.Valid() {
				effect = control.Effect{Stamp: control.Stamp{Class: control.ClassOptimization}, Kind: control.KindBulk}
			}
			row := attributeControlRow(deviceID, key, effect, capture.decision(deviceID, key, effect), capture)
			row.Incarnation = capture.snapshot.version.incarnation
			rows[key] = row
		}
		return api.admitAttributeKeys(tx, keys, rows, active)
	}
}
