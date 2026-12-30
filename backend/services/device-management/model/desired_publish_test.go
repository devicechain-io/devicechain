// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

type desiredPublishFunc func(context.Context) DesiredPublishOutcome

func (f desiredPublishFunc) PublishDesiredConfiguration(ctx context.Context, _ string, _ *DeviceConfigurationRevision) DesiredPublishOutcome {
	return f(ctx)
}

// Use the actual writer and delay its bytes in transit. The test publisher below
// supplies the transport outcome at the model boundary.
func desiredBroker(t *testing.T) (*messaging.NatsManager, messaging.MessageWriter, *dctest.TCPProxy) {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t)})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))
	proxy := dctest.StartTCPProxy(t, srv.Addr().String())
	_, raw, err := net.SplitHostPort(proxy.Addr())
	require.NoError(t, err)
	port, err := strconv.Atoi(raw)
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: "desired", FunctionalArea: "device-management", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(srv.Addr().(*net.TCPAddr).Port)
	manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
	require.NoError(t, manager.Initialize(t.Context()))
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(port)
	require.NoError(t, manager.Start(t.Context()))
	t.Cleanup(func() { _ = manager.Stop(context.Background()) })
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return messaging.DeviceConnForTesting(t, writer) != nil }, 5*time.Second, time.Millisecond)
	return manager, writer, proxy
}

func loseDesiredPubAck(t *testing.T, publish context.Context, tenant string, rev *DeviceConfigurationRevision, writer messaging.MessageWriter, proxy *dctest.TCPProxy) *nats.RawStreamMsg {
	t.Helper()
	message, err := DesiredConfigurationMessage(publish, rev)
	require.NoError(t, err)
	conn := messaging.DeviceConnForTesting(t, writer)
	proxy.DropReplies()
	attempt, end := context.WithTimeout(publish, 250*time.Millisecond)
	defer end()
	_, refused, err := messaging.WriteTracked(attempt, writer, "d-arid", message)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, refused)
	proxy.Release()
	js, err := conn.JetStream()
	require.NoError(t, err)
	msg, err := js.GetLastMsg(messaging.StreamName("desired", streams.DeviceDesired),
		messaging.DeviceScopedSubject("desired", tenant, streams.DeviceDesired, "d-arid"))
	require.NoError(t, err, "the broker stored the request whose PubAck was lost")
	require.Equal(t, message.Value, msg.Data)
	return msg
}

func TestDesiredPublishOffOnlyCallsPublisher(t *testing.T) {
	require.False(t, control.Enforced || attributeClaimsEnabled || routeExclusionEnabled)
	// No database, RPC clients or local accounting. Even an uncertain
	// result must require just the one existing publish.
	ctx := core.WithTenant(t.Context(), "acme")
	calls := 0
	api := &Api{DeviceDesiredPublisher: desiredPublishFunc(func(got context.Context) DesiredPublishOutcome {
		require.Same(t, ctx, got)
		calls++
		return DesiredPublishUnknown
	})}
	require.NoError(t, api.sendDesiredConfiguration(ctx, "dev", &DeviceConfigurationRevision{}))
	require.Equal(t, 1, calls)
}

func pendingHandoff(t *testing.T) (*outcomeRun, *DeviceConfigurationRevision, *int) {
	t.Helper()
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.DeviceDesiredPublisher = nil // process stopped after the charge committed
	require.NoError(t, e.pass())
	rev := desiredOf(t, e.api, e.ctx, "dev")
	require.Len(t, rev.OutcomeSources, 1)
	claims, routes := attributeClaimsEnabled, routeExclusionEnabled
	attributeClaimsEnabled, routeExclusionEnabled = false, false
	t.Cleanup(func() { attributeClaimsEnabled, routeExclusionEnabled = claims, routes })
	calls := 0
	e.api.DeviceDesiredPublisher = desiredPublishFunc(func(ctx context.Context) DesiredPublishOutcome {
		calls++
		return DesiredSentAndFlushed
	})
	return e, rev, &calls
}

