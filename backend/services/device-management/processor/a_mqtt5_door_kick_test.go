// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	frontend "github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// startPreviewListener serves a Preview listener on the rig and keeps its serving lease renewed
// for the life of the test, so a session it closes was closed by a kick and not by a lapsed lease.
// It returns the listener's address and its session-control subscription.
func startPreviewListener(t *testing.T, rig *previewDoorRig, configure ...func(*frontend.Server) error) (string, *nats.Subscription) {
	t.Helper()
	cfg := frontend.DefaultConfig()
	cfg.Instance = previewInstance
	srv, err := frontend.New(cfg, rig.authorizer.NC, rig.authorizer)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	for _, c := range configure {
		require.NoError(t, c(srv))
	}
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = srv.Serve(ln) }()
	require.NoError(t, srv.CheckRoute(t.Context(), rig.authorizer.Probe))
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(400 * time.Millisecond):
				_ = srv.CheckRoute(ctx, rig.authorizer.Probe)
			}
		}
	}()
	// Registered after srv.Close, so it runs first.
	t.Cleanup(func() { stop(); wg.Wait() })
	return ln.Addr().String(), control
}

func connectPreview(t *testing.T, addr, username, clientID string) net.Conn {
	t.Helper()
	socket, err := net.DialTimeout("tcp", addr, 3*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = socket.Close() })
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	packet := packets.NewControlPacket(packets.CONNECT)
	connect := packet.Content.(*packets.Connect)
	connect.ProtocolName, connect.ProtocolVersion = "MQTT", 5
	connect.ClientID, connect.CleanStart = clientID, true
	connect.Username, connect.UsernameFlag = username, true
	_, err = packet.WriteTo(socket)
	require.NoError(t, err)
	response, err := packets.ReadPacket(socket)
	require.NoError(t, err)
	ack, ok := response.Content.(*packets.Connack)
	require.True(t, ok)
	require.Zero(t, ack.ReasonCode)
	return socket
}

// requireOpen: the listener neither closed the socket nor sent anything within a short wait.
func requireOpen(t *testing.T, socket net.Conn) {
	t.Helper()
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(500*time.Millisecond)))
	_, err := packets.ReadPacket(socket)
	var ne net.Error
	require.True(t, errors.As(err, &ne) && ne.Timeout(), "the Preview session must still be open, got %v", err)
}

// requireClosed: the listener ended the session (a DISCONNECT, then the socket closes).
func requireClosed(t *testing.T, socket net.Conn) {
	t.Helper()
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(3*time.Second)))
	for {
		packet, err := packets.ReadPacket(socket)
		if err != nil {
			var ne net.Error
			require.False(t, errors.As(err, &ne) && ne.Timeout(), "the Preview session must have been closed")
			return
		}
		if packet.Type == packets.DISCONNECT {
			return
		}
	}
}

type brokerOnlyKicker struct{ quarantine atomic.Int32 }

func (*brokerOnlyKicker) KickDeviceSessions(context.Context, string, string, []string) error {
	return nil
}

func (k *brokerOnlyKicker) KickQuarantinedDevice(context.Context, string, string, int64, time.Time) error {
	k.quarantine.Add(1)
	return nil
}

func previewKicker(rig *previewDoorRig) PreviewSessionKicker {
	return PreviewSessionKicker{Broker: &brokerOnlyKicker{}, Conn: func() *nats.Conn { return rig.service }, Instance: previewInstance}
}

// F1: a revoked credential ends the device's open Preview session, not only its broker ones.
func TestMQTT5PreviewSessionEndsWhenCredentialIsRevoked(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	api, ctx := rig.resolver.api, rig.resolver.ctx
	setEnabled := func(enabled bool) error {
		_, err := api.UpdateDeviceCredential(ctx, "access", &model.DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(enabled)})
		return err
	}

	// Control: a kicker that reaches only the broker leaves the Preview session publishing.
	socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
	api.SessionKicker = &brokerOnlyKicker{}
	require.NoError(t, setEnabled(false))
	requireOpen(t, socket)
	require.NoError(t, setEnabled(true))

	api.SessionKicker = previewKicker(rig)
	require.NoError(t, setEnabled(false))
	requireClosed(t, socket)
}

