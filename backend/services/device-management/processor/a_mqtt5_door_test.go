// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	frontend "github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

const (
	previewInstance = "inst-1"
	previewClientID = "inst-1:acme:dev"
	previewBearer   = "preview-token-0123456789abcdef-0123456789abcdef"
	previewSubject  = "inst-1.acme.devices.dev.events"
)

func TestMQTT5DoorRequiresSuccessfulCredentialLookup(t *testing.T) {
	r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		// A partial result from an unsuccessful lookup is no proof of device identity.
		device := &model.Device{}
		device.Token = "sensor-001"
		return device, model.ErrCredentialNotResolved
	})
	req := testRequest(t, "acme-corp:unknown", "")
	reply := r.authorizeFrontend(t.Context(), messaging.MQTT5DoorRequest{
		Username: req.ConnectOptions.Username, ClientID: testClientID, UserNkey: req.UserNkey,
	}, &model.Api{})
	require.Equal(t, genericAuthFailure, reply.Error)
	require.Empty(t, reply.JWT)
}

type previewDoorRig struct {
	resolver   *resolveRig
	authorizer *frontend.CalloutAuthorizer
	admin      *nats.Conn
	// service is device-management's connection, under the staged responder grant.
	service   *nats.Conn
	responder *CalloutResponder
	broker    *natsserver.Server
}

// newPreviewDoorRig starts a responder on the Preview door. Each configure runs on the responder
// before ServeFrontend.
func newPreviewDoorRig(t *testing.T, configure ...func(*CalloutResponder, *nats.Conn)) *previewDoorRig {
	t.Helper()
	return previewDoorRigWithLookup(t, nil, configure...)
}

func previewDoorRigWithLookup(t *testing.T, lookup frontendIncarnationLookup, configure ...func(*CalloutResponder, *nats.Conn)) *previewDoorRig {
	t.Helper()
	data := newCountingResolveRig(t, false, nil)
	require.NoError(t, data.db.AutoMigrate(&model.DeviceTokenTombstone{}))
	migrateControlPolicy(t, data.db)
	_, err := data.api.CreateDeviceCredential(data.ctx, &model.DeviceCredentialCreateRequest{
		Token: "access", DeviceToken: "dev", CredentialType: string(model.CredentialAccessToken),
		CredentialId: previewBearer, Enabled: true,
	})
	require.NoError(t, err)
	secret := "mqtt-basic-test-secret"
	_, err = data.api.CreateDeviceCredential(data.ctx, &model.DeviceCredentialCreateRequest{
		Token: "basic", DeviceToken: "dev", CredentialType: string(model.CredentialMqttBasic),
		CredentialId: "sensor", CredentialValue: &secret, Enabled: true,
	})
	require.NoError(t, err)

	permissions, err := natsauth.MQTT5FrontendPermissions(previewInstance, false)
	require.NoError(t, err)
	responderPermissions, err := natsauth.MQTT5ResponderPermissions(previewInstance)
	require.NoError(t, err)
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host:       "127.0.0.1",
		Port:       -1,
		JetStream:  true,
		StoreDir:   t.TempDir(),
		MaxPayload: 2 << 20,
		Users: []*natsserver.User{
			{Username: "test-admin", Password: "admin"},
			{Username: natsauth.MQTT5FrontendUser, Password: "listener", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: permissions.Publish.Allow},
				Subscribe: &natsserver.SubjectPermission{Allow: permissions.Subscribe.Allow},
			}},
			{Username: "device-management", Password: "responder", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: responderPermissions.Publish.Allow, Deny: responderPermissions.Publish.Deny},
				Subscribe: &natsserver.SubjectPermission{Allow: responderPermissions.Subscribe.Allow},
				Response:  &natsserver.ResponsePermission{MaxMsgs: 1, Expires: messaging.MQTT5DoorWindow},
			}},
		},
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.WaitForShutdown)
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	admin, err := nats.Connect(broker.ClientURL(), nats.UserInfo("test-admin", "admin"))
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	js, err := admin.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(previewInstance), TTL: 30 * time.Second})
	require.NoError(t, err)
	replay := FrontendReplayStoreConfig(previewInstance)
	_, err = js.AddStream(&replay)
	require.NoError(t, err)

	listener, err := nats.Connect(broker.ClientURL(), nats.UserInfo(natsauth.MQTT5FrontendUser, "listener"),
		nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)))
	require.NoError(t, err)
	t.Cleanup(listener.Close)
	service, err := nats.Connect(broker.ClientURL(), nats.UserInfo("device-management", "responder"),
		nats.CustomInboxPrefix(messaging.InboxPrefix("device-management")))
	require.NoError(t, err)
	t.Cleanup(service.Close)
	issuer, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	listenerSeed, listenerPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	responderSeed, responderPublic, err := natsauth.GenerateXKey()
	require.NoError(t, err)
	seal, err := natsauth.NewXKeyCodec(listenerSeed)
	require.NoError(t, err)
	responder := mustResponder(t, service, data.capi, testChecker(t, credentialtest.NewStore()), issuer.IssuerSeed, nil)
	responder.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	t.Cleanup(func() { require.NoError(t, responder.Stop()) })
	for _, c := range configure {
		c(responder, service)
	}
	if lookup == nil {
		require.NoError(t, responder.ServeFrontend(responderSeed, listenerPublic))
	} else {
		require.NoError(t, responder.ServeStampedFrontend(responderSeed, listenerPublic, lookup))
	}

	return &previewDoorRig{
		resolver: data, admin: admin, service: service, responder: responder, broker: broker,
		authorizer: &frontend.CalloutAuthorizer{
			NC: listener, Instance: previewInstance, IssuerPublic: issuer.IssuerPublic, Account: "APP",
			Seal: seal, ResponderPublic: responderPublic,
		},
	}
}

