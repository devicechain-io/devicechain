// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/nats-io/jwt/v2"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
)

// Seed historical replacements before installing the operation veto, then
// run the rest of the real migrations. No trigger is disabled for the test.
func historyConnectAPI(t *testing.T, _ *natsserver.Server) *model.Api {
	chain := schema.Migrations
	for i, m := range chain {
		if m.ID == schema.NewUnitReplacementSchema().ID {
			chain = chain[:i]
			break
		}
	}
	// An enforcing build asks for a closed route on every write, so the seeding below needs the
	// route table too. The later full run skips both by their IDs.
	chain = append(slices.Clone(chain), schema.NewControlRouteExclusionSchema(), schema.NewControlRouteEligibilitySchema())
	api := newJitDatabase(t, fmt.Sprintf("dchistory%d", time.Now().UnixNano()), chain)
	ctx := core.WithTenant(t.Context(), x509Tenant)
	channel := model.CommandChannelHTTPPull
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "pull", CommandChannel: &channel})
	require.NoError(t, err)
	d, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "meter", DeviceTypeToken: "pull"})
	require.NoError(t, err)
	result := api.RDB.DB(ctx).Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 SELECT ?, ?, now(), '[]', 'previous-' || n, 'ACCESS_TOKEN' FROM generate_series(1,1000) n`, x509Tenant, d.ID)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1000, result.RowsAffected)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	api.RDB.Migrations = schema.Migrations
	require.NoError(t, api.RDB.ExecuteInitialize(t.Context()))
	require.NoError(t, api.RDB.DB(ctx).Exec(`ANALYZE "device-management".device_replacements`).Error)
	return api
}

// Measure the actual password checker, poll authentication and signed pin
// grant, excluding network transport. Interleave modes after warming both.
// Timings are evidence only, with no speed threshold on a shared runner.
func TestConnectHistoryCostPostgres(t *testing.T) {
	r := newX509FixtureWith(t, fixtureOpts{newApi: historyConnectAPI})
	api, ctx := r.api, r.ctx
	r.resp.tenantFenced = func(ctx context.Context, tenant string) error {
		return rdb.CheckTenantFence(ctx, api.RDB.Database, tenant)
	}
	const bearer = "meter-bearer-0123456789abcdef"
	secret := "meter-password-0123456789"
	_, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{Token: "password", DeviceToken: "meter", CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", CredentialValue: &secret, Enabled: true})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{Token: "bearer", DeviceToken: "meter", CredentialType: string(model.CredentialAccessToken), CredentialId: bearer, Enabled: true})
	require.NoError(t, err)
	ca := simCA(t, "Maker Root")
	r.anchor("maker", ca)
	leaf := ca.simDevice(t, "SN-meter", time.Hour)
	r.pin("pin", "meter", "maker", leaf)
	req := testRequestFromClient(t, certUser(), "", clientIDOf("meter"))
	req.TLS = &jwt.ClientTLS{Certs: pemsOf(leaf)}
	wrong := "wrong"
	password := &model.PresentedCredential{CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", Secret: &wrong}
	// Advance only the attempt-store clock so every wrong password reaches
	// its comparison, including attempts beyond the free allowance.
	now := time.Now()
	r.resp.creds = testChecker(t, credentialtest.NewStore(), credential.WithClock(func() time.Time { return now }))
	for _, path := range []struct {
		name string
		run  func() bool
	}{
		{"wrong password", func() bool {
			now = now.Add(time.Minute)
			_, err := r.resp.checkPassword(ctx, r.tenant, password)
			return err == model.ErrCredentialSecretMismatch
		}},
		{"HTTP poll", func() bool {
			a, err := api.AuthenticateCommandChannel(ctx, bearer, time.Now())
			return err == nil && a != nil && a.DeviceToken == "meter" && a.CommandChannel == model.CommandChannelHTTPPull
		}},
		{"pinned X.509", func() bool {
			signed, why := r.resp.authorize(req)
			return why == "" && signed != ""
		}},
	} {
		var samples [2][]time.Duration
		// Time batches because a single refusal can be shorter than a
		// Windows clock tick. Samples are per-operation batch averages.
		const batch, batches = 25, 40
		for i := -2; i < batches; i++ {
			for j := range 2 {
				mode := (i + j) & 1
				api.Replacement = nil
				if mode == 1 {
					api.Replacement = acceptingReplacementBoundary{}
				}
				start := time.Now()
				for range batch {
					if !path.run() {
						t.Fatalf("%s gave an unexpected answer in mode %d", path.name, mode)
					}
				}
				elapsed := time.Since(start) / batch
				if i >= 0 {
					samples[mode] = append(samples[mode], elapsed)
				}
			}
		}
		for mode, values := range samples {
			slices.Sort(values)
			t.Logf("%s replacement=%t batches=%dx%d median=%v p95=%v", path.name, mode == 1, len(values), batch, (values[batches/2-1]+values[batches/2])/2, values[batches*95/100-1])
		}
	}
}
