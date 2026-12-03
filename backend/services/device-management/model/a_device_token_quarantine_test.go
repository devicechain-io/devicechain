// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type quarantineTestBroker struct {
	strict, drained bool
	window          time.Duration
}

func (b *quarantineTestBroker) StrictMQTT() bool { return b.strict }
func (*quarantineTestBroker) CaptureBarrier(context.Context) (TokenDrainBarrier, error) {
	return TokenDrainBarrier{Sequence: 27, Epoch: time.Unix(12, 0)}, nil
}
func (b *quarantineTestBroker) BarrierDrained(_ context.Context, _, _ string, barrier TokenDrainBarrier) (bool, error) {
	return b.drained && barrier.Sequence == 27 && barrier.Epoch.Equal(time.Unix(12, 0)), nil
}
func (b *quarantineTestBroker) DownstreamWindow(context.Context, string) (time.Duration, error) {
	return b.window, nil
}

func quarantineTestSetup(t *testing.T, f *provFixture, strict bool) (*quarantineTestBroker, *time.Time) {
	t.Helper()
	f.api.RDB.Database = f.api.RDB.Database.Session(&gorm.Session{Logger: logger.Discard})
	require.NoError(t, f.api.RDB.DB(core.WithSystemContext(context.Background())).AutoMigrate(
		&DeviceTokenTombstone{}, &IntegrationUnregisteredDevice{},
		&EntityRelationship{}, &PendingOwnershipFact{}, &PendingEntityDeletion{}, &PendingAlarmEvent{},
		&EntityAttribute{}, &AttributeGeneration{}, &Alarm{}, &EntityGroupMembership{},
		&DeviceReplacement{}, &DeviceConfigurationRevision{}, &DeviceConfigurationReport{}, &DeviceConfigurationState{},
	))
	broker := &quarantineTestBroker{strict: strict, window: time.Hour}
	now := time.Now().UTC().Truncate(time.Second)
	f.api.TokenQuarantine = broker
	f.api.ownershipNow = func() time.Time { return now }
	return broker, &now
}

func quarantineTestDelete(t *testing.T, f *provFixture, token string) {
	t.Helper()
	deleted, err := f.api.DeleteDevice(f.ctx, token)
	require.NoError(t, err)
	require.True(t, deleted)
}

func TestDeletedDeviceTokenQuarantine(t *testing.T) {
	for _, path := range []string{"create", "bulk", "import", "gateway", "provision", "certificate"} {
		t.Run(path, func(t *testing.T) {
			const external = "serial-1"
			if path == "certificate" {
				jit := newJitFixture(t, ProvisionAllowNew)
				broker, now := quarantineTestSetup(t, jit.provFixture, false)
				registration := jit.registration(jit.ca.leaf(t, external))
				first, err := jit.register509("pp-x", registration)
				require.NoError(t, err)
				quarantineTestDelete(t, jit.provFixture, first.DeviceToken)
				_, err = jit.register509("pp-x", registration)
				var refusal *ProvisioningRefusal
				require.ErrorAs(t, err, &refusal, "JIT re-registered a deleted token")
				require.Equal(t, TokenQuarantinedCode, refusal.Code)
				*now = now.Add(broker.window)
				_, err = jit.register509("pp-x", registration)
				require.NoError(t, err)
				return
			}
			f := newProvFixture(t)
			broker, now := quarantineTestSetup(t, f, false)
			request := &DeviceCreateRequest{Token: "device-1", DeviceTypeToken: "dt-a"}
			if path == "provision" {
				f.profile("pp-1", ProvisionAllowNew)
				request.Token = ProvisionedDeviceToken(external)
				request.ExternalId = new(string)
				*request.ExternalId = external
			}
			_, err := f.api.CreateDevice(f.ctx, request)
			require.NoError(t, err)
			quarantineTestDelete(t, f, request.Token)
			if path == "import" {
				rows := []*DeviceImportRow{{Token: request.Token, DeviceTypeToken: request.DeviceTypeToken}}
				for _, dryRun := range []bool{true, false} {
					result, err := f.api.ImportDevices(f.ctx, rows, DeviceImportModeNone, dryRun)
					require.NoError(t, err)
					require.Equal(t, int32(0), result.Created)
					require.Equal(t, int32(1), result.Refused)
					require.NotNil(t, result.Rows[0].Code)
					require.Equal(t, TokenQuarantinedCode, *result.Rows[0].Code)
				}
				*now = now.Add(broker.window)
				result, err := f.api.ImportDevices(f.ctx, rows, DeviceImportModeNone, false)
				require.NoError(t, err)
				require.Equal(t, int32(1), result.Created)
				return
			}
			if path == "gateway" {
				gateway := f.device("gateway", "gateway-serial", "dt-a", "")
				request.GatewayToken = &gateway.Token
			}
			create := func() error {
				switch path {
				case "bulk":
					_, err := f.api.CreateDevicesFromTemplate(f.ctx, &DeviceBulkCreateRequest{
						Count: 1, TokenTemplate: "device-{n}", DeviceTypeToken: "dt-a",
					})
					return err
				case "provision":
					_, err := f.register("pp-1", external, material(805))
					return err
				default:
					_, err := f.api.CreateDevice(f.ctx, request)
					return err
				}
			}
			err = create()
			if path == "provision" {
				var refusal *ProvisioningRefusal
				require.ErrorAs(t, err, &refusal)
				require.Equal(t, TokenQuarantinedCode, refusal.Code)
			} else {
				var refusal *TokenQuarantinedError
				require.ErrorAs(t, err, &refusal)
				require.True(t, refusal.AvailableAt.Equal(now.Add(broker.window)))
			}
			*now = now.Add(broker.window)
			require.NoError(t, create())
		})
	}
}