func TestMQTT5StampedDoorBindsTenantIncarnation(t *testing.T) {
	legacy := newPreviewDoorRig(t)
	legacy.authorizer.Stamped = true
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	require.Error(t, legacy.authorizer.Probe(ctx))

	stamp := time.Date(2026, 12, 1, 0, 0, 0, 123, time.UTC)
	rig := previewDoorRigWithLookup(t, func(_ context.Context, tenant string) (time.Time, error) {
		if tenant != "acme" {
			return time.Time{}, model.ErrCredentialNotResolved
		}
		return stamp, nil
	})
	rig.authorizer.Stamped = true
	require.NoError(t, rig.authorizer.Probe(t.Context()))
	grant, err := rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.NoError(t, err)
	require.Equal(t, stamp, grant.TenantIncarnation)

	rig.authorizer.Stamped = false
	grant, err = rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.NoError(t, err)
	require.True(t, grant.TenantIncarnation.IsZero())
}

// During a rolling upgrade the stamped door can reach a user-management pod that does not
// serve the incarnation field yet. That unknown answer must cost the device QoS 1, not its
// CONNECT; user-management's definite "no active incarnation" still refuses.
func TestMQTT5StampedDoorDegradesOnUnknownIncarnation(t *testing.T) {
	var answer atomic.Pointer[error]
	unknown := errors.New(`Cannot query field "incarnation" on type "TenantGovernance"`)
	answer.Store(&unknown)
	rig := previewDoorRigWithLookup(t, func(context.Context, string) (time.Time, error) {
		return time.Time{}, *answer.Load()
	})
	rig.authorizer.Stamped = true
	require.NoError(t, rig.authorizer.Probe(t.Context()))
	grant, err := rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.NoError(t, err)
	require.True(t, grant.TenantIncarnation.IsZero(), "an unknown incarnation is not stamped")

	// The first lookup answers and the re-check is unknown: the stamp is withdrawn, the
	// CONNECT is not.
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 123, time.UTC)
	var calls atomic.Int32
	split := previewDoorRigWithLookup(t, func(context.Context, string) (time.Time, error) {
		if calls.Add(1)%2 == 1 {
			return stamp, nil
		}
		return time.Time{}, unknown
	})
	split.authorizer.Stamped = true
	grant, err = split.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.NoError(t, err)
	require.True(t, grant.TenantIncarnation.IsZero(), "an unknown re-check withdraws the stamp")

	definite := governance.ErrNoTenantIncarnation
	answer.Store(&definite)
	_, err = rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.ErrorIs(t, err, frontend.ErrNotAuthorized)
}