func TestOutcomeStopBeforeSync(t *testing.T) {
	e, rev, calls := pendingHandoff(t)
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	e.api.publishMintedConfiguration(e.ctx, rev.DeviceId, rev)
	current, err := e.api.SyncDeviceConfiguration(e.ctx, "dev", 0)
	require.NoError(t, err)
	require.Equal(t, rev.ID, current.ID)
	require.Zero(t, *calls)
}

func TestOutcomeStopCarried(t *testing.T) {
	e, original, calls := pendingHandoff(t)
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "9")
	next := desiredOf(t, e.api, e.ctx, "dev")
	require.Greater(t, next.Revision, original.Revision)
	require.Equal(t, original.OutcomeSources, next.OutcomeSources)
	e.api.publishLatestConfiguration(e.ctx, e.devs[0])
	require.Zero(t, *calls)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "22")
	require.Equal(t, 1, *calls, "independent takeover")
}

func TestOutcomeHandoffGeneration(t *testing.T) {
	e, rev, calls := pendingHandoff(t)
	require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
	require.Equal(t, 2, *calls)
	swap := DeviceReplacement{DeviceId: rev.DeviceId, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, e.db.Create(&swap).Error)
	released := e.now
	require.NoError(t, e.db.Create(&UnitReplacement{DeviceID: rev.DeviceId, Generation: &swap.ID,
		CommandsReleased: &released, UpdatesReleased: &released}).Error)
	e.api.publishLatestConfiguration(e.ctx, e.devs[0])
	require.Equal(t, 2, *calls, "replayed to a replacement")
}

func TestOutcomeHandoffUncertain(t *testing.T) {
	for _, result := range []DesiredPublishOutcome{DesiredNotSent, DesiredPublishUnknown} {
		t.Run(strconv.Itoa(int(result)), func(t *testing.T) {
			e, rev, _ := pendingHandoff(t)
			calls := 0
			e.api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishOutcome {
				calls++
				return result
			})
			require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
			require.Equal(t, 1, calls)
			var post OutcomePost
			require.NoError(t, e.db.Take(&post).Error)
			require.Nil(t, post.HandedAt)
			require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
			e.api.publishLatestConfiguration(e.ctx, e.devs[0])
			require.Equal(t, 1, calls)
		})
	}
}

func TestOutcomeDormantDirect(t *testing.T) {
	e, rev, calls := pendingHandoff(t)
	e.api.OutcomePreview = false
	e.api.publishLatestConfiguration(e.ctx, e.devs[0])
	require.Zero(t, *calls)
	e.api.OutcomePreview = true
	require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
	require.Equal(t, 1, *calls)
}

func TestOutcomeHandoffAfterProfileChange(t *testing.T) {
	publish := func(t *testing.T, e *outcomeRun) {
		_, err := e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", []ConfigurationKey{{Key: "k", ValueType: "LONG"}, {Key: "other", ValueType: "LONG"}})
		require.NoError(t, err)
		_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
	}
	for name, change := range map[string]func(*testing.T, *outcomeRun){
		"another version": publish,
		"the same version again": func(t *testing.T, e *outcomeRun) {
			publish(t, e)
			_, err := e.api.RollbackDeviceProfile(e.ctx, "prof", 1)
			require.NoError(t, err)
		},
		"other limits": func(t *testing.T, e *outcomeRun) {
			var v DeviceProfileVersion
			require.NoError(t, e.db.Where("version = 1").Take(&v).Error)
			lower := strings.Replace(string(v.Snapshot), `"maxSetting":25`, `"maxSetting":22`, 1)
			require.NotEqual(t, string(v.Snapshot), lower)
			require.NoError(t, e.db.Model(&v).Update("snapshot", datatypes.JSON(lower)).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, rev, calls := pendingHandoff(t)
			change(t, e)
			current, err := e.api.SyncDeviceConfiguration(e.ctx, "dev", 0)
			require.NoError(t, err)
			require.Equal(t, rev.ID, current.ID, "the document did not change")
			require.Zero(t, *calls)
		})
	}
}

