// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm/clause"
)

// AlarmValueDisplay describes the last accepted raise and the value on the alarm.
type AlarmValueDisplay struct {
	Name, MetricKey, Unit *string
}

// AlarmOriginatorNames reads the live device names for one page, if permitted.
func (api *Api) AlarmOriginatorNames(ctx context.Context, alarms []Alarm) (map[uint]*string, error) {
	if auth.Authorize(ctx, auth.DeviceRead) != nil {
		return nil, nil
	}
	var ids []uint
	for _, alarm := range alarms {
		if alarm.OriginatorType == string(entity.TypeDevice) {
			ids = append(ids, alarm.OriginatorId)
		}
	}
	devices, err := rdb.LoadByKeyBatches(ids, func(batch []uint) ([]*Device, error) {
		return rdb.FindByIds[Device](api.RDB.DB(ctx).Select("id", "name"), batch)
	})
	if err != nil {
		return nil, err
	}
	names := make(map[uint]*string, len(devices))
	for _, device := range devices {
		if device.Name.Valid && device.Name.String != "" {
			names[device.ID] = &device.Name.String
		}
	}
	return names, nil
}

type alarmRuleSource struct {
	ruleToken string
	source    *contract.AlarmDisplaySource
}

type alarmDisplaySources struct {
	raise, value alarmRuleSource
}

type alarmProfileVersion struct {
	DeviceProfileVersion
	ProfileToken string
}

// AlarmValueDisplays reads the exact frozen profile versions referenced by a page
// in one batched query. Legacy alarms and removed sources have no display values.
func (api *Api) AlarmValueDisplays(ctx context.Context, alarms []Alarm) (map[uint]AlarmValueDisplay, error) {
	if auth.Authorize(ctx, auth.DeviceRead) != nil {
		return nil, nil
	}
	var keys []string
	pairs := make(map[string][]any)
	sources := make(map[uint]alarmDisplaySources)
	for _, alarm := range alarms {
		contributors, err := decodeContributors(alarm.Contributors)
		if err != nil {
			return nil, err
		}
		var row alarmDisplaySources
		for id, c := range contributors {
			profile, rule, ok := strings.Cut(id, "/")
			if !ok || rule == "" || strings.Contains(rule, "/") {
				continue
			}
			for _, entry := range []struct {
				from *contract.AlarmDisplaySource
				to   *alarmRuleSource
			}{{c.DisplayRaise, &row.raise}, {c.DisplayValue, &row.value}} {
				src := entry.from
				if src == nil || src.TriggeredAt.IsZero() {
					continue
				}
				profileToken, versionText, ok := strings.Cut(src.ProfileVersionToken, "@")
				version, err := strconv.ParseInt(versionText, 10, 32)
				if !ok || profile == "" || profileToken != profile || err != nil || version <= 0 {
					continue
				}
				*entry.to = alarmRuleSource{ruleToken: rule, source: src}
				pairs[src.ProfileVersionToken] = []any{profileToken, int32(version)}
				keys = append(keys, src.ProfileVersionToken)
			}
		}
		sources[alarm.ID] = row
	}
	versions, err := rdb.LoadByKeyBatches(keys, func(batch []string) ([]alarmProfileVersion, error) {
		in := make([]any, 0, len(batch))
		for _, key := range batch {
			in = append(in, pairs[key])
		}
		var rows []alarmProfileVersion
		err := api.RDB.DB(ctx).Model(&DeviceProfileVersion{}).
			Select("device_profile_versions.id, device_profile_versions.version, device_profile_versions.created_at, device_profile_versions.snapshot, device_profiles.token AS profile_token").
			Joins("JOIN device_profiles ON device_profiles.id = device_profile_versions.device_profile_id AND device_profiles.tenant_id = device_profile_versions.tenant_id AND device_profiles.deleted_at IS NULL").
			Where(clause.IN{
				Column: clause.Expr{SQL: "(device_profiles.token, device_profile_versions.version)"},
				Values: in,
			}).
			Find(&rows).Error
		return rows, err
	})
	if err != nil {
		return nil, err
	}
	type publishedDisplay struct {
		version alarmProfileVersion
		rules   map[string]*DetectionRule
		metrics map[string]*MetricDefinition
	}
	byKey := make(map[string]publishedDisplay, len(versions))
	for _, version := range versions {
		snap, err := parseProfileSnapshot(version.Snapshot)
		if err != nil {
			return nil, err
		}
		data := publishedDisplay{version: version, rules: make(map[string]*DetectionRule), metrics: make(map[string]*MetricDefinition)}
		for _, rule := range snap.Rules {
			if rule != nil && rule.Enabled {
				data.rules[rule.Token] = rule
			}
		}
		for _, metric := range snap.Metrics {
			if metric != nil {
				data.metrics[metric.MetricKey] = metric
			}
		}
		key := version.ProfileToken + "@" + strconv.FormatInt(int64(version.Version), 10)
		byKey[key] = data
	}
	lookup := func(ref alarmRuleSource) (publishedDisplay, *DetectionRule) {
		if ref.source != nil {
			data, found := byKey[ref.source.ProfileVersionToken]
			if found && data.version.CreatedAt.Before(ref.source.TriggeredAt) {
				return data, data.rules[ref.ruleToken]
			}
		}
		return publishedDisplay{}, nil
	}
	result := make(map[uint]AlarmValueDisplay, len(alarms))
	for _, alarm := range alarms {
		refs := sources[alarm.ID]
		var display AlarmValueDisplay
		if _, rule := lookup(refs.raise); rule != nil && rule.Name.Valid && rule.Name.String != "" {
			display.Name = &rule.Name.String
		}
		if data, rule := lookup(refs.value); alarm.LastValue.Valid && rule != nil {
			metric := data.metrics[refs.value.source.ValueMetricKey]
			if metric != nil && metric.MetricKey != "" {
				display.MetricKey = &metric.MetricKey
				if refs.value.source.UsesMetricUnit && metric.Unit.Valid && metric.Unit.String != "" {
					display.Unit = &metric.Unit.String
				}
			}
		}
		result[alarm.ID] = display
	}
	return result, nil
}
