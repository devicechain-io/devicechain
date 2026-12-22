// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SQLite drops FOR when rendering SQL. Observe the requested locks before
// rendering, and simulate PostgreSQL refusing each nonblocking acquisition.
func refuseUnitLock(t *testing.T, api *Api, table string) *[]clause.Locking {
	t.Helper()
	var seen []clause.Locking
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:refuse-unit-lock", func(tx *gorm.DB) {
		lock, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if ok && tx.Statement.Table == table {
			seen = append(seen, lock)
			if lock.Options == "NOWAIT" {
				tx.AddError(&pgconn.PgError{Code: "55P03"})
			}
		}
	}))
	return &seen
}

func TestGatewayYieldsOnLaterDevice(t *testing.T) {
	api, ctx := gatewayFixture(t, "first", "second")
	seen := refuseUnitLock(t, api, "devices")
	_, err := api.AssignDeviceGateway(ctx, "second", "first")
	require.ErrorIs(t, err, errDevicesBusy, "later device must yield, locks %v", *seen)
	require.Len(t, *seen, 2*withdrawalAttempts)
	for i, l := range *seen {
		require.Equal(t, unitLockStrength, l.Strength)
		require.Equal(t, []string{"", "NOWAIT"}[i%2], l.Options)
	}
	require.Nil(t, gatewayOf(t, api, ctx, "second"))
}

func TestProfileDeleteYieldsOnEarmarks(t *testing.T) {
	f := newProvFixture(t)
	p := f.profile("ear", ProvisionAllowNew)
	f.device("a", "one", "dt-a", "ear")
	f.device("b", "two", "dt-a", "ear")
	seen := refuseUnitLock(t, f.api, "devices")
	deleted, err := f.api.DeleteProvisioningProfile(f.ctx, "ear")
	require.ErrorIs(t, err, errDevicesBusy, "parent-held writer must yield, locks %v", *seen)
	require.False(t, deleted)
	require.Len(t, *seen, withdrawalAttempts)
	require.Equal(t, p.ID, f.profileID("ear"))
}

func TestRepointYieldsOnMembers(t *testing.T) {
	api, ctx := newRosterEmitTestApi(t), partialUpdateCtx()
	seedTypeWithProfile(t, api, ctx)
	for _, token := range []string{"a", "b"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	seen := refuseUnitLock(t, api, "devices")
	_, err := api.UpdateDeviceType(ctx, "sensor", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("")})
	require.ErrorIs(t, err, errDevicesBusy, "parent-held writer must yield, locks %v", *seen)
	require.Len(t, *seen, withdrawalAttempts)
	require.NotNil(t, reloadType(t, api, ctx).ProfileId, "rollback must include the type update")
}

func TestRepointFreezesMembershipBeforeDeviceScan(t *testing.T) {
	api, ctx := newRosterEmitTestApi(t), partialUpdateCtx()
	seedTypeWithProfile(t, api, ctx)
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "member", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	fenced, scanned := false, false
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:membership", func(tx *gorm.DB) {
		l, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if !ok {
			return
		}
		switch tx.Statement.Table {
		case "device_types":
			fenced = l.Strength == "UPDATE" && l.Options == "NOWAIT" && tx.RowsAffected == 1
		case "devices":
			scanned = true
			require.True(t, fenced, "incoming device FK KEY SHARE can still join between scan and stamp")
		}
	}))
	_, err = api.UpdateDeviceType(ctx, "sensor", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("")})
	require.NoError(t, err)
	require.True(t, scanned)
}

func TestRetypePinsSourceBeforeDevice(t *testing.T) {
	f := newProvFixture(t)
	d := f.device("unit", "one", "dt-a", "")
	seen := refuseUnitLock(t, f.api, "device_types")
	_, err := f.api.UpdateDevice(f.ctx, d.Token, &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("dt-b")})
	require.ErrorIs(t, err, errDevicesBusy, "missing nonblocking source type pin: %v", *seen)
	require.Len(t, *seen, withdrawalAttempts)
	require.Equal(t, d.DeviceTypeId, deviceOf(t, f.api, f.ctx, d.Token).DeviceTypeId)
}

