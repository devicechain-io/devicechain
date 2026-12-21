// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// orphanAuditQuery is the post-rollout query exactly as the activation contract publishes it:
// the SELECT of its sql block, without the read-only transaction around it.
func orphanAuditQuery(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../../core/controljournal/ACTIVATION_CONTRACT.md")
	require.NoError(t, err)
	doc := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(doc, "SELECT 'provisioning_profiles'")
	require.GreaterOrEqual(t, start, 0, "the contract publishes the orphan query")
	end := strings.Index(doc[start:], ";")
	require.Greater(t, end, 0)
	return doc[start : start+end]
}

// The repair the release note and the contract give for each row the orphan query lists must be
// possible through the API: a provisioning profile moved to an existing type, a device type
// pointed at an existing profile or cleared, a definition deleted. The orphans are planted as a
// pod of the previous release could leave them, the query must list each, and after the
// documented repair it must list none.
func TestClaimsV20DMOrphanRepairPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	api.EnrollmentKeys = testEnrollmentKeys
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	audit := func() []string {
		rows, err := sys.Raw(orphanAuditQuery(t)).Rows()
		require.NoError(t, err)
		defer rows.Close()
		var found []string
		for rows.Next() {
			var table, owner, token string
			require.NoError(t, rows.Scan(&table, &owner, &token))
			if owner == tenant {
				found = append(found, table+"/"+token)
			}
		}
		require.NoError(t, rows.Err())
		sort.Strings(found)
		return found
	}
	require.Empty(t, audit(), "a clean tenant has no orphans")

	// A provisioning profile whose type is gone.
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "doomed-type"})
	require.NoError(t, err)
	_, err = api.CreateProvisioningProfile(ctx, &ProvisioningProfileCreateRequest{Token: "orphan-pp", ProvisionKey: "orphan-pp-key",
		Strategy: string(ProvisionAllowNew), DeviceTypeToken: "doomed-type", Enabled: true})
	require.NoError(t, err)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".device_types WHERE tenant_id = ? AND token = 'doomed-type'`, tenant).Error)

	// Two device types, and three definitions, whose profile is gone.
	doomed := "doomed-profile"
	_, err = api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: doomed})
	require.NoError(t, err)
	_, err = api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "kept-profile"})
	require.NoError(t, err)
	for _, token := range []string{"orphan-type-clear", "orphan-type-repoint"} {
		_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: token, ProfileToken: &doomed})
		require.NoError(t, err)
	}
	_, err = api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: "orphan-cmd", DeviceProfileToken: doomed, CommandKey: "drive"})
	require.NoError(t, err)
	_, err = api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: "orphan-metric", DeviceProfileToken: doomed, MetricKey: "tempC", DataType: string(MetricDouble)})
	require.NoError(t, err)
	_, err = api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: "orphan-rule", DeviceProfileToken: doomed, Definition: `{}`})
	require.NoError(t, err)
	require.NoError(t, sys.Exec(`DELETE FROM "device-management".device_profiles WHERE tenant_id = ? AND token = ?`, tenant, doomed).Error)

	require.Equal(t, []string{
		"command_definitions/orphan-cmd", "detection_rules/orphan-rule", "device_types/orphan-type-clear",
		"device_types/orphan-type-repoint", "metric_definitions/orphan-metric", "provisioning_profiles/orphan-pp",
	}, audit(), "the query lists every planted orphan")

	// The documented repairs.
	_, err = api.UpdateProvisioningProfile(ctx, "orphan-pp", &ProvisioningProfileUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("sensor")})
	require.NoError(t, err, "a provisioning profile moves to an existing type")
	_, err = api.UpdateDeviceType(ctx, "orphan-type-clear", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err, "a device type's dangling profile is cleared")
	_, err = api.UpdateDeviceType(ctx, "orphan-type-repoint", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("kept-profile")})
	require.NoError(t, err, "a device type is pointed at an existing profile")
	for _, remove := range []func() (bool, error){
		func() (bool, error) { return api.DeleteCommandDefinition(ctx, "orphan-cmd") },
		func() (bool, error) { return api.DeleteMetricDefinition(ctx, "orphan-metric") },
		func() (bool, error) { return api.DeleteDetectionRule(ctx, "orphan-rule") },
	} {
		deleted, err := remove()
		require.NoError(t, err, "a definition is deleted")
		require.True(t, deleted)
	}
	require.Empty(t, audit(), "after the documented repairs the query lists nothing")
}