type stubQuarantineBroker struct{}

func (stubQuarantineBroker) StrictMQTT() bool { return false }
func (stubQuarantineBroker) CaptureBarrier(context.Context) (model.TokenDrainBarrier, error) {
	return model.TokenDrainBarrier{}, errors.New("not used")
}
func (stubQuarantineBroker) BarrierDrained(context.Context, string, string, model.TokenDrainBarrier) (bool, error) {
	return false, nil
}
func (stubQuarantineBroker) DownstreamWindow(context.Context, string) (time.Duration, error) {
	return time.Hour, nil
}

// F1: the token quarantine counts a deleted device's sessions as ended only when the listener
// confirmed its Preview sessions ended too.
func TestMQTT5PreviewQuarantineWaitsForTheListener(t *testing.T) {
	for _, answers := range []bool{true, false} {
		name := "listener confirms"
		if !answers {
			name = "listener silent"
		}
		t.Run(name, func(t *testing.T) {
			rig := newPreviewDoorRig(t)
			addr, control := startPreviewListener(t, rig)
			socket := connectPreview(t, addr, "acme:"+previewBearer, previewClientID)
			api, ctx := rig.resolver.api, rig.resolver.ctx
			api.TokenQuarantine = stubQuarantineBroker{}
			api.SessionKicker = previewKicker(rig)
			// The device has just been deleted while its Preview session was open.
			require.NoError(t, rig.resolver.db.WithContext(ctx).Create(&model.DeviceTokenTombstone{
				TenantId: "acme", Token: "dev", DeletedAt: time.Now(), Generation: 7, AwaitingSessionEnd: true,
			}).Error)
			if !answers {
				require.NoError(t, control.Unsubscribe())
			}

			require.NoError(t, api.PruneDeviceTokenTombstones(context.Background()))
			var row model.DeviceTokenTombstone
			require.NoError(t, rig.resolver.db.WithContext(ctx).Where("tenant_id = ? AND token = ?", "acme", "dev").Take(&row).Error)
			if answers {
				requireClosed(t, socket)
				require.NotNil(t, row.FirstSweepAt, "a confirmed sweep is recorded")
				return
			}
			requireOpen(t, socket)
			require.Nil(t, row.FirstSweepAt, "an unconfirmed Preview kick must not count as the sweep")
			require.True(t, row.AwaitingSessionEnd)
			_, refusal, err := api.DeviceTokenQuarantineStatus(ctx, "dev")
			require.NoError(t, err)
			require.NotNil(t, refusal)
			require.True(t, refusal.Draining, "the token must still read as draining")
		})
	}
}

// F4: the session bound's eviction reaches a Preview session.
func TestMQTT5PreviewEvictionReachesTheListener(t *testing.T) {
	rig := newPreviewDoorRig(t)
	addr, _ := startPreviewListener(t, rig)
	clientID := previewClientID + ":a"
	socket := connectPreview(t, addr, "acme:"+previewBearer, clientID)
	broker := newFakeEvictor()
	evictor := PreviewSessionEvictor{Broker: broker, Conn: func() *nats.Conn { return rig.service }, Instance: previewInstance}
	removed, err := evictor.Evict(t.Context(), messaging.MqttSessionClientIDHash(clientID), previewClientID)
	require.NoError(t, err)
	require.True(t, removed, "the Preview session was the one evicted")
	require.Empty(t, broker.evictedIDs())
	requireClosed(t, socket)
}

func TestMQTT5PreviewRefusesToServeWithABrokerOnlyEvictor(t *testing.T) {
	rig := newPreviewDoorRig(t)
	issuer, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	r := mustResponder(t, rig.service, rig.resolver.capi, testChecker(t, credentialtest.NewStore()), issuer.IssuerSeed, nil)
	r.WithSessionBounds(newMemKV(), testIndexKey(t), newFakeEvictor(), 2, 100, 600)
	seed, _, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	require.ErrorContains(t, r.ServeFrontend(seed, rig.authorizer.ResponderPublic), "evict Preview sessions")
}

