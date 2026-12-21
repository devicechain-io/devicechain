// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// Another transaction holds the rows for longer than the retry budget. Every served mutation
// answers STALE_WRITE, writes nothing, and works once the rows are free.
func TestUnitContentionOnTheWirePostgres(t *testing.T) {
	api := newReadinessPostgresApi(t)
	api.DeviceSecretKey = dmtest.DeviceSecretKey()
	tenant := fmt.Sprintf("contend%d", time.Now().UnixNano())
	ctx := context.WithValue(core.WithTenant(t.Context(), tenant), gqlcore.ContextApiKey, api)
	ctx = withAuthorities(ctx, auth.DeviceWrite, auth.DeviceRead)
	db := api.RDB.DB(ctx)
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "dt"})
	require.NoError(t, err)
	ids := map[string]uint{}
	for _, token := range []string{"c1", "c2"} {
		d, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: token, DeviceTypeToken: "dt"})
		require.NoError(t, err)
		ids[token] = d.ID
	}
	create := &model.DeviceCredentialCreateRequest{Token: "pin", DeviceToken: "c1", CredentialType: string(model.CredentialAccessToken),
		CredentialId: "test-token-0123456789-" + tenant, Enabled: true}
	cred, err := api.CreateDeviceCredential(ctx, create)
	require.NoError(t, err)

	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	require.NoError(t, held.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, ids["c2"]).Error)
	require.NoError(t, held.Exec(`SELECT id FROM "device-management".device_credentials WHERE id = ? FOR UPDATE`, cred.ID).Error)
	mutations := []struct {
		name, query string
		vars        map[string]any
	}{
		{"assign", assignGatewayMutation, map[string]any{"d": "c1", "g": "c2"}},
		{"move", wireUpdateCredential, map[string]any{"token": "pin", "request": map[string]any{"deviceToken": "c2"}}},
		{"delete", `mutation { deleteDeviceCredential(token:"pin") }`, nil},
	}
	for _, m := range mutations {
		t.Run(m.name, func(t *testing.T) {
			start := time.Now()
			qe := onlyError(t, execServed(t, ctx, m.query, m.vars))
			require.Equal(t, "STALE_WRITE", qe.Extensions["code"], qe.Message)
			require.Less(t, time.Since(start), 5*time.Second)
			var pin model.DeviceCredential
			require.NoError(t, db.First(&pin, cred.ID).Error)
			require.Equal(t, ids["c1"], pin.DeviceId)
			var child model.Device
			require.NoError(t, db.First(&child, ids["c1"]).Error)
			require.Nil(t, child.GatewayId)
		})
	}
	require.NoError(t, held.Rollback().Error)
	for _, m := range mutations {
		requireNoErrors(t, execServed(t, ctx, m.query, m.vars), m.name)
	}
}