func TestCredentialEditYieldsToLegacyMove(t *testing.T) {
	api, ctx := gatewayFixture(t, "owner")
	c := seedCredential(t, api, ctx, "owner", "pin", material(17), true, nil)
	seen := refuseUnitLock(t, api, "device_credentials")
	var req DeviceCredentialUpdateRequest
	req.Metadata.Set, req.Metadata.Value = true, strp(`{"site":"new"}`)
	_, err := api.UpdateDeviceCredential(ctx, c.Token, &req)
	require.ErrorIs(t, err, errDevicesBusy, "owner-held edit must yield to the legacy move, locks %v", *seen)
	require.Len(t, *seen, withdrawalAttempts)
	var got DeviceCredential
	require.NoError(t, api.RDB.DB(ctx).First(&got, c.ID).Error)
	require.Equal(t, c.Metadata, got.Metadata)
}

func TestCredentialInsertRetriesIndexContention(t *testing.T) {
	for _, state := range []string{"55P03", "40P01"} {
		t.Run(state, func(t *testing.T) {
			api, ctx := gatewayFixture(t, "owner")
			attempts := 0
			require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:create").Register("test:index-wait", func(tx *gorm.DB) {
				if tx.Statement.Table == "device_credentials" {
					attempts++
					if attempts == 1 {
						tx.AddError(&pgconn.PgError{Code: state})
					}
				}
			}))
			_, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{Token: "pin", DeviceToken: "owner", CredentialType: string(CredentialAccessToken), CredentialId: material(17), Enabled: true})
			require.NoError(t, err, "retry the whole admitted transaction after index contention")
			require.Equal(t, 2, attempts)
			var rows []DeviceCredential
			require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
			require.Len(t, rows, 1)
		})
	}
}

func TestCredentialPinsYieldAfterDeviceAdmission(t *testing.T) {
	for _, op := range []string{"delete credential", "delete device", "replace", "reset", "revoke"} {
		t.Run(op, func(t *testing.T) {
			api, ctx := replacementTestApi(t)
			var token string
			if op == "reset" || op == "revoke" {
				f := newProvFixture(t)
				f.profile("issuer", ProvisionAllowNew)
				res, err := f.register("issuer", "serial", material(18))
				require.NoError(t, err)
				api, ctx, token = f.api, f.ctx, res.DeviceToken
			} else {
				token = seedReplacementDevice(t, api, ctx, "unit").Token
				seedCredential(t, api, ctx, token, "pin", material(18), true, nil)
			}
			seen := refuseUnitLock(t, api, "device_credentials")
			var err error
			switch op {
			case "delete credential":
				_, err = api.DeleteDeviceCredential(ctx, "pin")
			case "delete device":
				_, err = api.DeleteDevice(ctx, token)
			case "replace":
				_, err = api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: token}, "operator", time.Now())
			case "reset":
				_, err = api.ResetDeviceProvisioning(ctx, token)
			case "revoke":
				_, err = api.RevokeProvisionedDevices(ctx, "issuer")
			}
			require.ErrorIs(t, err, errDevicesBusy)
			require.Len(t, *seen, withdrawalAttempts)
			var pins []DeviceCredential
			require.NoError(t, api.RDB.DB(ctx).Find(&pins).Error)
			require.Len(t, pins, 1)
			require.True(t, pins[0].Enabled)
			require.Equal(t, deviceOf(t, api, ctx, token).ID, pins[0].DeviceId)
		})
	}
}

func TestDeviceProfileDeleteYieldsOnItsDefinitions(t *testing.T) {
	api, ctx := newRosterEmitTestApi(t), partialUpdateCtx()
	profile, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "gone"})
	require.NoError(t, err)
	command, err := api.CreateCommandDefinition(ctx, &CommandDefinitionCreateRequest{Token: "cmd", DeviceProfileToken: "gone", CommandKey: "drive"})
	require.NoError(t, err)
	seen := refuseUnitLock(t, api, "command_definitions")
	deleted, err := api.DeleteDeviceProfile(ctx, "gone")
	require.ErrorIs(t, err, errProfileRowsBusy)
	require.False(t, deleted)
	require.Len(t, *seen, withdrawalAttempts)
	require.NoError(t, api.RDB.DB(ctx).First(&DeviceProfile{}, profile.ID).Error)
	require.NoError(t, api.RDB.DB(ctx).First(&CommandDefinition{}, command.ID).Error)
}