// The re-check after the token check is the last word before the grant is signed. A tenant
// that user-management says has no active incarnation by then (deleted, or purging, while
// this CONNECT was being authorized) is refused, not degraded to an unstamped QoS 0 grant:
// only an unknown answer costs the stamp alone.
func TestMQTT5StampedDoorRefusesTenantGoneAtRecheck(t *testing.T) {
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 123, time.UTC)
	var calls atomic.Int32
	rig := previewDoorRigWithLookup(t, func(context.Context, string) (time.Time, error) {
		if calls.Add(1) == 1 {
			return stamp, nil
		}
		return time.Time{}, governance.ErrNoTenantIncarnation
	})
	rig.authorizer.Stamped = true
	grant, err := rig.authorizer.Authorize(t.Context(), "acme:"+previewBearer, nil, previewClientID)
	require.ErrorIs(t, err, frontend.ErrNotAuthorized)
	require.Nil(t, grant)
	require.EqualValues(t, 2, calls.Load(), "the refusal must come from the re-check")
}

func TestMQTT5DeviceConnect(t *testing.T) {
	rig := newPreviewDoorRig(t)
	cfg := frontend.DefaultConfig()
	cfg.Instance = previewInstance
	srv, err := frontend.New(cfg, rig.authorizer.NC, rig.authorizer)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go func() { _ = srv.Serve(ln) }()
	uplinks, err := rig.admin.SubscribeSync(previewSubject)
	require.NoError(t, err)
	require.NoError(t, rig.admin.Flush())

	for _, tc := range []struct {
		name, username, password, clientID string
		want                               byte
	}{
		{name: "token", username: "acme:" + previewBearer, clientID: previewClientID},
		{name: "MQTT Basic", username: "acme:sensor", password: "mqtt-basic-test-secret", clientID: previewClientID},
		{name: "wrong password", username: "acme:sensor", password: "wrong", clientID: previewClientID, want: 0x87},
		{name: "unknown credential", username: "acme:unknown-token-0123456789abcdef-0123456789abcdef", clientID: previewClientID, want: 0x87},
		{name: "foreign credential", username: "foreign:" + previewBearer, clientID: "inst-1:foreign:dev", want: 0x87},
		{name: "foreign client ID", username: "acme:" + previewBearer, clientID: "inst-1:foreign:dev", want: 0x87},
		{name: "different device client ID", username: "acme:" + previewBearer, clientID: "inst-1:acme:other", want: 0x87},
		{name: "expired credential", username: "acme:" + previewBearer, clientID: previewClientID, want: 0x87},
		{name: "quarantined token", username: "acme:" + previewBearer, clientID: previewClientID, want: 0x87},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "expired credential":
				// The responder's clock is already past this credential's expiry.
				expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				const bearer = "expiring-token-0123456789abcdef-0123456789abcdef"
				_, err := rig.resolver.api.CreateDeviceCredential(rig.resolver.ctx, &model.DeviceCredentialCreateRequest{
					Token: "expiring", DeviceToken: "dev", CredentialType: string(model.CredentialAccessToken),
					CredentialId: bearer, Enabled: true, ExpiresAt: &expiry,
				})
				require.NoError(t, err)
				tc.username = "acme:" + bearer
			case "quarantined token":
				// Keep the credential and device rows readable to exercise the quarantine check
				// independently of a soft-deleted device's ordinary credential refusal.
				rig.resolver.api.TokenQuarantine = struct{ model.TokenQuarantineBroker }{}
				require.NoError(t, rig.resolver.db.WithContext(rig.resolver.ctx).Create(&model.DeviceTokenTombstone{
					TenantId: "acme", Token: "dev", DeletedAt: time.Now(), Generation: 1, AwaitingSessionEnd: true,
				}).Error)
			}
			require.NoError(t, srv.CheckRoute(t.Context(), rig.authorizer.Probe))
			socket, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
			require.NoError(t, err)
			defer socket.Close()
			require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
			packet := packets.NewControlPacket(packets.CONNECT)
			connect := packet.Content.(*packets.Connect)
			connect.ProtocolName, connect.ProtocolVersion = "MQTT", 5
			connect.ClientID, connect.CleanStart = tc.clientID, true
			connect.Username, connect.UsernameFlag = tc.username, true
			connect.Password, connect.PasswordFlag = []byte(tc.password), tc.password != ""
			_, err = packet.WriteTo(socket)
			require.NoError(t, err)
			response, err := packets.ReadPacket(socket)
			require.NoError(t, err)
			ack, ok := response.Content.(*packets.Connack)
			require.True(t, ok)
			require.Equal(t, tc.want, ack.ReasonCode)
			if tc.want != 0 {
				grant, err := rig.authorizer.Authorize(t.Context(), tc.username, []byte(tc.password), tc.clientID)
				require.ErrorIs(t, err, frontend.ErrNotAuthorized)
				require.Nil(t, grant, "device-management must withhold the grant")
				return
			}
			payload := []byte("reading")
			_, err = (&packets.Publish{Topic: strings.ReplaceAll(previewSubject, ".", "/"), Payload: payload}).WriteTo(socket)
			require.NoError(t, err)
			in, err := uplinks.NextMsg(time.Second)
			require.NoError(t, err)
			require.Equal(t, payload, in.Data)
		})
	}
}

