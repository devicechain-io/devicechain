// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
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

type quarantineSQLState struct{ error }

func (quarantineSQLState) SQLState() string { return "DC001" }

func TestPostgresQuarantineRefusalKeepsTheTypedError(t *testing.T) {
	driverError := fmt.Errorf("creating a device: %w", quarantineSQLState{errors.New("device token is quarantined")})
	err := mapTokenQuarantineError("meter", driverError)
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, "meter", refusal.Token)
	require.Equal(t, TokenQuarantinedCode, refusal.Extensions()["code"])
}

type quarantineTestBroker struct {
	strict, drained bool
	window          time.Duration
	cut             TokenDrainBarrier
	captureErr      error
	acknowledged    int64
}

func (b *quarantineTestBroker) StrictMQTT() bool { return b.strict }
func (b *quarantineTestBroker) CaptureBarrier(context.Context) (TokenDrainBarrier, error) {
	if b.captureErr != nil {
		return TokenDrainBarrier{}, b.captureErr
	}
	if b.cut.Sequence != 0 {
		return b.cut, nil
	}
	return TokenDrainBarrier{Sequence: 27, Epoch: time.Unix(12, 0)}, nil
}
func (b *quarantineTestBroker) BarrierDrained(_ context.Context, _, _ string, barrier TokenDrainBarrier) (bool, error) {
	if b.cut.Sequence != 0 {
		return barrier.Sequence <= b.acknowledged && barrier.Epoch.Equal(b.cut.Epoch), nil
	}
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
		&DeviceReplacement{}, &UnitReplacement{}, &DeviceConfigurationRevision{}, &DeviceConfigurationReport{}, &DeviceConfigurationState{},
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

type heldPruneRetention struct {
	*quarantineTestBroker
	reached chan struct{}
	release chan struct{}
}

func (b heldPruneRetention) DownstreamWindow(ctx context.Context, _ string) (time.Duration, error) {
	close(b.reached)
	select {
	case <-b.release:
		return b.window, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestOverlappingTokenPruneLeavesCursorWithActivePass(t *testing.T) {
	f := newProvFixture(t)
	broker, now := quarantineTestSetup(t, f, false)
	require.False(t, f.api.tokenQuarantineRolloutFenceRaised())
	const expired, recent = "a-expired", "z-recent"
	db := f.api.RDB.DB(f.ctx)
	require.NoError(t, db.Create(&DeviceTokenTombstone{
		TenantId: partialUpdateTenant, Token: expired, DeletedAt: now.Add(-2 * time.Hour), Generation: 1,
	}).Error)
	require.NoError(t, db.Create(&DeviceTokenTombstone{
		TenantId: partialUpdateTenant, Token: recent, DeletedAt: *now, Generation: 2,
	}).Error)
	_, cached := f.api.tokenWindow.get(f.ctx, broker, partialUpdateTenant, true)
	require.True(t, cached)
	hold := heldPruneRetention{
		quarantineTestBroker: broker,
		reached:              make(chan struct{}),
		release:              make(chan struct{}),
	}
	f.api.TokenQuarantine = hold
	release := sync.OnceFunc(func() { close(hold.release) })
	var prunes sync.WaitGroup
	t.Cleanup(func() {
		release()
		prunes.Wait()
	})
	firstDone := make(chan struct{})
	var firstErr error
	prunes.Go(func() {
		defer close(firstDone)
		firstErr = f.api.PruneDeviceTokenTombstones(f.ctx)
	})
	select {
	case <-hold.reached:
	case <-time.After(2 * time.Second):
		t.Fatal("first prune never reached the live retention read")
	}
	require.Equal(t, partialUpdateTenant, f.api.tokenPruneTenant)
	require.Equal(t, expired, f.api.tokenPruneToken)

	secondDone := make(chan error, 1)
	prunes.Go(func() { secondDone <- f.api.PruneDeviceTokenTombstones(f.ctx) })
	select {
	case err := <-secondDone:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("second prune did not return while the first held the cursor")
	}
	require.Equal(t, partialUpdateTenant, f.api.tokenPruneTenant)
	require.Equal(t, expired, f.api.tokenPruneToken)

	// The active pass still expires its row and wraps this short page's cursor.
	release()
	<-firstDone
	require.NoError(t, firstErr)
	require.Empty(t, f.api.tokenPruneTenant)
	require.Empty(t, f.api.tokenPruneToken)
	var remaining []DeviceTokenTombstone
	require.NoError(t, db.Where("tenant_id = ?", partialUpdateTenant).Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, recent, remaining[0].Token)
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
				require.NoError(t, jit.api.PruneDeviceTokenTombstones(jit.ctx))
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
				require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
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
			require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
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
	var invalidated []string
	f.api.SetDeviceGenerationInvalidator(func(tenant, token string) {
		invalidated = append(invalidated, tenant+"/"+token)
	})
	tenant, _ := core.TenantFromContext(f.ctx)
	quarantineTestDelete(t, f, "retired")
	require.Equal(t, []string{tenant + "/retired"}, invalidated)
	request := &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"}
	row, _, err := f.api.DeviceTokenQuarantine(f.ctx, request.Token)
	require.NoError(t, err)
	_, err = f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceRead), request, row.Generation)
	require.ErrorIs(t, err, auth.ErrForbidden)
	_, err = f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), request, row.Generation+1)
	require.ErrorContains(t, err, "deletion generation has changed")
	_, err = f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), request, row.Generation)
	require.NoError(t, err)
	require.Equal(t, []string{tenant + "/retired", tenant + "/retired"}, invalidated)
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
	row, _, err := f.api.DeviceTokenQuarantine(f.ctx, request.Token)
	require.NoError(t, err)
	_, err = f.api.CreateDeviceWithTokenOverride(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), request, row.Generation)
	var refusal *TokenQuarantinedError
	require.ErrorAs(t, err, &refusal)
	require.True(t, refusal.Draining)
	require.Equal(t, row.Generation, refusal.DeletionGeneration)
	require.IsType(t, "", refusal.Extensions()["deletionGeneration"])
	require.NotContains(t, refusal.Extensions(), "availableAt")
	require.ErrorContains(t, err, "waiting for queued messages to drain")
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	broker.drained = true
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	_, err = f.api.CreateDevice(f.ctx, request)
	require.ErrorAs(t, err, &refusal)
	require.False(t, refusal.Draining)
	require.True(t, refusal.AvailableAt.Equal(now.Add(broker.window)))
	require.Equal(t, now.Add(broker.window).Format(time.RFC3339Nano), refusal.Extensions()["availableAt"])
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
		return f.api.checkDeviceTokenOnTx(tx, "other", "retired", 0, "")
	}))
	_, err = f.api.CreateDevice(other, &DeviceCreateRequest{Token: "retired", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
}

func TestDeviceTokenDrainReconcilesAReplacedStore(t *testing.T) {
	f := newProvFixture(t)
	broker, now := quarantineTestSetup(t, f, true)
	broker.cut = TokenDrainBarrier{Sequence: 32, Epoch: time.Unix(12, 0)}
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	read := func() DeviceTokenTombstone {
		var row DeviceTokenTombstone
		require.NoError(t, f.api.RDB.DB(f.ctx).Where("token = ?", "retired").Take(&row).Error)
		return row
	}

	broker.captureErr = errors.New("store unavailable")
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, int64(32), *read().BarrierSequence)
	require.Nil(t, read().DrainedAt)

	broker.captureErr = nil
	broker.cut = TokenDrainBarrier{Sequence: 2, Epoch: time.Unix(13, 0)}
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Equal(t, int64(2), *read().BarrierSequence)
	require.Nil(t, read().DrainedAt)

	broker.acknowledged = 2
	*now = now.Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	drainedAt := read().DrainedAt
	require.NotNil(t, drainedAt)
	require.Equal(t, *now, drainedAt.UTC())
}

