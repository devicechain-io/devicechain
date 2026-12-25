// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// pullFixture seeds a tenant with a default-channel type "plain" and an HTTP_PULL type "pulled",
// a device on each, and an access-token credential for the pulled one.
func pullFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api := newPartialUpdateApi(t, append(append([]any{}, deviceProfileTables...), &DeviceCredential{}, &DeviceReplacement{})...)
	ctx := partialUpdateCtx()
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "pulled", CommandChannel: strp("HTTP_PULL")})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "plain-dev", DeviceTypeToken: "plain"})
	require.NoError(t, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "pull-dev", DeviceTypeToken: "pulled"})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "cred-pull", DeviceToken: "pull-dev", CredentialType: string(CredentialAccessToken),
		CredentialId: "pull-access-token-0001", Enabled: true,
	})
	require.NoError(t, err)
	_, err = api.CreateDeviceCredential(ctx, &DeviceCredentialCreateRequest{
		Token: "cred-plain", DeviceToken: "plain-dev", CredentialType: string(CredentialAccessToken),
		CredentialId: "plain-access-token-0002", Enabled: true,
	})
	require.NoError(t, err)
	return api, ctx
}

func TestCommandChannelIsStoredAndDefaultsToNull(t *testing.T) {
	api, ctx := pullFixture(t)
	plain, err := api.DeviceTypesByToken(ctx, []string{"plain"})
	require.NoError(t, err)
	require.False(t, requireOne(t, "plain type", plain, err).CommandChannel.Valid,
		"a type that did not opt in must read NULL, which means today's behaviour")
	pulled, err := api.DeviceTypesByToken(ctx, []string{"pulled"})
	require.Equal(t, "HTTP_PULL", requireOne(t, "pulled type", pulled, err).CommandChannel.String)
}

func TestCommandChannelRefusesAnUnknownValueOnCreateAndUpdate(t *testing.T) {
	api, ctx := pullFixture(t)
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "bad", CommandChannel: strp("SMOKE_SIGNALS")})
	require.ErrorIs(t, err, ErrInvalidCommandChannel)
	_, err = api.UpdateDeviceType(ctx, "plain", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalStringOf("http_pull")})
	require.ErrorIs(t, err, ErrInvalidCommandChannel, "the value is case sensitive: an unrecognised channel must not read as the default")

	// Nothing was written by either refusal.
	got, err := api.DeviceTypesByToken(ctx, []string{"plain"})
	require.False(t, requireOne(t, "plain type", got, err).CommandChannel.Valid)
	missing, err := api.DeviceTypesByToken(ctx, []string{"bad"})
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestCommandChannelBlankMeansTheDefault(t *testing.T) {
	api, ctx := pullFixture(t)
	created, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "blank", CommandChannel: strp("  ")})
	require.NoError(t, err)
	require.False(t, created.CommandChannel.Valid)
}

// TestCommandChannelFollowsThePartialUpdateRules: omitted keeps, a value sets, null and blank clear.
func TestCommandChannelFollowsThePartialUpdateRules(t *testing.T) {
	api, ctx := pullFixture(t)
	read := func() string {
		got, err := api.DeviceTypesByToken(ctx, []string{"pulled"})
		return requireOne(t, "pulled type", got, err).CommandChannel.String
	}
	_, err := api.UpdateDeviceType(ctx, "pulled", &DeviceTypeUpdateRequest{Name: dcgraphql.OptionalStringOf("renamed")})
	require.NoError(t, err)
	require.Equal(t, "HTTP_PULL", read(), "a rename must not touch the channel")

	_, err = api.UpdateDeviceType(ctx, "pulled", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalStringOf("")})
	require.NoError(t, err)
	require.Equal(t, "", read(), "a blank value returns the type to the default")

	_, err = api.UpdateDeviceType(ctx, "pulled", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalStringOf("HTTP_PULL")})
	require.NoError(t, err)
	require.Equal(t, "HTTP_PULL", read())

	_, err = api.UpdateDeviceType(ctx, "pulled", &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalString{Set: true}})
	require.NoError(t, err)
	require.Equal(t, "", read(), "an explicit null clears")
}