func operatorWithDeviceAuthority(ctx context.Context, authority auth.Authority) context.Context {
	return auth.WithClaims(ctx, &auth.Claims{
		Username: "operator", TokenType: auth.TokenTypeAccess, Authorities: []string{string(authority)},
	})
}

func TestDeviceTokenOverrideRequiresAuthorityAndCommitsAudit(t *testing.T) {
	f := newProvFixture(t)
	quarantineTestSetup(t, f, false)
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	request := &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"}
	_, err := f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceRead), request)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), request)
	require.NoError(t, err)
	var audit rdb.AuditEvent
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("operation = ?", "device.token-quarantine-override").Take(&audit).Error)
	require.Equal(t, "operator", audit.Actor)
	require.Equal(t, request.Token, audit.EntityLabel)
}

func TestDeviceTokenBarrierAndPruning(t *testing.T) {
	f := newProvFixture(t)
	broker, now := quarantineTestSetup(t, f, true)
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	*now = now.Add(2 * broker.window)
	request := &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"}
	_, err := f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), request)
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.True(t, refusal.Draining)
	require.NotContains(t, refusal.Extensions(), "availableAt")
	require.ErrorContains(t, err, "waiting for queued messages to drain")
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	broker.drained = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	_, err = f.api.CreateDevice(f.ctx, request)
	require.ErrorAs(t, err, &refusal)
	require.False(t, refusal.Draining)
	require.True(t, refusal.AvailableAt.Equal(now.Add(broker.window)))
	*now = now.Add(broker.window)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	var tombstones int64
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&DeviceTokenTombstone{}).Count(&tombstones).Error)
	require.Zero(t, tombstones)
	_, err = f.api.CreateDevice(f.ctx, request)
	require.NoError(t, err)
}

func TestDeviceTokenQuarantineTenantIsolation(t *testing.T) {
	f := newProvFixture(t)
	quarantineTestSetup(t, f, false)
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	other := core.WithTenant(context.Background(), "other")
	_, err := f.api.CreateDeviceType(other, &DeviceTypeCreateRequest{Token: "dt-a"})
	require.NoError(t, err)
	// An internal call can carry both system and tenant context, so the explicit
	// predicate must isolate it even with the automatic query scope bypassed.
	require.NoError(t, f.api.RDB.DB(core.WithSystemContext(other)).Transaction(func(tx *gorm.DB) error {
		return f.api.checkDeviceTokenOnTx(tx, "other", "retired", false, "")
	}))
	_, err = f.api.CreateDevice(other, &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
}

func TestCertificateResetKeepsIdentityAndRecoveryBindsLeaf(t *testing.T) {
	f := newJitFixture(t, ProvisionAllowNew)
	quarantineTestSetup(t, f.provFixture, false)
	const serial = "certificate-device"
	original := f.registration(f.ca.leaf(t, serial))
	newLeaf := f.ca.leaf(t, serial)
	replacement := f.registration(newLeaf)
	first, err := f.register509("pp-x", original)
	require.NoError(t, err)
	device := f.deviceByExternal(serial)
	ctx := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	n, err := f.api.ResetDeviceCertificates(ctx, first.DeviceToken)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	adopted, err := f.register509("pp-x", replacement)
	require.NoError(t, err)
	require.Equal(t, ProvisionAdopted, adopted.Outcome)
	require.Equal(t, device.ID, f.deviceByExternal(serial).ID)

	quarantineTestDelete(t, f.provFixture, first.DeviceToken)
	fingerprint := x509trust.Fingerprint(newLeaf.cert)
	ok, err := f.api.RecoverDeletedCertificateToken(ctx, first.DeviceToken, fingerprint)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = f.register509("pp-x", original)
	var refusal *ProvisioningRefusal
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, TokenQuarantinedCode, refusal.Code)
	_, err = f.register509("pp-x", replacement)
	require.NoError(t, err)
	var audit rdb.AuditEvent
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("operation = ?", "device.token-certificate-recovery").Take(&audit).Error)
	require.Equal(t, first.DeviceToken+" "+fingerprint, audit.EntityLabel)
}