func TestBulkCreateClaimsUniqueKeysInOrder(t *testing.T) {
	f := newProvFixture(t)
	quarantineTestSetup(t, f, false)
	require.NoError(t, f.api.RDB.DB(core.WithSystemContext(context.Background())).AutoMigrate(&DeviceAlias{}))
	var sequence []string
	require.NoError(t, f.api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:unique-key-order", func(tx *gorm.DB) {
		switch row := tx.Statement.Dest.(type) {
		case *Device:
			sequence = append(sequence, row.ExternalId.String)
		case *DeviceAlias:
			sequence = append(sequence, row.Value)
		}
	}))
	requests := []*DeviceCreateRequest{
		{Token: "one", DeviceTypeToken: "dt-a", ExternalId: new("serial-z"),
			Aliases: &[]DeviceAliasInput{{Scheme: "lorawan.deveui", Value: "0000000000000001"}}},
		{Token: "two", DeviceTypeToken: "dt-a", ExternalId: new("serial-a"),
			Aliases: &[]DeviceAliasInput{{Scheme: "lorawan.deveui", Value: "0000000000000002"}}},
	}
	created, err := f.api.CreateDevices(f.ctx, requests)
	require.NoError(t, err)
	require.Equal(t, []string{"serial-a", "serial-z", "0000000000000001", "0000000000000002"}, sequence)
	require.Equal(t, "one", created[0].Token)
	require.Equal(t, "two", created[1].Token)
}