type doorReply struct {
	JWT   string `json:"jwt"`
	Probe string `json:"probe"`
	Error string `json:"error"`
}

// sendDoor sends one sealed CONNECT request as the listener would at real time now, after
// mutate, and returns the reply, or nil when none arrives within wait.
func sendDoor(t *testing.T, rig *previewDoorRig, wait time.Duration, mutate func(*messaging.MQTT5DoorRequest)) *doorReply {
	t.Helper()
	return sendDoorOn(t, rig, messaging.MQTT5AuthorizeSubject(previewInstance), wait, mutate)
}

// sendDoorOn is sendDoor on the given route.
func sendDoorOn(t *testing.T, rig *previewDoorRig, subject string, wait time.Duration, mutate func(*messaging.MQTT5DoorRequest)) *doorReply {
	t.Helper()
	key, err := nkeys.CreateUser()
	require.NoError(t, err)
	defer key.Wipe()
	public, err := key.PublicKey()
	require.NoError(t, err)
	reply := messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal) + "." + rand.Text()
	req := messaging.MQTT5DoorRequest{
		Instance: previewInstance, Deadline: time.Now().Add(messaging.MQTT5DoorWindow), Reply: reply,
		UserNkey: public, Username: "acme:" + previewBearer, ClientID: previewClientID,
	}
	if mutate != nil {
		mutate(&req)
	}
	body, err := json.Marshal(req)
	require.NoError(t, err)
	sealed, err := rig.authorizer.Seal.Seal(body, rig.authorizer.ResponderPublic)
	require.NoError(t, err)
	//subconfirm:ok the request below goes out on this same connection, so the server reads
	// SUB before PUB and the responder's reply cannot arrive before the subscription exists
	sub, err := rig.authorizer.NC.SubscribeSync(reply)
	require.NoError(t, err)
	defer sub.Unsubscribe()
	require.NoError(t, rig.authorizer.NC.PublishRequest(subject, reply, sealed))
	msg, err := sub.NextMsg(wait)
	if errors.Is(err, nats.ErrTimeout) {
		return nil
	}
	require.NoError(t, err)
	cleartext, err := rig.authorizer.Seal.Open(msg.Data, rig.authorizer.ResponderPublic)
	require.NoError(t, err)
	var out doorReply
	require.NoError(t, json.Unmarshal(cleartext, &out))
	return &out
}

func dropCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_mqtt5_door_dropped_total"}, []string{"reason"})
}

// F2: the responder answers a listener whose clock runs ahead of its own by up to the allowance,
// and one whose clock runs behind, and refuses one ahead by more.
func TestMQTT5DoorToleratesBoundedClockSkew(t *testing.T) {
	var ahead atomic.Int64 // how far the listener's (real) clock leads the responder's
	drops := dropCounter()
	rig := newPreviewDoorRig(t, func(r *CalloutResponder, _ *nats.Conn) {
		r.frontendNow = func() time.Time { return time.Now().Add(-time.Duration(ahead.Load())) }
		r.WithFrontendDropCounter(drops)
	})
	for _, tc := range []struct {
		name          string
		listenerAhead time.Duration
		answered      bool
	}{
		{"same clock", 0, true},
		{"listener ahead within the allowance", messaging.MQTT5DoorClockSkew - 300*time.Millisecond, true},
		{"listener behind", -2 * time.Second, true},
		{"listener ahead beyond the allowance", messaging.MQTT5DoorClockSkew + 500*time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ahead.Store(int64(tc.listenerAhead))
			reply := sendDoor(t, rig, 2*time.Second, nil)
			if !tc.answered {
				require.Nil(t, reply)
				require.Equal(t, 1.0, testutil.ToFloat64(drops.WithLabelValues(frontendDropMalformed)))
				return
			}
			require.NotNil(t, reply)
			require.NotEmpty(t, reply.JWT)
		})
	}
}

func replayEntries(t *testing.T, rig *previewDoorRig) uint64 {
	t.Helper()
	js, err := rig.admin.JetStream()
	require.NoError(t, err)
	info, err := js.StreamInfo(messaging.MQTT5ReplayStream(previewInstance))
	require.NoError(t, err)
	return info.State.Msgs
}