func TestPullDevicesNamesOnlyEnabledDevicesOfPullTypes(t *testing.T) {
	api, ctx := pullFixture(t)
	got, err := api.PullDevices(ctx, []string{"plain-dev", "pull-dev", "ghost"})
	require.NoError(t, err)
	require.Equal(t, []string{"pull-dev"}, got)

	// A disabled device is absent: its commands are gated elsewhere, and a pull must not serve it.
	_, err = api.UpdateDevice(ctx, "pull-dev", &DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	got, err = api.PullDevices(ctx, []string{"pull-dev"})
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestPullDevicesRefusesAnOversizedQuestion(t *testing.T) {
	api, ctx := pullFixture(t)
	tokens := make([]string, maxPullDeviceTokens+1)
	for i := range tokens {
		tokens[i] = "d" + time.Duration(i).String()
	}
	_, err := api.PullDevices(ctx, tokens)
	require.ErrorIs(t, err, ErrTooManyPullDevices)
}

func TestAuthenticateCommandChannelProvesTheTokenAndNamesTheChannel(t *testing.T) {
	api, ctx := pullFixture(t)
	now := time.Now()

	access, err := api.AuthenticateCommandChannel(ctx, "pull-access-token-0001", now)
	require.NoError(t, err)
	require.NotNil(t, access)
	require.Equal(t, "pull-dev", access.DeviceToken)
	require.Equal(t, "pulled", access.DeviceTypeToken)
	require.Equal(t, "HTTP_PULL", access.CommandChannel)

	// A device whose type has not opted in still authenticates; the caller refuses it by channel.
	plain, err := api.AuthenticateCommandChannel(ctx, "plain-access-token-0002", now)
	require.NoError(t, err)
	require.NotNil(t, plain)
	require.Equal(t, "plain-dev", plain.DeviceToken)
	require.Empty(t, plain.CommandChannel)
}

func TestAuthenticateCommandChannelAnswersNilForEveryWayToFail(t *testing.T) {
	api, ctx := pullFixture(t)
	now := time.Now()

	for name, token := range map[string]string{"unknown": "no-such-token", "empty": "", "the digest-shaped guess": "dctk1$00000000$AAAA"} {
		access, err := api.AuthenticateCommandChannel(ctx, token, now)
		require.NoError(t, err, name)
		require.Nil(t, access, name)
	}

	// Revoked (credential disabled): the very next request is refused.
	_, err := api.UpdateDeviceCredential(ctx, "cred-pull", &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	access, err := api.AuthenticateCommandChannel(ctx, "pull-access-token-0001", now)
	require.NoError(t, err)
	require.Nil(t, access, "a revoked token must stop receiving commands on the next request")
}

func TestAuthenticateCommandChannelRefusesADisabledDevice(t *testing.T) {
	api, ctx := pullFixture(t)
	_, err := api.UpdateDevice(ctx, "pull-dev", &DeviceUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
	require.NoError(t, err)
	access, err := api.AuthenticateCommandChannel(ctx, "pull-access-token-0001", time.Now())
	require.NoError(t, err)
	require.Nil(t, access, "a disabled device is cut off from the platform, commands included")
}

func TestAuthenticateCommandChannelIsTenantScoped(t *testing.T) {
	api, _ := pullFixture(t)
	other := core.WithTenant(context.Background(), "other")
	access, err := api.AuthenticateCommandChannel(other, "pull-access-token-0001", time.Now())
	require.NoError(t, err)
	require.Nil(t, access, "a token must not authenticate in another tenant")
}

func TestCommandRoutesCannotReopenAfterActivation(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &ControlClaimHead{}, &rdb.PurgedTenant{}, &holdIntent{}))
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	forceClaimsWriter(t, "acme")
	mode := func(want control.Mode) {
		t.Helper()
		got, err := api.DownlinkMode(ctx)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	require.NoError(t, api.CheckMQTT5Session(ctx))
	mode(control.ModeShadow)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	require.NoError(t, ownerStep(api, ctx, controljournal.ReceiptStaged, op))
	_, err = api.DownlinkMode(ctx)
	require.ErrorIs(t, err, errControlDeferred, "a staged tenant has no mode to act on")
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	mode(control.ModeEnforce)
	// A pod that cannot enforce answers from the same rows.
	attributeClaimsEnabled = false
	mode(control.ModeEnforce)
	attributeClaimsEnabled = true
	require.ErrorIs(t, api.CheckMQTT5Session(ctx), errControlDeferred)
	create := &DeviceTypeCreateRequest{Token: "poll", CommandChannel: strp(CommandChannelHTTPPull)}
	change := &DeviceTypeUpdateRequest{CommandChannel: dcgraphql.OptionalStringOf(CommandChannelHTTPPull)}
	_, err = api.CreateDeviceType(ctx, create)
	require.ErrorIs(t, err, errControlDeferred)
	_, err = api.UpdateDeviceType(ctx, "plain", change)
	require.ErrorIs(t, err, errControlDeferred)
	rows, err := api.DeviceTypesByToken(ctx, []string{"plain", "poll"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.False(t, rows[0].CommandChannel.Valid)
	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	mode(control.ModeShadow)
	require.NoError(t, api.CheckMQTT5Session(ctx))
	_, err = api.CreateDeviceType(ctx, create)
	require.NoError(t, err)
	_, err = api.UpdateDeviceType(ctx, "plain", change)
	require.NoError(t, err)
}

// A delivery hold stops new MQTT5 downlinks as it stops configuration
// deliveries. A build that cannot enforce never writes a hold and does not read
// one, so it still answers the stored mode.
func TestMQTT5DownlinksStopUnderADeliveryHold(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &ControlClaimHead{}, &rdb.PurgedTenant{}, &holdIntent{}))
	forceClaimsWriter(t, "acme")
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	got, err := api.DownlinkMode(ctx)
	require.NoError(t, err)
	require.Equal(t, control.ModeEnforce, got)
	require.NoError(t, db.Create(&controljournal.DeliveryHold{RecoveryKey: controljournal.RecoveryKey{
		TenantId: "acme", Incarnation: 1, Epoch: 17, BindingHash: make([]byte, 32)}}).Error)
	_, err = api.DownlinkMode(ctx)
	require.ErrorIs(t, err, errControlDeferred, "a held tenant must not start a downlink")
	attributeClaimsEnabled = false
	got, err = api.DownlinkMode(ctx)
	attributeClaimsEnabled = true
	require.NoError(t, err)
	require.Equal(t, control.ModeEnforce, got)
}

// A released SHADOW return does not lift a delivery hold: only a delivery
// operation that attests both stores' completed return does. Between the two
// the store holds a SHADOW release and the hold together, written here directly.
// The MQTT5 listener asks again once its cached answer expires (its lease test
// covers that), and the answer it gets in this window must still refuse.
func TestMQTT5DownlinksStayHeldAfterAShadowReturn(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &ControlClaimHead{}, &rdb.PurgedTenant{}, &holdIntent{}))
	forceClaimsWriter(t, "acme")
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	require.NoError(t, db.Create(&controljournal.DeliveryHold{RecoveryKey: controljournal.RecoveryKey{
		TenantId: "acme", Incarnation: 1, Epoch: 17, BindingHash: make([]byte, 32)}}).Error)
	var p controlProjection
	require.NoError(t, db.Where("tenant_id = ?", "acme").Take(&p).Error)
	require.Equal(t, control.ModeShadow, p.Effective, "the SHADOW return was released")
	_, err := api.DownlinkMode(ctx)
	require.ErrorIs(t, err, errControlDeferred, "a SHADOW release alone must not lift the hold")
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&controljournal.DeliveryHold{}).Error)
	got, err := api.DownlinkMode(ctx)
	require.NoError(t, err, "control: the same tenant without the hold")
	require.Equal(t, control.ModeShadow, got)
}
