// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/effect"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

const lampEffect = `{"metric":"watts","unit":"W","sensor":"SELF","change":{"direction":"UP","minimum":20},"baselineAgeSeconds":60,"intervalSeconds":10,"deadlineSeconds":120}`

func effectFixture(t *testing.T) (*decoderFixture, *CommandDefinitionCreateRequest) {
	t.Helper()
	f := newDecoderFixture(t)
	f.api.EffectChecks = true
	_, err := f.api.CreateMetricDefinition(f.ctx, &MetricDefinitionCreateRequest{
		DeviceProfileToken: "meter", Token: "power", MetricKey: "watts", DataType: "DOUBLE", Unit: new("W"),
	})
	require.NoError(t, err)
	return f, &CommandDefinitionCreateRequest{
		DeviceProfileToken: "meter", Token: "light", CommandKey: "light", ExpectedEffect: new(lampEffect),
	}
}

func TestEffectChecksDisabled(t *testing.T) {
	f, req := effectFixture(t)
	f.api.EffectChecks = false
	_, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.ErrorIs(t, err, ErrEffectChecksDisabled)
	req.ExpectedEffect = nil
	_, err = f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	_, err = f.api.UpdateCommandDefinition(f.ctx, req.Token, &CommandDefinitionUpdateRequest{
		ExpectedEffect: dcgraphql.OptionalStringOf(lampEffect),
	})
	require.ErrorIs(t, err, ErrEffectChecksDisabled)
}

func TestEffectOffSnapshotBytes(t *testing.T) {
	f, req := effectFixture(t)
	_, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	on, err := f.publish()
	require.NoError(t, err)
	// Compare the same draft, including timestamps, with the old wire shape.
	field := `,"expectedEffect":` + lampEffect
	require.Contains(t, string(on.Snapshot), field)
	legacy := bytes.Replace(on.Snapshot, []byte(field), nil, 1)
	f.api.EffectChecks = false
	off, err := f.publish()
	require.NoError(t, err)
	require.Equal(t, legacy, []byte(off.Snapshot))
	old, err := ParseProfileSnapshot(off.Snapshot)
	require.NoError(t, err)
	require.Nil(t, old.Commands[0].ExpectedEffect)

	_, err = f.api.UpdateCommandDefinition(f.ctx, req.Token, &CommandDefinitionUpdateRequest{ExpectedEffect: dcgraphql.ClearedString()})
	require.ErrorIs(t, err, ErrEffectChecksDisabled)
	cmd, err := f.api.UpdateCommandDefinition(f.ctx, req.Token, &CommandDefinitionUpdateRequest{Name: dcgraphql.OptionalStringOf("Lamp")})
	require.NoError(t, err)
	require.JSONEq(t, lampEffect, string(*cmd.ExpectedEffect))
}

func TestEffectDraftValidation(t *testing.T) {
	f, req := effectFixture(t)
	bad := strings.Replace(lampEffect, "watts", "fahrenheit", 1)
	req.ExpectedEffect = &bad
	_, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.ErrorIs(t, err, effect.ErrCalculated)
	req.ExpectedEffect = new(lampEffect)
	_, err = f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	missing := strings.Replace(lampEffect, "watts", "absent", 1)
	wrongUnit := strings.Replace(lampEffect, "W", "kW", 1)
	for raw, want := range map[string]error{"": effect.ErrJSON, missing: effect.ErrMetric, wrongUnit: effect.ErrUnit} {
		_, err := f.api.UpdateCommandDefinition(f.ctx, req.Token, &CommandDefinitionUpdateRequest{ExpectedEffect: dcgraphql.OptionalStringOf(raw)})
		require.ErrorIs(t, err, want)
	}
	seedDeviceProfile(t, f.api, f.ctx, "other")
	_, err = f.api.UpdateCommandDefinition(f.ctx, req.Token, &CommandDefinitionUpdateRequest{DeviceProfileToken: dcgraphql.OptionalStringOf("other")})
	require.ErrorIs(t, err, effect.ErrMetric)
}

func TestEffectPublishRechecksVersionMetrics(t *testing.T) {
	for name, want := range map[string]error{"removed": effect.ErrMetric, "calculated": effect.ErrCalculated, "unit": effect.ErrUnit} {
		t.Run(name, func(t *testing.T) {
			f, req := effectFixture(t)
			_, err := f.api.CreateCommandDefinition(f.ctx, req)
			require.NoError(t, err)
			_, err = f.publish()
			require.NoError(t, err)
			if name == "unit" {
				_, err = f.api.UpdateMetricDefinition(f.ctx, "power", &MetricDefinitionUpdateRequest{Unit: dcgraphql.OptionalStringOf("kW")})
			} else {
				_, err = f.api.DeleteMetricDefinition(f.ctx, "power")
			}
			require.NoError(t, err)
			if name == "calculated" {
				f.metric("watts", "DOUBLE", "temperature * 2.0")
			}
			_, err = f.publish()
			require.ErrorIs(t, err, want)
			require.Equal(t, int32(1), f.profile().ActiveVersion.Int32)
		})
	}
}

func TestEffectProfileCopyImportAndRollback(t *testing.T) {
	f, req := effectFixture(t)
	_, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	v, err := f.publish()
	require.NoError(t, err)
	snap, err := ParseProfileSnapshot(v.Snapshot)
	require.NoError(t, err)
	require.JSONEq(t, lampEffect, string(*snap.Commands[0].ExpectedEffect))
	var legacy struct {
		Commands []struct{ CommandKey string } `json:"commands"`
	}
	require.NoError(t, json.Unmarshal(v.Snapshot, &legacy))
	require.Equal(t, "light", legacy.Commands[0].CommandKey)

	p := f.profile()
	p.CommandDefinitions = []CommandDefinition{*snap.Commands[0]}
	copied := cloneDeviceProfile(p)
	raw := string(*copied.CommandDefinitions[0].ExpectedEffect)
	require.JSONEq(t, lampEffect, raw)
	// Re-author a copied definition through the command draft boundary.
	seedDeviceProfile(t, f.api, f.ctx, "other")
	req.DeviceProfileToken, req.Token, req.ExpectedEffect = "other", "copy", &raw
	_, err = f.api.CreateCommandDefinition(f.ctx, req)
	require.ErrorIs(t, err, effect.ErrMetric)
	_, err = f.api.CreateMetricDefinition(f.ctx, &MetricDefinitionCreateRequest{
		DeviceProfileToken: "other", Token: "copy-power", MetricKey: "watts", DataType: "DOUBLE", Unit: new("W"),
	})
	require.NoError(t, err)
	imported, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	require.JSONEq(t, lampEffect, string(*imported.ExpectedEffect))
	_, err = f.api.UpdateCommandDefinition(f.ctx, "light", &CommandDefinitionUpdateRequest{ExpectedEffect: dcgraphql.ClearedString()})
	require.NoError(t, err)
	_, err = f.api.DeleteMetricDefinition(f.ctx, "power")
	require.NoError(t, err)
	_, err = f.publish()
	require.NoError(t, err)
	f.api.EffectChecks = false
	_, err = f.api.RollbackDeviceProfile(f.ctx, "meter", 1)
	require.ErrorIs(t, err, ErrEffectChecksDisabled)
	f.api.EffectChecks = true
	_, err = f.api.RollbackDeviceProfile(f.ctx, "meter", 1)
	require.NoError(t, err)
	active := activeSnapshot(t, f.api, f.ctx, p.ID)
	require.JSONEq(t, lampEffect, string(*active.Commands[0].ExpectedEffect))
}
