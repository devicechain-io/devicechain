// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAWindowedMetricIsPublishedWithTheRulesAndNotComputedByTheResolver(t *testing.T) {
	f := newCalcFixture(t)
	f.metric("temp", "DOUBLE", "")
	f.metric("volt", "DOUBLE", "")
	f.metric("twice", "DOUBLE", "temp * 2.0")
	f.metric("trend", "DOUBLE", `temp - window.avg(twice, "10m")`)
	require.NoError(t, f.publish())

	var v DeviceProfileVersion
	require.NoError(t, f.api.RDB.DB(f.ctx).First(&v).Error)
	rules, err := publishedRules(v.Snapshot)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, contract.WindowedMetricsToken, rules[0].Token)
	w, err := contract.ParseWindowedMetrics(rules[0].Definition)
	require.NoError(t, err)
	require.Len(t, w.Metrics, 1)
	assert.Equal(t, "trend", w.Metrics[0].Key)
	assert.NotZero(t, w.Metrics[0].Classifier)
	assert.Equal(t, []contract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}, {Key: "twice", DataType: "DOUBLE"}}, w.Inputs)

	counted, err := enabledSnapshotRulesStrict(v.Snapshot)
	require.NoError(t, err)
	assert.Empty(t, counted, "a calculated metric must not count against the tenant's rule ceiling")

	snap, err := parseProfileSnapshot(v.Snapshot)
	require.NoError(t, err)
	res := NewProfileResolution(ProfileScope{}, snap.Metrics)
	out, obs := evaluate(res, map[string]string{"temp": "20"})
	require.Len(t, out, 1)
	assert.Equal(t, "twice", out[0].Name)
	assert.Empty(t, obs.skipped, "a windowed metric is not a skip of the resolver's")

	kept := res.Recalculate([]resolvedevent.ResolvedMeasurementEntry{
		{Name: "trend", Value: "1.5", Derived: true}, {Name: "gone", Value: "1", Derived: true}}, nil, obs)
	require.Len(t, kept, 1, "a draft preview keeps the recorded windowed value and drops the rest")
	assert.Equal(t, "trend", kept[0].Name)

	plan, err := f.api.CalculatedMetricPlan(f.ctx, "meter", nil)
	require.NoError(t, err)
	for _, m := range plan.Calculated {
		if m.Key == "trend" {
			assert.Equal(t, []string{"temp"}, m.MeasuredInputs)
		}
	}
}

func TestThePublishGateRefusesWhatAWindowCannotDo(t *testing.T) {
	f := newCalcFixture(t)
	f.metric("temp", "DOUBLE", "")
	f.metric("mean", "DOUBLE", `window.avg(temp, "10m")`)
	f.metric("over", "DOUBLE", `mean * 2.0`)
	for i, l := range []string{"1m", "2m", "3m", "4m", "5m", "6m", "7m", "8m"} {
		f.metric(string(rune('a'+i)), "DOUBLE", `window.avg(temp, "`+l+`")`)
	}
	err := f.publish()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "uses a time function")
	assert.Contains(t, err.Error(), "9 different windows")
}
