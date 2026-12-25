// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

// Exercise the ordinary uncached entry points through the same decorator as
// the callout. Only a session grant reads the report address. HTTP reads
// the type, and a regular certificate pin reads retirement and its anchor.
func TestCredentialUnitConnect(t *testing.T) {
	f := newProvFixture(t)
	api, ctx := f.api, f.ctx
	ca, _ := f.x509Setup()
	leaf := ca.leaf(t, "SN-001")
	pin := x509trust.Fingerprint(leaf.cert)
	cert, err := api.CreateDeviceCredential(ctx, x509Create("pin", "dev", leaf.pem(), "maker"))
	require.NoError(t, err)
	const bearer = "unit-credential-0123456789abcdefghij"
	token := seedCredential(t, api, ctx, "dev", "token", bearer, true, nil)
	secret := "s3cret-0123456789"
	password, err := api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "basic", DeviceToken: "dev", CredentialType: string(CredentialMqttBasic),
		CredentialId: "user", CredentialValue: &secret, Enabled: true})
	require.NoError(t, err)
	cached := NewCachedApi(api, &Caches{})
	db := api.RDB.DB(ctx)
	stmts := countQueries(t, api)
	now := time.Now()
	check := func(t *testing.T, allow bool, report uint, broken bool) {
		t.Helper()
		for _, path := range []struct {
			name             string
			checkAt, granted int
			id               uint
			resolve          func() (*Device, error)
		}{
			{"password", 2, 3, password.ID, func() (*Device, error) {
				d, digest, err := cached.ResolveDeviceCredential(ctx, basic("user", secret), now)
				if err == nil {
					require.True(t, verifies(digest, secret))
					if err := cached.CheckConnectUnit(ctx, d); err != nil {
						return nil, err
					}
				}
				return d, err
			}},
			{"bearer", 2, 3, token.ID, func() (*Device, error) {
				return cached.AuthenticateDeviceConnect(ctx, accessToken(bearer), now)
			}},
			{"certificate", 3, 5, cert.ID, func() (*Device, error) {
				found, err := cached.ResolveX509Connect(ctx, pin, now)
				if err != nil {
					require.Nil(t, found)
					return nil, err
				}
				return found.Device, nil
			}},
		} {
			stmts.reset()
			d, err := path.resolve()
			if allow {
				require.NoError(t, err, path.name)
				require.Equal(t, path.id, d.ConnectCredentialID)
				require.Equal(t, token.DeviceId, d.ID)
				require.Equal(t, report, cached.ConnectReplacement(ctx, d), path.name)
				require.Len(t, stmts.taken(), path.granted, path.name)
			} else {
				require.Nil(t, d, path.name)
				if broken {
					require.Error(t, err)
					require.False(t, IsCredentialRefusal(err))
				} else if path.id == cert.ID {
					require.ErrorIs(t, err, ErrCredentialRevoked)
				} else {
					require.ErrorIs(t, err, ErrCredentialNotResolved)
				}
				require.Len(t, stmts.taken(), path.checkAt, path.name)
			}
			reads := strings.Join(stmts.taken()[:path.checkAt], " ")
			require.Equal(t, 1, strings.Count(reads, "MAX("), path.name)
			for _, column := range []string{"replacement_generation", "prior_unit", "unit_replacements", "device_replacements"} {
				require.Contains(t, reads, column, path.name)
			}
		}
		stmts.reset()
		access, err := cached.AuthenticateCommandChannel(ctx, bearer, now)
		if broken {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.NotContains(t, strings.Join(stmts.taken(), " "), "CASE WHEN")
		if allow {
			require.NotNil(t, access)
			require.Equal(t, "dev", access.DeviceToken)
			require.Len(t, stmts.taken(), 3)
		} else {
			require.Nil(t, access)
			require.Len(t, stmts.taken(), 2)
		}
	}

	// Production has no boundary. Supply one explicitly to exercise admission.
	require.Nil(t, api.Replacement)
	_, err = api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: "dev"}, "operator", now)
	require.ErrorIs(t, err, unitswap.ErrUnavailable)
	api.Replacement = testBoundary{}
	set := func(generation any, prior bool) {
		t.Helper()
		result := db.Exec("UPDATE device_credentials SET replacement_generation = ?, prior_unit = ? WHERE tenant_id = ? AND device_id = ?",
			generation, prior, token.TenantId, token.DeviceId)
		require.NoError(t, result.Error)
		require.EqualValues(t, 3, result.RowsAffected)
	}
	check(t, true, 0, false)
	set(nil, false)
	check(t, true, 0, false)
	before, err := cached.AuthenticateDeviceConnect(ctx, accessToken(bearer), now)
	require.NoError(t, err)

	// Seed history independently of the writer and its disabled-credential
	// filter. Until the CURRENT row is qualified, old operator policy applies.
	history := DeviceReplacement{ID: 2, DeviceId: token.DeviceId, OccurredTime: now, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(&history).Error)
	check(t, true, history.ID, false)
	set(nil, true)
	check(t, true, 0, false)
	// An operation for another owner, or an earlier generation on this
	// owner, cannot qualify the current row.
	require.NoError(t, db.Create(&UnitReplacement{Operation: "other", DeviceID: token.DeviceId + 1, Generation: &history.ID}).Error)
	first := uint(1)
	require.NoError(t, db.Create(&UnitReplacement{Operation: "earlier", DeviceID: token.DeviceId, Generation: &first}).Error)
	check(t, true, 0, false)
	op := UnitReplacement{Operation: "swap", DeviceID: token.DeviceId, Expected: 1, Generation: &history.ID}
	require.NoError(t, db.Create(&op).Error)
	require.Zero(t, cached.ConnectReplacement(ctx, before), "an earlier lookup must not acquire the next unit's address")
	for _, tc := range []struct {
		name       string
		generation any
		prior      bool
	}{
		{"unclassified", nil, false},
		{"original", uint(0), false},
		{"wrong", history.ID + 1, false},
		{"prior with matching stamp", history.ID, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set(tc.generation, tc.prior)
			check(t, false, 0, false)
		})
	}
	set(history.ID, false)
	check(t, true, history.ID, false)
	require.NoError(t, db.Migrator().DropTable(&UnitReplacement{}))
	check(t, false, 0, true)
}

