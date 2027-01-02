// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-microservice/effect"
	"gorm.io/datatypes"
)

const ErrEffectChecksDisabled effect.Code = "EFFECT_CHECKS_DISABLED"

func (api *Api) ConfigureEffectChecks(getenv func(string) string) error {
	var err error
	api.EffectChecks, err = fleetPreviewEnabled(getenv, "DC_EFFECT_CHECKS_PREVIEW")
	return err
}

// The draft may change again after save. Publication checks the rows it freezes.
func (api *Api) draftEffect(ctx context.Context, profileID uint, raw *string) (*datatypes.JSON, error) {
	if raw == nil {
		return nil, nil
	}
	if !api.EffectChecks {
		return nil, ErrEffectChecksDisabled
	}
	d, err := effect.Decode([]byte(*raw))
	if err != nil {
		return nil, err
	}
	metrics, err := api.MetricDefinitionsByDeviceProfile(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if err := d.Validate(effectMetrics(metrics), effect.Command); err != nil {
		return nil, err
	}
	doc, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	stored := datatypes.JSON(doc)
	return &stored, nil
}

func effectMetrics(metrics []*MetricDefinition) map[string]effect.Metric {
	byKey := make(map[string]effect.Metric, len(metrics))
	for _, m := range metrics {
		if m != nil {
			byKey[m.MetricKey] = effect.Metric{DataType: m.DataType, Unit: m.Unit.String, Calculated: m.Calculated()}
		}
	}
	return byKey
}

// Only the containing version can qualify an effect, including on rollback.
// Build the index once, and only for a version carrying checks.
func (api *Api) validateCommandEffects(commands []*CommandDefinition, metrics []*MetricDefinition) error {
	var byKey map[string]effect.Metric
	for _, c := range commands {
		if c == nil || c.ExpectedEffect == nil {
			continue
		}
		if !api.EffectChecks {
			return ErrEffectChecksDisabled
		}
		if byKey == nil {
			byKey = effectMetrics(metrics)
		}
		d, err := effect.Decode(*c.ExpectedEffect)
		if err != nil {
			return err
		}
		if err := d.Validate(byKey, effect.Command); err != nil {
			return err
		}
	}
	return nil
}
