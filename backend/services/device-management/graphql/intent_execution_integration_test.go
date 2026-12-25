// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestExecutionPreviewReadsOnlyCurrentPostgresHeads(t *testing.T) {
	s := newSeamExec(t)
	v, _ := s.fleet()
	rows, _ := s.walk(target("quay", v), 10)
	require.Len(t, rows, 6)
	reviewed := make([]any, len(rows))
	for i, row := range rows {
		reviewed[i] = map[string]any{"deviceId": row.DeviceId, "token": row.Token}
	}
	vars := executionVariables(reviewed)
	input := vars["input"].(map[string]any)
	input["target"] = target("quay", v)
	type member struct{ DeviceId, Token, Generation, Revision, Code string }
	type snapshot struct {
		Digest                                        string
		DigestVersion, MemberCount, MaxDevicesPerWave int
		Members, Wave                                 []member
		ClaimsEnforced                                bool
		Interlock                                     string
	}
	type answer struct {
		Rejected bool
		Code     string
		Snapshot *snapshot
	}
	// Count every version of the tenant's records, including changes in
	// place (xmin). A failed compare must also leave the store untouched.
	state := func() []string {
		var result []string
		for _, table := range []string{"entity_attributes", "entity_attribute_generations", "device_configuration_revisions",
			"fleet_operations", "fleet_operation_lines", "control_claims", "control_claim_heads", "effect_permits", "agent_effect_outboxes"} {
			var versions []string
			require.NoError(t, s.api.RDB.DB(core.WithSystemContext(s.ctx)).Table(table).Where("tenant_id = ?", s.tenant).Order("xmin::text").Pluck("xmin::text", &versions).Error)
			result = append(result, table)
			result = append(result, versions...)
		}
		return result
	}
	run := func(want string) *snapshot {
		before := state()
		var out struct{ PreviewIntentExecution answer }
		s.ok(executionDocument, vars, &out)
		require.Equal(t, before, state())
		got := out.PreviewIntentExecution
		require.Equal(t, want, got.Code)
		require.Equal(t, want != "", got.Rejected)
		if want != "" {
			require.Nil(t, got.Snapshot)
		} else {
			require.NotNil(t, got.Snapshot)
		}
		return got.Snapshot
	}
	first := run("")
	require.Equal(t, 1, first.DigestVersion)
	require.Equal(t, 6, first.MemberCount)
	require.Equal(t, 2, first.MaxDevicesPerWave)
	require.Equal(t, control.Enforced, first.ClaimsEnforced)
	require.Equal(t, "UNAVAILABLE", first.Interlock)
	require.Equal(t, "IN_SYNC", first.Members[0].Code)
	require.Equal(t, "KEY_UNDECLARED", first.Members[5].Code)
	require.Len(t, first.Wave, 2)
	require.Equal(t, "lamp-2", first.Wave[0].Token)
	require.Equal(t, "lamp-3", first.Wave[1].Token)
	vars["expected"] = first.Digest
	require.Equal(t, first, run(""))
	// Same-value write on an in-sync member outside the wave.
	value := "41"
	_, err := s.api.SetEntityAttribute(s.ctx, &model.EntityAttributeSetRequest{EntityType: "device", Entity: "lamp-1", Scope: "SHARED", AttrKey: "dim", ValueType: "LONG", Value: &value})
	require.NoError(t, err)
	run("STALE_PREVIEW")
	delete(vars, "expected")
	fresh := run("")
	require.NotEqual(t, first.Members[0].Generation, fresh.Members[0].Generation)
	require.NotEqual(t, first.Digest, fresh.Digest)
	input["reviewed"] = reviewed[:5]
	run("UNREVIEWED_MEMBER")
	input["maxDevices"] = 5
	run("TARGET_TOO_LARGE")
}