type quarantineSweepKicker struct {
	recordingKicker
	generations []int64
	deadlines   []time.Time
}

func (k *quarantineSweepKicker) KickQuarantinedDevice(_ context.Context, _, _ string, generation int64, deadline time.Time) error {
	k.generations = append(k.generations, generation)
	k.deadlines = append(k.deadlines, deadline)
	return nil
}

func TestDeviceTokenDrainRecapturesAfterTheDelayedSweep(t *testing.T) {
	f := newProvFixture(t)
	broker, now := quarantineTestSetup(t, f, true)
	kicker := &quarantineSweepKicker{}
	f.api.SessionKicker = kicker
	broker.cut = TokenDrainBarrier{Sequence: 20, Epoch: time.Unix(12, 0)}
	broker.acknowledged = 20
	f.device("retired", "serial", "dt-a", "")
	quarantineTestDelete(t, f, "retired")
	require.Equal(t, []kickCall{{partialUpdateTenant, "device-deleted", []string{"retired"}}}, kicker.calls,
		"the first sweep must work with a v1.11 event-sources responder")
	require.Empty(t, kicker.generations)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Empty(t, kicker.generations)

	// An admission already in flight can publish after the first cut
	// has drained. Its message must be covered by the second cut.
	broker.cut.Sequence = 21
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Empty(t, kicker.generations)
	*now = now.Add(f.api.revocationResweepAfter())
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	require.Len(t, kicker.generations, 1)
	require.NotZero(t, kicker.generations[0])
	*now = kicker.deadlines[0].Add(time.Minute)
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	row, blocked, err := f.api.DeviceTokenQuarantine(f.ctx, "retired")
	require.NoError(t, err)
	require.True(t, blocked)
	require.Equal(t, int64(21), *row.BarrierSequence)
	require.Nil(t, row.DrainedAt)

	broker.acknowledged = 21
	require.NoError(t, f.api.PruneDeviceTokenTombstones(f.ctx))
	row, _, err = f.api.DeviceTokenQuarantine(f.ctx, "retired")
	require.NoError(t, err)
	require.NotNil(t, row.DrainedAt)
}

func TestConfigurationReportsFollowTheReusedTokenGeneration(t *testing.T) {
	f := newProvFixture(t)
	_, openedAt := quarantineTestSetup(t, f, false)
	device := f.device("meter", "serial", "dt-a", "")
	db := f.api.RDB.DB(f.ctx)
	require.NoError(t, db.AutoMigrate(&DeviceTokenIncarnation{}))
	require.NoError(t, db.Create(&DeviceTokenIncarnation{
		TenantId: device.TenantId, Token: device.Token, Generation: 1,
		DeviceId: &device.ID, OpenedAt: openedAt,
	}).Error)

	fresh := WithDeviceReportAppendTime(f.ctx, openedAt.Add(time.Microsecond))
	id, err := f.api.reportingDeviceId(fresh, device.Token)
	require.NoError(t, err)
	require.Equal(t, device.ID, id)

	stale := WithDeviceReportAppendTime(f.ctx, openedAt.Add(-time.Second))
	_, err = f.api.reportingDeviceId(stale, device.Token)
	var refusal *ConfigurationReportRefusal
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, ReportRejectedStale, refusal.Reason)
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
	row, _, err := f.api.DeviceTokenQuarantine(ctx, first.DeviceToken)
	require.NoError(t, err)
	_, err = f.api.RecoverDeletedCertificateToken(ctx, first.DeviceToken, fingerprint, row.Generation+1)
	require.ErrorContains(t, err, "deletion generation has changed")
	ok, err := f.api.RecoverDeletedCertificateToken(ctx, first.DeviceToken, fingerprint, row.Generation)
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
