// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

func TestPreviewDoorClaimsProbeOnceWithBrokerBudgetFull(t *testing.T) {
	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	nc, _ := startCalloutBroker(t, creds)
	frontSeed, frontPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	responderSeed, responderPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	codec, err := natsauth.NewXKeyCodec(frontSeed)
	require.NoError(t, err)
	entered := make(chan struct{}, frontendAuthMaxInFlight)
	release := make(chan struct{})
	api := fakeAuthApi{authFn: func(ctx context.Context, _ *model.PresentedCredential) (*model.Device, error) {
		entered <- struct{}{}
		select {
		case <-release:
			return nil, errors.New("test credential refused")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	r := mustResponder(t, nc, api, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(r.instanceId), TTL: 30 * time.Second})
	require.NoError(t, err)
	for range cap(r.sem) {
		r.sem <- struct{}{}
	}
	_, err = r.ServeFrontend(responderSeed, frontPublic)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Stop() })
	t.Cleanup(func() { close(release) })
	door := messaging.MQTT5AuthorizeSubject(r.instanceId)
	newRequest := func() messaging.MQTT5DoorRequest {
		user, err := nkeys.CreateUser()
		require.NoError(t, err)
		defer user.Wipe()
		nonce, err := user.PublicKey()
		require.NoError(t, err)
		return messaging.MQTT5DoorRequest{
			Instance: r.instanceId,
			Reply:    messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + "." + rand.Text(),
			UserNkey: nonce,
			Deadline: time.Now().Add(messaging.MQTT5DoorWindow),
		}
	}
	seal := func(req messaging.MQTT5DoorRequest) []byte {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		sealed, err := codec.Seal(raw, responderPublic)
		require.NoError(t, err)
		return sealed
	}
	for i := range frontendAuthMaxInFlight {
		req := newRequest()
		req.Username = fmt.Sprintf("acme-corp:long-enough-access-token-%04d", i)
		req.ClientID = testClientID
		require.NoError(t, nc.PublishRequest(door, req.Reply, seal(req)))
	}
	for range frontendAuthMaxInFlight {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("CONNECT did not hold an authorization slot")
		}
	}

	req := newRequest()
	req.Probe = true
	sealed := seal(req)
	sub, err := nc.SubscribeSync(req.Reply)
	require.NoError(t, err)
	defer func() { _ = sub.Unsubscribe() }()
	door = messaging.MQTT5HealthSubject(r.instanceId)
	require.NoError(t, nc.PublishRequest(door, req.Reply, sealed))
	msg, err := sub.NextMsg(time.Second)
	require.NoError(t, err)
	plain, err := codec.Open(msg.Data, responderPublic)
	require.NoError(t, err)
	var reply FrontendAuthReply
	require.NoError(t, json.Unmarshal(plain, &reply))
	require.Equal(t, req.UserNkey, reply.Probe, "health has capacity even when both CONNECT budgets are exhausted")
	require.NoError(t, nc.PublishRequest(door, req.Reply, sealed))
	_, err = sub.NextMsg(200 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)
	locks, err := js.StreamInfo(messaging.KvStreamName(messaging.LockBucketName(r.instanceId)))
	require.NoError(t, err)
	require.Zero(t, locks.State.Msgs, "authorization churn must consume none of the lease and lock capacity")
	replay, err := js.StreamInfo(messaging.MQTT5ReplayStream(r.instanceId))
	require.NoError(t, err)
	require.EqualValues(t, frontendAuthMaxInFlight+1, replay.State.Msgs)
	for range 2 {
		_, err = js.Publish(messaging.MQTT5NonceSubject(r.instanceId, rand.Text()), make([]byte, 900<<10))
		require.NoError(t, err)
	}
	_, err = js.Publish(messaging.MQTT5NonceSubject(r.instanceId, rand.Text()), make([]byte, 900<<10))
	require.Error(t, err, "the replay budget rejects excess records")
	_, err = js.Publish(messaging.MQTT5OwnerSubject(r.instanceId), []byte("new holder"))
	require.NoError(t, err, "replay capacity cannot consume the serving lease")
}

func TestPreviewOwnerEvictionAdmitsNewSuffixWithSilentMember(t *testing.T) {
	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	nc, _ := startCalloutBroker(t, creds)
	rig := newSessionRig(t, 1, roomyBurst, roomyRate)
	rig.r.conn = nc
	bound := rig.r.sessions
	const tenant, device = "acme-corp", "sensor-001"
	plain := clientID(tenant, device, "")
	require.Empty(t, bound.admit(t.Context(), tenant, device, plain, ":old", rig.now))

	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(rig.r.instanceId), TTL: 30 * time.Second})
	require.NoError(t, err)
	for _, member := range []string{"owner", "silent"} {
		_, err := js.Publish(messaging.MQTT5MemberSubject(rig.r.instanceId, member), []byte("1"))
		require.NoError(t, err)
	}
	silent := make(chan struct{})
	_, err = messaging.SubscribeSynced(nc, messaging.MQTT5ControlSubject(rig.r.instanceId, "silent"), func(*nats.Msg) {
		close(silent)
	})
	require.NoError(t, err)
	evicted := make(chan string, 1)
	_, err = messaging.SubscribeSynced(nc, messaging.MQTT5ControlSubject(rig.r.instanceId, "owner"), func(msg *nats.Msg) {
		select {
		case <-silent:
		case <-t.Context().Done():
			return
		}
		var req messaging.MQTT5ReplicaControl
		if json.Unmarshal(msg.Data, &req) == nil {
			evicted <- req.Evict
			_ = msg.Respond([]byte(`{"ok":true,"kicked":1,"ownsLease":true}`))
		}
	})
	require.NoError(t, err)
	seed, _, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	_, frontPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	_, err = rig.r.ServeFrontend(seed, frontPublic)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rig.r.Stop() })

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	require.Empty(t, bound.admit(ctx, tenant, device, plain, ":new", rig.now))
	select {
	case hash := <-evicted:
		require.Equal(t, messaging.MqttSessionClientIDHash(plain+":old"), hash)
	default:
		t.Fatal("the owner did not evict the old suffix")
	}
	entry, err := rig.store.Get(t.Context(), bound.key.entryKey(tenant, device))
	require.NoError(t, err)
	var recorded sessionDiscriminators
	require.NoError(t, json.Unmarshal(entry.Value(), &recorded))
	require.Len(t, recorded.Slots, 1)
	require.Contains(t, recorded.Slots, bound.key.idDigest(tenant, device, ":new"))
}
