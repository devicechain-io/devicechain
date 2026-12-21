// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// requireForeignKeyRefusal requires err to be PostgreSQL's foreign-key violation on the named
// constraint, so an unrelated failure of the same write cannot pass for the refusal.
func requireForeignKeyRefusal(t *testing.T, err error, constraint, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "%s: want a foreign-key refusal, got %v", what, err)
	require.Equal(t, "23503", pgErr.Code, "%s: %v", what, err)
	require.Equal(t, constraint, pgErr.ConstraintName, what)
}

// A row written with its parent read before the write must not write that parent back: a
// parent deleted meanwhile would be inserted again. Each write below hangs off a device or a
// type it looked up by token first; the hook deletes that parent between the lookup and the
// write, before GORM would save the association. Each write is held to its exact outcome: a
// foreign-key refusal on its own constraint, or a claim in the state the operation leaves it
// in, so a write that failed for some other reason does not pass. (Definitions and provisioning
// profiles hold their parent row instead: TestClaimsV20DMDefinitionNeverOutlivesItsProfilePostgres
// and TestClaimsV20DMProfileNeverOutlivesItsTypePostgres.)
func TestClaimsV20DMDeletedParentStaysDeletedPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	api.EnrollmentKeys = testEnrollmentKeys
	api.DeviceSecretKey = testSecretKey
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	type pauseKey struct{}
	var table, parentTable, parent string
	var fired, held bool
	var hookErr error
	// deleteParent deletes the parent, and for a device its token's tombstone, each exactly once.
	// Its wait for a row lock is bounded, and running out of it is reported as held rather than
	// as an error: a write that holds its parent row (as a device writer does once it locks the
	// device before writing) makes the delete wait for it instead of racing it; that case is then
	// judged by its heldOutcome below.
	deleteParent := func(bounded bool) (bool, error) {
		var waited bool
		err := sys.Transaction(func(tx *gorm.DB) error {
			if bounded {
				if err := tx.Exec(`SET LOCAL lock_timeout = '2s'`).Error; err != nil {
					return err
				}
			}
			res := tx.Exec(`DELETE FROM "device-management".`+parentTable+` WHERE tenant_id = ? AND token = ?`, tenant, parent)
			if res.Error != nil {
				if bounded && rdb.IsLockNotAvailable(res.Error) {
					waited = true
				}
				return res.Error
			}
			if res.RowsAffected != 1 {
				return fmt.Errorf("deleted %d %s rows, want 1", res.RowsAffected, parentTable)
			}
			if parentTable != "devices" {
				return nil
			}
			// A deleted device's token is quarantined, which alone refuses its re-insert; the
			// quarantine ends (a sweep or an early release removes the tombstone), and what this
			// test holds the write to must hold after that too.
			res = tx.Exec(`DELETE FROM "device-management".device_token_tombstones WHERE tenant_id = ? AND token = ?`, tenant, parent)
			if res.Error == nil && res.RowsAffected != 1 {
				return fmt.Errorf("removed %d tombstones, want 1", res.RowsAffected)
			}
			return res.Error
		})
		if waited {
			return true, nil
		}
		return false, err
	}
	hook := func(tx *gorm.DB) {
		if tx.Statement.Context.Value(pauseKey{}) == nil || fired || tx.Statement.Table != table {
			return
		}
		fired = true
		held, hookErr = deleteParent(true)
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
	// claimIs is the outcome of a claim write: it succeeds, and the claim it wrote is left in
	// status. A claim names its device with no foreign key, so it is written although the device
	// is gone; what matters is that the device is not written back with it.
	var deviceID uint
	claimIs := func(status ClaimStatus) func(t *testing.T, parent string, err error) {
		return func(t *testing.T, parent string, err error) {
			t.Helper()
			require.NoError(t, err, parent)
			var got []DeviceClaim
			require.NoError(t, sys.Where("tenant_id = ? AND device_id = ?", tenant, deviceID).Find(&got).Error)
			require.Len(t, got, 1, parent)
			require.Equal(t, string(status), got[0].Status, parent)
		}
	}
	refusedBy := func(constraint string) func(t *testing.T, parent string, err error) {
		return func(t *testing.T, parent string, err error) {
			t.Helper()
			requireForeignKeyRefusal(t, err, constraint, parent)
		}
	}

	i := 0
	for _, c := range []struct {
		name, table, parentTable string
		parent                   func(token string) error
		write                    func(ctx context.Context, parent string) error
		outcome                  func(t *testing.T, parent string, err error)
		// heldOutcome judges a write that held its device, so the delete could only follow it
		// (nil: this writer must never hold its parent). The device is then deleted through
		// DeleteDevice, as an operator would, and must take what the write left on it.
		heldOutcome func(t *testing.T, parent string, err error)
	}{
		{"claim open", "device_claims", "devices", device,
			func(ctx context.Context, parent string) error {
				_, err := api.InitiateDeviceClaim(ctx, &DeviceClaimInitiateRequest{DeviceToken: parent, ClaimSecret: secret})
				return err
			}, claimIs(ClaimStatusOpen), claimIs(ClaimStatusOpen)},
		{"claim reopen", "device_claims", "devices", claimed,
			func(ctx context.Context, parent string) error {
				_, err := api.InitiateDeviceClaim(ctx, &DeviceClaimInitiateRequest{DeviceToken: parent, ClaimSecret: secret + "-again"})
				return err
			}, claimIs(ClaimStatusOpen), claimIs(ClaimStatusOpen)},
		{"claim cancel", "device_claims", "devices", claimed,
			func(ctx context.Context, parent string) error {
				canceled, err := api.CancelDeviceClaim(ctx, parent)
				if err == nil && !canceled {
					return errors.New("the open claim was not cancelled")
				}
				return err
			}, claimIs(ClaimStatusCanceled), claimIs(ClaimStatusCanceled)},
		{"claim redeem", "device_claims", "devices", claimed,
			func(ctx context.Context, parent string) error {
				_, err := api.ClaimDevice(ctx, &DeviceClaimRequest{DeviceToken: parent, ClaimSecret: secret, CustomerToken: "owner"}, time.Now())
				return err
			}, claimIs(ClaimStatusClaimed), claimIs(ClaimStatusClaimed)},
		{"credential create", "device_credentials", "devices", device,
			func(ctx context.Context, parent string) error {
				_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "cred-" + parent, DeviceToken: parent,
					CredentialType: string(CredentialAccessToken), CredentialId: "id-" + parent, Enabled: true})
				return err
			}, refusedBy("fk_device-management_device_credentials_device"),
			// Written for a device that still existed; DeleteDevice then removes it with the device.
			func(t *testing.T, parent string, err error) { t.Helper(); require.NoError(t, err, parent) }},
		{"area create", "areas", "area_types",
			func(token string) error {
				_, err := api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateArea(ctx, &AreaCreateRequest{Token: "a-" + parent, AreaTypeToken: parent})
				return err
			}, refusedBy("fk_device-management_area_types_areas"), nil},
		{"asset create", "assets", "asset_types",
			func(token string) error {
				_, err := api.CreateAssetType(ctx, &AssetTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateAsset(ctx, &AssetCreateRequest{Token: "a-" + parent, AssetTypeToken: parent})
				return err
			}, refusedBy("fk_device-management_asset_types_assets"), nil},
		{"customer create", "customers", "customer_types",
			func(token string) error {
				_, err := api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: token})
				return err
			},
			func(ctx context.Context, parent string) error {
				_, err := api.CreateCustomer(ctx, &CustomerCreateRequest{Token: "c-" + parent, CustomerTypeToken: parent})
				return err
			}, refusedBy("fk_device-management_customer_types_customers"), nil},
	} {
		i++
		table, parentTable, parent, fired, held, hookErr = c.table, c.parentTable, fmt.Sprintf("gone-%d-%s", i, c.table), false, false, nil
		require.NoError(t, c.parent(parent), c.name)
		if c.parentTable == "devices" {
			var ids []uint
			require.NoError(t, sys.Model(&Device{}).Where("tenant_id = ? AND token = ?", tenant, parent).Pluck("id", &ids).Error)
			require.Len(t, ids, 1, c.name)
			deviceID = ids[0]
		}
		err := c.write(context.WithValue(ctx, pauseKey{}, true), parent)
		if !fired {
			t.Fatalf("%s: the write never reached the hook: %v", c.name, err)
		}
		require.NoError(t, hookErr, "%s: the parent was deleted between its lookup and the write", c.name)
		if held {
			// The write held its device, so the delete could only follow it: the write is judged
			// as one on a live device, and DeleteDevice must then remove the device with what the
			// write left on it (its credentials, its ownership edges).
			require.NotNil(t, c.heldOutcome, "%s: this writer must never hold its parent", c.name)
			t.Logf("%s: the write held its device; the delete follows it", c.name)
			c.heldOutcome(t, parent, err)
			deleted, delErr := api.DeleteDevice(ctx, parent)
			require.NoError(t, delErr, "%s: the device is deleted once the write ends", c.name)
			require.True(t, deleted, c.name)
			var credentials, edges int64
			require.NoError(t, sys.Model(&DeviceCredential{}).Where("tenant_id = ? AND device_id = ?", tenant, deviceID).Count(&credentials).Error)
			require.Zero(t, credentials, "%s: the device's credentials went with it", c.name)
			require.NoError(t, sys.Model(&EntityRelationship{}).Where("tenant_id = ? AND ((source_type = ? AND source_id = ?) OR (target_type = ? AND target_id = ?))",
				tenant, "device", deviceID, "device", deviceID).Count(&edges).Error)
			require.Zero(t, edges, "%s: the device's edges went with it", c.name)
		}
		var n int64
		require.NoError(t, sys.Table(`"device-management".`+c.parentTable).Where("tenant_id = ? AND token = ?", tenant, parent).Count(&n).Error)
		require.Zero(t, n, "%s: the deleted %s row was not written back", c.name, c.parentTable)
		if !held {
			c.outcome(t, parent, err)
		}
	}
}