// F3: refusals that need no credential store spend no replay entry and are answered at once; a
// replay store that refuses the claim is answered with the generic refusal and counted.
func TestMQTT5DoorFailsFastAroundTheReplayStore(t *testing.T) {
	drops := dropCounter()
	rig := newPreviewDoorRig(t, func(r *CalloutResponder, _ *nats.Conn) {
		r.tenantDeleted = func(tenant string) bool { return tenant == "gone" }
		r.WithFrontendDropCounter(drops)
	})
	before := replayEntries(t, rig)
	for _, username := range []string{"no-separator", "gone:" + previewBearer, "acme:@x509"} {
		reply := sendDoor(t, rig, time.Second, func(r *messaging.MQTT5DoorRequest) { r.Username = username })
		require.NotNil(t, reply, "%s is refused at once", username)
		require.Equal(t, genericAuthFailure, reply.Error)
		require.Empty(t, reply.JWT)
	}
	require.Equal(t, before, replayEntries(t, rig), "a refusal before the claim spends no replay entry")

	reply := sendDoor(t, rig, time.Second, nil)
	require.NotNil(t, reply)
	require.NotEmpty(t, reply.JWT)

	// Fill the store: it holds no more entries than it has now.
	js, err := rig.admin.JetStream()
	require.NoError(t, err)
	cfg := FrontendReplayStoreConfig(previewInstance)
	cfg.MaxMsgs = int64(replayEntries(t, rig))
	_, err = js.UpdateStream(&cfg)
	require.NoError(t, err)
	started := time.Now()
	reply = sendDoor(t, rig, 2*time.Second, nil)
	require.NotNil(t, reply, "a full replay store is answered, not left to the listener's deadline")
	require.Equal(t, genericAuthFailure, reply.Error)
	require.Empty(t, reply.JWT)
	require.Less(t, time.Since(started), time.Second)
	require.Equal(t, 1.0, testutil.ToFloat64(drops.WithLabelValues(frontendDropReplayStore)))
}

// blockingKV records a write and then holds the caller until its deadline has passed, so the
// grant is ready only after the request's time is up.
type blockingKV struct{ *memKV }

func (b blockingKV) Create(ctx context.Context, key string, value []byte, opts ...jetstream.KVCreateOpt) (uint64, error) {
	rev, err := b.memKV.Create(context.WithoutCancel(ctx), key, value, opts...)
	if err == nil {
		<-ctx.Done()
	}
	return rev, err
}

// F4: a grant withheld at its deadline gives back the client-id slot it recorded.
func TestMQTT5DoorReleasesTheSlotOfAWithheldGrant(t *testing.T) {
	drops := dropCounter()
	store := newMemKV()
	rig := newPreviewDoorRig(t, func(r *CalloutResponder, service *nats.Conn) {
		evictor := PreviewSessionEvictor{Broker: newFakeEvictor(), Conn: func() *nats.Conn { return service }, Instance: previewInstance}
		r.WithSessionBounds(blockingKV{store}, testIndexKey(t), evictor, 2, 100, 600)
		r.WithFrontendDropCounter(drops)
	})
	reply := sendDoor(t, rig, 2*time.Second, func(r *messaging.MQTT5DoorRequest) {
		r.ClientID = previewClientID + ":a"
		r.Deadline = time.Now().Add(messaging.MQTT5DoorClockSkew + 700*time.Millisecond)
	})
	require.Nil(t, reply, "a grant ready after the deadline is withheld")
	require.Eventually(t, func() bool {
		return testutil.ToFloat64(drops.WithLabelValues(frontendDropDeadline)) == 1
	}, 2*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		if len(store.keys) != 1 {
			return false
		}
		for _, e := range store.keys {
			var set sessionDiscriminators
			if json.Unmarshal(e.value, &set) != nil {
				return false
			}
			return len(set.Slots) == 0
		}
		return false
	}, 2*time.Second, 20*time.Millisecond, "the undelivered grant's slot is released")
}
