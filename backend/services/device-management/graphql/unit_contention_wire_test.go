// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A stationary owner and a persistently busy row suffice for STALE_WRITE.
// Exercise the served schema so the error extension survives every resolver.
func TestUnitContentionOnTheWire(t *testing.T) {
	ctx := withAuthorities(gatewayWireCtx(t), auth.DeviceWrite, auth.DeviceRead)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	db := api.RDB.DB(ctx)
	var child model.Device
	require.NoError(t, db.Where("token = ?", "c1").First(&child).Error)
	profile := &model.ProvisioningProfile{DeviceTypeId: child.DeviceTypeId}
	profile.Token = "issuer"
	require.NoError(t, db.Create(profile).Error)
	cred, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
		Token: "pin", DeviceToken: "c1", CredentialType: string(model.CredentialAccessToken), CredentialId: "test-token-0123456789abcdefghij", Enabled: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(cred).UpdateColumn("provisioning_profile_id", profile.ID).Error)
	var attempts int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:unit-contention", func(tx *gorm.DB) {
		l, ok := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if ok && l.Options == "NOWAIT" && (tx.Statement.Table == "devices" || tx.Statement.Table == "device_credentials") {
			attempts++
			tx.AddError(&pgconn.PgError{Code: "55P03"})
		}
	}))
	for _, tc := range []struct {
		name, query string
		vars        map[string]any
	}{
		{"assign", assignGatewayMutation, map[string]any{"d": "c1", "g": "gw"}},
		{"move", wireUpdateCredential, map[string]any{"token": "pin", "request": map[string]any{"deviceToken": "c2"}}},
		{"delete", `mutation { deleteDeviceCredential(token:"pin") }`, nil},
		{"revoke", `mutation { revokeProvisionedDevices(profileToken:"issuer") }`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts = 0
			qe := onlyError(t, execServed(t, ctx, tc.query, tc.vars))
			require.Equal(t, "STALE_WRITE", qe.Extensions["code"], qe.Message)
			require.Equal(t, 3, attempts)
			var pin model.DeviceCredential
			require.NoError(t, db.First(&pin, cred.ID).Error)
			require.True(t, pin.Enabled)
			require.Equal(t, child.ID, pin.DeviceId)
			var after model.Device
			require.NoError(t, db.First(&after, child.ID).Error)
			require.Nil(t, after.GatewayId)
		})
	}
}
