// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"crypto/rand"
	"encoding/json"
	"testing"
	"time"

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
	r := mustResponder(t, nc, fakeAuthApi{}, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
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

	user, err := nkeys.CreateUser()
	require.NoError(t, err)
	defer user.Wipe()
	nonce, err := user.PublicKey()
	require.NoError(t, err)
	req := messaging.MQTT5DoorRequest{
		Instance: r.instanceId,
		Reply:    messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + "." + rand.Text(),
		UserNkey: nonce,
		Probe:    true,
		Deadline: time.Now().Add(3 * time.Second),
	}
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	sealed, err := codec.Seal(raw, responderPublic)
	require.NoError(t, err)
	sub, err := nc.SubscribeSync(req.Reply)
	require.NoError(t, err)
	defer func() { _ = sub.Unsubscribe() }()
	door := messaging.MQTT5AuthorizeSubject(r.instanceId)
	require.NoError(t, nc.PublishRequest(door, req.Reply, sealed))
	msg, err := sub.NextMsg(time.Second)
	require.NoError(t, err)
	plain, err := codec.Open(msg.Data, responderPublic)
	require.NoError(t, err)
	var reply FrontendAuthReply
	require.NoError(t, json.Unmarshal(plain, &reply))
	require.Equal(t, nonce, reply.Probe, "the Preview still has its own request budget")
	require.NoError(t, nc.PublishRequest(door, req.Reply, sealed))
	_, err = sub.NextMsg(200 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)
}