func TestOutcomeStoppedSettingStaysWithheldWhenItsKeyReturns(t *testing.T) {
	e, _, calls := pendingHandoff(t)
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
	e.api.OutcomeProfiles, e.api.OutcomePreview = nil, false
	clock := fakeSyncClock(t)
	other := ConfigurationKey{Key: "other", ValueType: "LONG"}
	for _, keys := range [][]ConfigurationKey{{other}, {other, {Key: "k", ValueType: "LONG"}}} {
		_, err := e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", keys)
		require.NoError(t, err)
		_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		*calls = 0
		_, err = e.api.SyncDeviceConfiguration(e.ctx, "dev", 0)
		require.NoError(t, err)
		clock.advance(SyncCooldown + time.Second)
	}
	require.Zero(t, *calls, "the withheld setting left as an ordinary one")
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "22")
	require.Equal(t, 1, *calls, "independent takeover")
}

func TestOutcomeHandoffEndsWithThePermit(t *testing.T) {
	for _, field := range []string{"lease_until", "expires_at"} {
		t.Run(field, func(t *testing.T) {
			e, rev, _ := pendingHandoff(t)
			require.NoError(t, e.db.Model(&OutcomeOffer{}).Where("review_digest = ?", e.offer.ReviewDigest).Update(field, e.now.Add(time.Second)).Error)
			calls := 0
			e.api.DeviceDesiredPublisher = desiredPublishFunc(func(ctx context.Context) DesiredPublishOutcome {
				calls++
				end, ok := ctx.Deadline()
				require.True(t, ok)
				require.LessOrEqual(t, time.Until(end), time.Second)
				return DesiredNotSent
			})
			require.NoError(t, e.api.sendDesiredConfiguration(e.ctx, "dev", rev))
			require.Equal(t, 1, calls)
		})
	}
}

func TestOrdinaryDesiredDirect(t *testing.T) {
	claims, routes := attributeClaimsEnabled, routeExclusionEnabled
	attributeClaimsEnabled, routeExclusionEnabled = false, false
	defer func() { attributeClaimsEnabled, routeExclusionEnabled = claims, routes }()
	ctx := core.WithTenant(t.Context(), "acme")
	called := false
	api := &Api{DeviceDesiredPublisher: desiredPublishFunc(func(got context.Context) DesiredPublishOutcome {
		require.Same(t, ctx, got)
		called = true
		return DesiredPublishUnknown
	})}
	require.NoError(t, api.sendDesiredConfiguration(ctx, "dev", &DeviceConfigurationRevision{}))
	require.True(t, called)
}

func TestOutcomeHandoffEvidence(t *testing.T) {
	for name, breakProof := range map[string]func(*outcomeRun) error{
		"lease": func(e *outcomeRun) error {
			e.now = *e.offer.LeaseUntil
			return nil
		},
		"reservation": func(e *outcomeRun) error {
			return e.db.Where("permit_id = ?", e.offer.PermitId).Delete(&IntentPermitDevice{}).Error
		},
		"generation": func(e *outcomeRun) error {
			return e.db.Model(&AttributeGeneration{}).Where("attr_key = ?", "k").Update("generation", 999).Error
		},
		"review": func(e *outcomeRun) error {
			return e.db.Model(&OutcomeOffer{}).Where("review_digest = ?", e.offer.ReviewDigest).Update("review", "{}").Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, rev, calls := pendingHandoff(t)
			require.NoError(t, breakProof(e))
			e.api.publishLatestConfiguration(e.ctx, e.devs[0])
			require.Zerof(t, *calls, "sent revision %d", rev.Revision)
		})
	}
}
