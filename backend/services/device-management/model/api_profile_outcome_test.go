// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/stretchr/testify/require"
)

const equipmentDraft = `{"measurement":"temperature","unit":"C","scale":10,"plausibleMin":-400,"plausibleMax":600,
	"settingMeasurement":{"name":"door","unit":"C","scale":1},
	"minProgress":2,"responseDeadlineSeconds":900,
	"configKey":"heat","settingUnit":"C","settingType":"LONG","direction":"DIRECT",
	"minSetting":15,"maxSetting":25,"step":2,
	"maxAgeSeconds":300,"minIntervalSeconds":1800,"settleSeconds":60,
	"maxPosts":4,"maxMovement":8}`

func outcomeFixture(t *testing.T) *decoderFixture {
	t.Helper()
	f := newDecoderFixture(t)
	f.api.OutcomePreview = true
	for _, key := range []string{"temperature", "door"} {
		_, err := f.api.UpdateMetricDefinition(f.ctx, "md-"+key, &MetricDefinitionUpdateRequest{Unit: dcgraphql.OptionalStringOf("C")})
		require.NoError(t, err)
	}
	_, err := f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "meter", []ConfigurationKey{{Key: "heat", ValueType: "LONG"}})
	require.NoError(t, err)
	_, err = f.api.SetDeviceProfileOutcome(f.ctx, "meter", equipmentDraft)
	require.NoError(t, err)
	return f
}

func TestOutcomeRejectsInvalidDraft(t *testing.T) {
	f := outcomeFixture(t)
	for _, edit := range [][2]string{
		{"temperature", "missing"}, {"door", "fahrenheit"}, {"heat", "unknown"}, {"LONG", "DOUBLE"},
		{"1800", "1799"}, {"DIRECT", "AUTO"}, {"10,", "0,"}, {"{", `{"profileVersion":"meter@1",`},
	} {
		_, err := f.api.SetDeviceProfileOutcome(f.ctx, "meter", strings.Replace(equipmentDraft, edit[0], edit[1], 1))
		require.Error(t, err, edit[0])
	}
	_, err := f.api.SetDeviceProfileOutcome(f.ctx, "meter", strings.Replace(equipmentDraft, `"scale":10,`, "", 1))
	require.ErrorContains(t, err, "scale")
	require.JSONEq(t, equipmentDraft, string(*f.profile().OutcomeDeclaration))
	_, err = f.api.SetDeviceProfileConfigurationDeclaration(f.ctx, "meter", []ConfigurationKey{{Key: "heat", ValueType: "DOUBLE"}})
	require.NoError(t, err)
	_, err = f.publish()
	require.ErrorContains(t, err, "heat")
}

// Off, the draft can be read and published as it is, and neither write changes it.
func TestOutcomeDraftWritesNeedThePreview(t *testing.T) {
	f := outcomeFixture(t)
	f.api.OutcomePreview = false
	_, err := f.api.SetDeviceProfileOutcome(f.ctx, "meter", strings.Replace(equipmentDraft, "1800", "3600", 1))
	require.ErrorIs(t, err, ErrFeatureOff)
	_, err = f.api.ClearDeviceProfileOutcome(f.ctx, "meter")
	require.ErrorIs(t, err, ErrFeatureOff)
	require.JSONEq(t, equipmentDraft, string(*f.profile().OutcomeDeclaration))
	_, err = f.publish()
	require.NoError(t, err)
	require.NotEmpty(t, activeSnapshot(t, f.api, f.ctx, f.profile().ID).Outcome)
}

func TestOutcomePublishRequiresBothMeasurements(t *testing.T) {
	f := outcomeFixture(t)
	_, err := f.api.DeleteMetricDefinition(f.ctx, "md-door")
	require.NoError(t, err)
	_, err = f.publish()
	require.ErrorContains(t, err, "door")
}

func TestOutcomePublishRechecksUnit(t *testing.T) {
	f := outcomeFixture(t)
	_, err := f.api.UpdateMetricDefinition(f.ctx, "md-temperature", &MetricDefinitionUpdateRequest{Unit: dcgraphql.OptionalStringOf("K")})
	require.NoError(t, err)
	_, err = f.publish()
	require.ErrorContains(t, err, "temperature")
}

func TestProfileUpdatePreservesOutcome(t *testing.T) {
	f := outcomeFixture(t)
	before := f.profile().UpdatedAt
	_, err := f.api.UpdateDeviceProfile(f.ctx, "meter", &DeviceProfileUpdateRequest{Name: dcgraphql.OptionalStringOf("Renamed")})
	require.NoError(t, err)
	require.NotNil(t, f.profile().OutcomeDeclaration)
	require.JSONEq(t, equipmentDraft, string(*f.profile().OutcomeDeclaration))
	p, err := f.api.ClearDeviceProfileOutcome(f.ctx, "meter")
	require.NoError(t, err)
	require.True(t, p.UpdatedAt.After(before))
	require.Nil(t, p.OutcomeDeclaration)
	require.Nil(t, f.profile().OutcomeDeclaration)
}

func TestOutcomeFrozenAfterClear(t *testing.T) {
	f := outcomeFixture(t)
	_, err := f.publish()
	require.NoError(t, err)
	_, err = f.api.ClearDeviceProfileOutcome(f.ctx, "meter")
	require.NoError(t, err)
	require.NotEmpty(t, activeSnapshot(t, f.api, f.ctx, f.profile().ID).Outcome)
	_, err = f.publish()
	require.NoError(t, err)
	require.Empty(t, activeSnapshot(t, f.api, f.ctx, f.profile().ID).Outcome)
	_, err = f.api.RollbackDeviceProfile(f.ctx, "meter", 1)
	require.NoError(t, err)
	require.Nil(t, f.profile().OutcomeDeclaration)
	require.NotEmpty(t, activeSnapshot(t, f.api, f.ctx, f.profile().ID).Outcome)
}

func TestOutcomePinsContainingVersion(t *testing.T) {
	f := outcomeFixture(t)
	for _, ref := range []string{"meter@1", "meter@2"} {
		v, err := f.publish()
		require.NoError(t, err)
		snap, err := ParseProfileSnapshot(v.Snapshot)
		require.NoError(t, err)
		candidate := strings.Replace(equipmentDraft, "{", `{"groupToken":"room","groupVersion":1,"deviceToken":"stat","low":200,"high":220,"profileVersion":"`+ref+`",`, 1)
		spec, err := outcome.ParseCandidate([]byte(candidate))
		require.NoError(t, err)
		require.True(t, spec.MatchesEquipment(snap.Outcome), ref)
	}
}

func TestOutcomeDeclarationGrantsNoApproval(t *testing.T) {
	f := outcomeFixture(t)
	_, err := f.publish()
	require.NoError(t, err)
	require.False(t, f.api.OutcomeApproved("meter@1"))
}
