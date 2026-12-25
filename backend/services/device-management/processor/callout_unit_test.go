// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Record the actual parameterized statements, including JIT writes, the
// tenant fence and the report read. No timing or generated IDs in the golden.
//
// To refresh testdata/connect_main.json after an intended change to one of
// these statements, record it from a clean checkout of main (never from the
// branch under review, which would only record its own drift), from
// backend/services/device-management:
//
//	DC_RECORD_CONNECT_SQL=1 go test -count=1 -run '^TestConnectReplacementOffSQL$' ./processor
//
// The recording run always fails, so it cannot pass for a check. Copy the file
// to the branch and review its diff statement by statement: every changed line
// is a change to what a connect reads or writes with replacement off.
func TestConnectReplacementOffSQL(t *testing.T) {
	r := newJitRig(t, jitRigOpts{})
	api, ctx := r.api, r.ctx
	db := api.RDB.DB(ctx)
	require.Nil(t, api.Replacement)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&rdb.PurgedTenant{}, &model.GeoFenceSetVersion{}))
	r.resp.tenantFenced = func(ctx context.Context, tenant string) error {
		return rdb.CheckTenantFence(ctx, api.RDB.Database, tenant)
	}
	api.DeviceCredentialChecker = r.resp.creds
	r.device("gateway")
	r.device("child")
	_, err := api.AssignDeviceGateway(ctx, "child", "gateway")
	require.NoError(t, err)
	const bearer = "bearer-0123456789abcdefghijklmnop"
	secret := "secret-123456789abcdef"
	_, err = api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{DeviceToken: "gateway", Token: "gw-basic", CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", CredentialValue: &secret, Enabled: true})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{DeviceToken: "child", Token: "child-token", CredentialType: string(model.CredentialAccessToken), CredentialId: bearer, Enabled: true})
	require.NoError(t, err)
	leaf := r.ca.simDevice(t, "SN-ordinary", time.Hour)
	// The pinned case also runs independently of the JIT subtest.
	pinned := r.ca.simDevice(t, "SN-pinned", time.Hour)
	r.pin("known", "child", "maker", pinned)
	require.NoError(t, db.Migrator().DropTable(&model.UnitReplacement{}))
	var statements []string
	record := func(tx *gorm.DB) {
		if tx.DryRun {
			return
		}
		statements = append(statements, tx.Statement.SQL.String())
	}
	callbacks := db.Callback()
	require.NoError(t, callbacks.Query().After("gorm:query").Register("test:query", record))
	require.NoError(t, callbacks.Row().After("gorm:row").Register("test:row", record))
	require.NoError(t, callbacks.Raw().After("gorm:raw").Register("test:raw", record))
	require.NoError(t, callbacks.Create().After("gorm:create").Register("test:create", record))
	require.NoError(t, callbacks.Update().After("gorm:update").Register("test:update", record))
	require.NoError(t, callbacks.Delete().After("gorm:delete").Register("test:delete", record))
	// Captured on origin/main fb884508f, with unit_replacements dropped.
	raw, err := os.ReadFile("testdata/connect_main.json")
	require.NoError(t, err)
	var golden map[string][]string
	require.NoError(t, json.Unmarshal(raw, &golden))
	recording := os.Getenv("DC_RECORD_CONNECT_SQL") != ""
	check := func(name string, run func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			statements = nil
			run(t)
			if recording {
				golden[name] = statements
				return
			}
			require.Equal(t, golden[name], statements)
		})
	}
	grant := func(t *testing.T, token, user, pass string) {
		signed, why := r.resp.authorize(testRequestFromClient(t, r.tenant+":"+user, pass, clientIDOf(token)))
		require.Empty(t, why)
		claims, err := jwt.DecodeUserClaims(signed)
		require.NoError(t, err)
		want, err := natsauth.DevicePermissions("inst-1", r.tenant, token)
		require.NoError(t, err)
		require.Equal(t, want, claims.Permissions)
	}
	check("password-gateway", func(t *testing.T) { grant(t, "gateway", "login", secret) })
	check("bearer-child", func(t *testing.T) { grant(t, "child", bearer, "") })
	t.Run("delegation", func(t *testing.T) {
		resolver := EventResolver{Api: api}
		child, _, err := resolver.resolveGatewayChild(ctx, &esmodel.UnresolvedEvent{Gateway: "gateway", Device: "child"})
		require.NoError(t, err)
		require.Equal(t, "child", child.Token)
		_, _, err = resolver.resolveGatewayChild(ctx, &esmodel.UnresolvedEvent{Gateway: "child", Device: "gateway"})
		require.ErrorIs(t, err, ErrNotGatewayChild)
	})
	check("poll", func(t *testing.T) {
		access, err := api.AuthenticateCommandChannel(ctx, bearer, time.Now())
		require.NoError(t, err)
		require.NotNil(t, access)
		require.Equal(t, "child", access.DeviceToken)
	})
	check("decoder", func(t *testing.T) {
		answer, err := model.DeviceDecoder(ctx, api, "gateway", &model.PresentedCredential{CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", Secret: &secret})
		require.NoError(t, err)
		require.NotNil(t, answer)
	})
	certificate := func(t *testing.T, result, client string, cert *testCert) {
		before := r.count(result)
		signed, why := r.authorize(client, cert)
		require.Empty(t, why)
		require.NotEmpty(t, signed)
		require.Equal(t, before+1, r.count(result))
	}
	check("first-connect", func(t *testing.T) { certificate(t, x509ResultJitCreated, r.clientID("SN-ordinary"), leaf) })
	check("pinned", func(t *testing.T) { certificate(t, x509ResultOK, clientIDOf("child"), pinned) })
	if recording {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		require.NoError(t, enc.Encode(golden))
		require.NoError(t, os.WriteFile("testdata/connect_main.json", out.Bytes(), 0o644))
		t.Fatal("recorded testdata/connect_main.json: review its diff, then run again without DC_RECORD_CONNECT_SQL")
	}
}

func TestPasswordUnitCheckAfterMatch(t *testing.T) {
	r := newX509Fixture(t)
	r.device("dev")
	api, ctx := r.api, r.ctx
	api.Replacement = acceptingReplacementBoundary{}
	api.DeviceCredentialChecker = r.resp.creds
	secret := "password-0123456789"
	c, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{DeviceToken: "dev", Token: "basic", CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", CredentialValue: &secret, Enabled: true})
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	history := model.DeviceReplacement{DeviceId: c.DeviceId, OccurredTime: time.Now(), RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(&history).Error)
	require.NoError(t, db.Create(&model.UnitReplacement{DeviceID: c.DeviceId, Operation: "op", Generation: &history.ID}).Error)
	var reads []string
	record := func(tx *gorm.DB) {
		if !tx.DryRun {
			reads = append(reads, tx.Statement.SQL.String())
		}
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:password", record))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("test:report", record))
	for _, path := range []string{"mqtt", "decoder"} {
		t.Run(path, func(t *testing.T) {
			for _, pass := range []string{"wrong", secret} {
				reads = nil
				p := &model.PresentedCredential{CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", Secret: &pass}
				if path == "mqtt" {
					d, err := r.resp.checkPassword(ctx, r.tenant, p)
					require.Nil(t, d)
					if pass == secret {
						require.ErrorIs(t, err, model.ErrCredentialNotResolved)
					} else {
						require.ErrorIs(t, err, model.ErrCredentialSecretMismatch)
					}
				} else {
					answer, err := model.DeviceDecoder(ctx, api, "dev", p)
					require.NoError(t, err)
					require.Nil(t, answer)
				}
				require.NotEmpty(t, reads)
				require.NotContains(t, reads[0], "replacements")
				if pass == secret {
					require.Len(t, reads, 2)
					require.Contains(t, reads[1], "unit_replacements")
				} else {
					require.Len(t, reads, 1)
				}
			}
		})
	}
}

// Move or withdraw the credential after lookup. The off path keeps its
// legacy grant and the installed boundary refuses the stale credential.
func TestReportAddressAtSigning(t *testing.T) {
	for _, change := range []string{"move", "delete"} {
		t.Run(change, func(t *testing.T) {
			r := newX509Fixture(t)
			r.device("from")
			r.device("to")
			api, ctx := r.api, r.ctx
			db := api.RDB.DB(ctx)
			// A read by credential ID alone would now grant the new owner's address.
			var target model.Device
			require.NoError(t, db.Where("token = ?", "to").Take(&target).Error)
			require.NoError(t, db.Create(&model.DeviceReplacement{DeviceId: target.ID, OccurredTime: time.Now(), RetiredCredentialTokens: []byte("[]")}).Error)
			const bearer = "report-token-0123456789abcdefghij"
			for _, mode := range []string{"off", "on"} {
				t.Run(mode, func(t *testing.T) {
					if mode == "on" {
						api.Replacement = acceptingReplacementBoundary{}
					}
					cred, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
						DeviceToken: "from", Token: "cred-" + mode, CredentialType: string(model.CredentialAccessToken), CredentialId: bearer + mode, Enabled: true})
					require.NoError(t, err)
					history := model.DeviceReplacement{DeviceId: cred.DeviceId, OccurredTime: time.Now(), RetiredCredentialTokens: []byte("[]")}
					require.NoError(t, db.Create(&history).Error)
					req := testRequestFromClient(t, r.tenant+":"+bearer+mode, "", clientIDOf("from"))
					check := func(report uint) {
						t.Helper()
						signed, why := r.resp.authorize(req)
						require.Empty(t, why)
						claims, err := jwt.DecodeUserClaims(signed)
						require.NoError(t, err)
						want, err := natsauth.DevicePermissions("inst-1", r.tenant, "from", natsauth.WithReplacement(report))
						require.NoError(t, err)
						require.Equal(t, want, claims.Permissions)
					}
					r.resp.tenantFenced = noFence
					check(history.ID)
					r.resp.tenantFenced = func(ctx context.Context, _ string) error {
						if change == "move" {
							_, err := api.UpdateDeviceCredential(ctx, cred.Token, &model.DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("to")})
							return err
						}
						_, err := api.DeleteDeviceCredential(ctx, cred.Token)
						return err
					}
					if mode == "on" {
						signed, why := r.resp.authorize(req)
						require.Empty(t, signed)
						require.Equal(t, genericAuthFailure, why)
					} else {
						check(0)
					}
				})
			}
		})
	}
}

type unavailableReplacementDrain struct {
	acceptingReplacementBoundary
	requester *messaging.SessionKickRequester
}

func (f *unavailableReplacementDrain) Drain(ctx context.Context, binding unitswap.Binding, _ string, _ control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	return nil, f.requester.KickDeviceSessions(ctx, binding.Tenant, messaging.SessionKickDeviceReplaced, []string{"dev"})
}

func TestPreparedReplacementRefusesMQTTConnectsAcrossRestart(t *testing.T) {
	drain := &unavailableReplacementDrain{}
	r := newX509FixtureWith(t, fixtureOpts{configure: func(_ *testing.T, _ *CalloutResponder, api *model.Api) {
		api.Replacement = drain
	}})
	api, ctx := r.api, r.ctx
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&model.DeviceClaim{}))
	// Lose the drain requester's connection while the broker still serves CONNECTs.
	nc, err := nats.Connect(r.srv.ClientURL(), nats.UserInfo(natsauth.ServiceUser, r.creds.ServicePassword))
	require.NoError(t, err)
	nc.Close()
	drain.requester = messaging.NewSessionKickRequester(nc, "inst-1")
	r.device("dev")
	const bearer = "incoming-fixture-old-0123456789"
	secret := "fixture-password-0123456789"
	old, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
		DeviceToken: "dev", Token: "bearer", CredentialType: string(model.CredentialAccessToken), CredentialId: bearer, Enabled: true,
	})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
		DeviceToken: "dev", Token: "password", CredentialType: string(model.CredentialMqttBasic), CredentialId: "login", CredentialValue: &secret, Enabled: true,
	})
	require.NoError(t, err)
	ca := simCA(t, "Maker Root")
	r.anchor("maker", ca)
	leaf := ca.simDevice(t, "SN-dev", time.Hour)
	r.pin("pin", "dev", "maker", leaf)
	id := clientIDOf("dev")
	connect := func(user, password string, certs ...tls.Certificate) error {
		c, err := r.connect(id, user, password, certs...)
		if err == nil {
			c.Disconnect(50)
		}
		return err
	}
	oldConnects := func(want error) {
		t.Helper()
		require.ErrorIs(t, connect(r.tenant+":"+bearer, ""), want, "bearer")
		require.ErrorIs(t, connect(r.tenant+":login", secret), want, "password")
		require.ErrorIs(t, connect(certUser(), "", *presenting(leaf)), want, "certificate")
	}
	oldConnects(nil)
	request := &model.DeviceReplaceRequest{DeviceToken: "dev"}
	result, err := api.ReplaceDevice(ctx, request, "tech", time.Now())
	require.ErrorIs(t, err, messaging.ErrSessionKickUnavailable)
	require.Nil(t, result)
	// This broker closes a refused CONNECT before sending CONNACK.
	oldConnects(io.EOF)

	var op model.UnitReplacement
	require.NoError(t, db.Where("device_id = ?", old.DeviceId).Take(&op).Error)
	require.Nil(t, op.Generation)
	require.NoError(t, r.resp.Stop())
	restarted := model.NewApi(api.RDB)
	restarted.Replacement = acceptingReplacementBoundary{}
	restarted.DeviceSecretKey, restarted.SessionKicker = api.DeviceSecretKey, api.SessionKicker
	resp := mustResponder(t, r.resp.conn, restarted, testChecker(t, credentialtest.NewStore()), r.creds.IssuerSeed, nil)
	require.NoError(t, resp.Start())
	t.Cleanup(func() { _ = resp.Stop() })
	oldConnects(io.EOF)
	require.NotNil(t, op.TenantEpoch)
	binding := unitswap.Binding{Tenant: r.tenant, Incarnation: rdb.TenantIncarnation{Known: true, Epoch: *op.TenantEpoch},
		DeviceID: op.DeviceID, Operation: op.Operation, Expected: op.Expected, Next: op.NextGeneration}
	result, err = restarted.ResumeReplacement(ctx, request, "tech", time.Now(), binding)
	require.NoError(t, err)
	require.NoError(t, db.Where("operation = ?", binding.Operation).Take(&op).Error)
	require.Equal(t, &result.Replacement.ID, op.Generation)
	oldConnects(io.EOF)
	require.NoError(t, db.Model(&model.DeviceCredential{}).Where("id = ?", old.ID).UpdateColumn("enabled", true).Error)
	require.ErrorIs(t, connect(r.tenant+":"+bearer, ""), io.EOF)
	require.NoError(t, connect(r.tenant+":"+result.NewCredential.IssuedCredentialId, ""))
}
