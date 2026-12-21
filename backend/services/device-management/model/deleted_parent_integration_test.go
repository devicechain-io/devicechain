// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A row written with its parent read before the write must not write that parent back: a
// parent deleted meanwhile would be inserted again. Each write below hangs off a device, a type
// or a profile it looked up by token first; the hook deletes that parent between the lookup and
// the write.
func TestDMDeletedParentStaysDeletedPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	api.EnrollmentKeys = testEnrollmentKeys
	api.DeviceSecretKey = testSecretKey
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	type pauseKey struct{}
	var table, parentTable, parent string
	var fired bool
	var hookErr error
	hook := func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != table {
			return
		}
		fired = true
		hookErr = sys.Exec(`DELETE FROM "device-management".`+parentTable+` WHERE tenant_id = ? AND token = ?`, tenant, parent).Error
		if hookErr == nil && parentTable == "devices" {
			// A deleted device's token is quarantined, which alone refuses its re-insert; the
			// quarantine ends (a sweep or an early release removes the tombstone), and what this
			// test holds the write to must hold after that too.
			hookErr = sys.Exec(`DELETE FROM "device-management".device_token_tombstones WHERE tenant_id = ? AND token = ?`, tenant, parent).Error
		}
	}
	creates, updates := api.RDB.Database.Callback().Create(), api.RDB.Database.Callback().Update()
	require.NoError(t, creates.Before("gorm:save_before_associations").Register("test:dm_parent_delete", hook))
	require.NoError(t, updates.Before("gorm:save_before_associations").Register("test:dm_parent_delete", hook))
	t.Cleanup(func() {
		_ = creates.Remove("test:dm_parent_delete")
		_ = updates.Remove("test:dm_parent_delete")
	})
	owners := &CustomerType{}
	owners.Token = "owners"
	require.NoError(t, api.RDB.DB(ctx).Create(owners).Error)
	_, err := api.CreateCustomer(ctx, &CustomerCreateRequest{Token: "owner", CustomerTypeToken: owners.Token})
	require.NoError(t, err)
	const secret = "parent-claim-secret-0123"
	device := func(token string) error {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		return err
	}
	claimed := func(token string) error {
		if err := device(token); err != nil {
			return err
		}
		_, err := api.InitiateDeviceClaim(ctx, &DeviceClaimInitiateRequest{DeviceToken: token, ClaimSecret: secret})
		return err
	}

	i := 0
	for _, c := range []struct {
		table, parentTable string
		// refused is whether the create must fail: its parent is a foreign key.
		refused bool
		parent  func(token string) error
		create  func(ctx context.Context, parent string) error
	}{
		// A claim and a credential are read with their device (and it with its type). A claim
		// carries no foreign key to its device, so only the device staying deleted is asserted.
		{"device_claims", "devices", false, device,
			func(ctx context.Context, parent string) error {
				_, err := api.InitiateDeviceClaim(ctx, &DeviceClaimInitiateRequest{DeviceToken: parent, ClaimSecret: secret})
				return err
			}},
		{"device_claims", "devices", false, claimed,
			func(ctx context.Context, parent string) error {
				_, err := api.InitiateDeviceClaim(ctx, &DeviceClaimInitiateRequest{DeviceToken: parent, ClaimSecret: secret + "-again"})
				return err
			}},
		{"device_claims", "devices", false, claimed,
			func(ctx context.Context, parent string) error {
				_, err := api.CancelDeviceClaim(ctx, parent)
				return err
			}},
		{"device_claims", "devices", false, claimed,
			func(ctx context.Context, parent string) error {
				_, err := api.ClaimDevice(ctx, &DeviceClaimRequest{DeviceToken: parent, ClaimSecret: secret, CustomerToken: "owner"}, time.Now())
				return err
			}},
		{"device_credentials", "devices", true, device,
			func(ctx context.Context, parent string) error {
				_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "cred-" + parent, DeviceToken: parent,
					CredentialType: string(CredentialAccessToken), CredentialId: "id-" + parent, Enabled: true})
				return err
			}},
		{"areas", "area_types", true,
			func(token string) error {
				_, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateArea(ctx, &AreaCreateRequest{Token: "a-" + parent, AreaTypeToken: parent})
				return err
			}},
		{"assets", "asset_types", true,
			func(token string) error {
				_, err := api.CreateAssetType(ctx, &AssetTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateAsset(ctx, &AssetCreateRequest{Token: "a-" + parent, AssetTypeToken: parent})
				return err
			}},
		{"customers", "customer_types", true,
			func(token string) error {
				_, err := api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateCustomer(ctx, &CustomerCreateRequest{Token: "c-" + parent, CustomerTypeToken: parent})
				return err
			}},
		// A definition's profile carries no foreign key, so only the profile staying deleted is
		// asserted for these.
		{"command_definitions", "device_profiles", false,
			func(token string) error {
				_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: "cd-" + parent, DeviceProfileToken: parent, CommandKey: "drive"})
				return err
			}},
		{"metric_definitions", "device_profiles", false,
			func(token string) error {
				_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: "md-" + parent, DeviceProfileToken: parent,
					MetricKey: "tempC", DataType: string(MetricDouble)})
				return err
			}},
		{"detection_rules", "device_profiles", false,
			func(token string) error {
				_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: "dr-" + parent, DeviceProfileToken: parent, Definition: `{}`})
				return err
			}},
	} {
		i++
		table, parentTable, parent, fired, hookErr = c.table, c.parentTable, fmt.Sprintf("gone-%d-%s", i, c.table), false, nil
		require.NoError(t, c.parent(parent), c.table)
		err := c.create(context.WithValue(ctx, pauseKey{}, true), parent)
		if !fired {
			t.Fatalf("%s %d: the write never reached the hook: %v", c.table, i, err)
		}
		require.True(t, fired, "%s %d: the write reached the hook", c.table, i)
		require.NoError(t, hookErr, "%s %d: the parent was deleted between its lookup and the write", c.table, i)
		if c.refused {
			require.Error(t, err, "%s %d: its parent is a foreign key", c.table, i)
		}
		var n int64
		require.NoError(t, sys.Table(`"device-management".`+c.parentTable).Where("tenant_id = ? AND token = ?", tenant, parent).Count(&n).Error)
		require.Zero(t, n, "%s %d: the deleted %s row was not written back", c.table, i, c.parentTable)
	}
}