func TestCredentialUnitMove(t *testing.T) {
	api, ctx := replacementTestApi(t)
	src := seedReplacementDevice(t, api, ctx, "src")
	dst := seedReplacementDevice(t, api, ctx, "dst")
	result, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: dst.Token}, "operator", time.Now())
	require.NoError(t, err)
	checkCredentialUnitMoves(t, api, ctx, src, dst, result.Replacement.ID)

	// Recreate an unreconciled historical journal. Moving a legacy credential
	// remains possible and cannot manufacture a generation.
	require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", dst.ID).Delete(&UnitReplacement{}).Error)
	api.Replacement = nil
	stmts := countQueries(t, api)
	moved, err := api.UpdateDeviceCredential(ctx, "legacy", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(dst.Token)})
	require.NoError(t, err)
	reads := strings.Join(stmts.taken(), "\n")
	require.Equal(t, 2, strings.Count(reads, "FROM `unit_replacements`"), "existing owner admission only")
	require.NotContains(t, reads, "advisory")
	require.Equal(t, dst.ID, moved.DeviceId)
	require.Nil(t, moved.ReplacementGeneration)
}

func checkCredentialUnitMoves(t *testing.T, api *Api, ctx context.Context, src, dst *Device, generation uint) {
	t.Helper()
	db := api.RDB.DB(ctx)
	evict, kick := &captureEvictor{}, &recordingKicker{}
	api.CacheEvictor, api.SessionKicker = evict, kick
	move := &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(dst.Token)}
	for _, test := range []struct {
		name           string
		enabled, prior bool
	}{
		{"legacy", true, false}, {"disabled", false, false},
		{"prior", true, true}, {"prior-disabled", false, true},
	} {
		cred := seedCredential(t, api, ctx, src.Token, test.name, "move-credential-0123456789-"+test.name, test.enabled, nil)
		var stamp *uint
		if test.prior {
			stamp = new(uint)
		}
		// prior_unit is trigger-owned, so ordinary GORM updates omit it.
		table, err := journalTable(db, &DeviceCredential{})
		require.NoError(t, err)
		require.NoError(t, db.Exec("UPDATE "+db.Statement.Quote(table)+" SET prior_unit = ?, replacement_generation = ? WHERE tenant_id = ? AND id = ?",
			test.prior, stamp, cred.TenantId, cred.ID).Error)
		got, err := api.UpdateDeviceCredential(ctx, cred.Token, move)
		require.ErrorIs(t, err, unitswap.ErrBlocked, test.name)
		require.Nil(t, got)
		var after DeviceCredential
		require.NoError(t, db.Take(&after, cred.ID).Error)
		require.Equal(t, src.ID, after.DeviceId)
		require.Equal(t, stamp, after.ReplacementGeneration)
		require.Equal(t, test.prior, after.PriorUnit)
		require.Equal(t, test.enabled, after.Enabled)
		require.Empty(t, evict.credentialEvicts)
		require.Empty(t, kick.calls)
	}
	// Explicit zero is classified. A permitted move stamps the admitted
	// destination and invalidates both owners.
	ok := seedCredential(t, api, ctx, src.Token, "current", "current-move-credential-0123456789", true, nil)
	moved, err := api.UpdateDeviceCredential(ctx, ok.Token, move)
	require.NoError(t, err)
	require.Equal(t, dst.ID, moved.DeviceId)
	require.Equal(t, &generation, moved.ReplacementGeneration)
	require.Len(t, evict.credentialEvicts, 1)
	require.Len(t, kick.calls, 1)
}