func TestMQTT5MalformedAndReplayedDoorRequests(t *testing.T) {
	rig := newPreviewDoorRig(t)
	for _, name := range []string{"valid", "malformed", "oversized", "expired", "wrong inbox", "wrong instance", "replay"} {
		t.Run(name, func(t *testing.T) {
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
			switch name {
			case "expired":
				req.Deadline = time.Now().Add(-time.Second)
			case "wrong inbox":
				req.Reply += "different"
			case "wrong instance":
				req.Instance = "different"
			}
			body, err := json.Marshal(req)
			require.NoError(t, err)
			switch name {
			case "malformed":
				body = append(body, '{')
			case "oversized":
				body = append(body, strings.Repeat(" ", 1<<20)...)
			}
			sealed, err := rig.authorizer.Seal.Seal(body, rig.authorizer.ResponderPublic)
			require.NoError(t, err)
			//subconfirm:ok the request below goes out on this same connection, so the server reads
			// SUB before PUB and the responder's reply cannot arrive before the subscription exists
			sub, err := rig.authorizer.NC.SubscribeSync(reply)
			require.NoError(t, err)
			defer sub.Unsubscribe()
			send := func() {
				t.Helper()
				require.NoError(t, rig.authorizer.NC.PublishRequest(messaging.MQTT5AuthorizeSubject(previewInstance), reply, sealed))
			}
			send()
			if name == "valid" || name == "replay" {
				response, err := sub.NextMsg(time.Second)
				require.NoError(t, err)
				cleartext, err := rig.authorizer.Seal.Open(response.Data, rig.authorizer.ResponderPublic)
				require.NoError(t, err)
				var value struct {
					JWT string `json:"jwt"`
				}
				require.NoError(t, json.Unmarshal(cleartext, &value))
				require.NotEmpty(t, value.JWT)
				if name == "valid" {
					return
				}
				send()
			}
			_, err = sub.NextMsg(200 * time.Millisecond)
			require.ErrorIs(t, err, nats.ErrTimeout, "invalid door request must receive no reply")
		})
	}
}
