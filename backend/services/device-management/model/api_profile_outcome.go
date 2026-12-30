// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func outcomeMeasurements(metrics []*MetricDefinition, p outcome.Profile) (measurement, setting uint64) {
	for _, m := range metrics {
		if m == nil || m.Expression.Valid || !m.Unit.Valid || m.DataType != string(MetricInt) && m.DataType != string(MetricDouble) {
			continue
		}
		if m.MetricKey == p.Measurement && m.Unit.String == p.Unit {
			measurement = uint64(m.ID)
		}
		if m.MetricKey == p.SettingMeasurement.Name && m.Unit.String == p.SettingUnit {
			setting = uint64(m.ID)
		}
	}
	return measurement, setting
}

func validateOutcome(raw []byte, token string, metrics []*MetricDefinition, keys []ConfigurationKey) error {
	p, err := outcome.ParseDeclaration(raw, token)
	if err != nil {
		return &InvalidArgumentError{Msg: "invalid outcome declaration: " + err.Error()}
	}
	measurement, setting := outcomeMeasurements(metrics, p)
	switch {
	case measurement == 0:
		return &InvalidArgumentError{Msg: fmt.Sprintf("measurement %q must be a measured numeric metric in %q", p.Measurement, p.Unit)}
	case setting == 0:
		return &InvalidArgumentError{Msg: fmt.Sprintf("settingMeasurement %q must be a measured numeric metric in %q", p.SettingMeasurement.Name, p.SettingUnit)}
	}
	for _, k := range keys {
		if k.Key == p.ConfigKey && k.ValueType == p.SettingType {
			return nil
		}
	}
	return &InvalidArgumentError{Msg: fmt.Sprintf("configKey %q must be declared as LONG", p.ConfigKey)}
}

func (api *Api) SetDeviceProfileOutcome(ctx context.Context, token, declaration string) (*DeviceProfile, error) {
	raw := datatypes.JSON(declaration)
	return api.writeOutcome(ctx, token, &raw)
}

func (api *Api) ClearDeviceProfileOutcome(ctx context.Context, token string) (*DeviceProfile, error) {
	return api.writeOutcome(ctx, token, nil)
}

// A pod of the release before outcome limits publishes a draft without them, so the draft holds
// none until the Preview is switched on, which is after every pod is upgraded.
func (api *Api) writeOutcome(ctx context.Context, token string, draft *datatypes.JSON) (*DeviceProfile, error) {
	if !api.OutcomePreview {
		return nil, ErrFeatureOff
	}
	var profile DeviceProfile
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		if err := tx.Where("token = ?", token).First(&profile).Error; err != nil {
			return err
		}
		if draft == nil {
			return nil
		}
		keys, err := profile.ConfigurationKeys()
		if err != nil {
			return err
		}
		var metrics []*MetricDefinition
		if err := tx.Where("device_profile_id = ?", profile.ID).Find(&metrics).Error; err != nil {
			return err
		}
		return validateOutcome(*draft, token, metrics, keys)
	})
	if err != nil {
		return nil, err
	}
	cols := map[string]any{"outcome_declaration": draft}
	if err := rdb.UpdateIfUnmoved(api.RDB.DB(ctx), &profile, profile.UpdatedAt, cols, rdb.NewStaleWriteError("device profile")); err != nil {
		return nil, err
	}
	return api.deviceProfileByToken(ctx, token)
}

// Only the containing version supplies the stamp. Keep integers exact, including
// values outside the range of a JSON float.
func outcomeDocument(raw json.RawMessage, version string) (json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, &InvalidArgumentError{Msg: "outcome must be a JSON object"}
	}
	delete(fields, "profileVersion")
	if version != "" {
		fields["profileVersion"], _ = json.Marshal(version)
	}
	return json.Marshal(fields)
}
