// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/jwt/v2"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

const (
	mqtt5TestInstance = "inst"
	mqtt5TestSubject  = "$DC.inst.mqtt5q.events.acme.pending"
)

func TestMQTT5OffKeepsSharedAPPStreamManagement(t *testing.T) {
	users, err := ServiceUsersWithSharedLogin(mqtt5TestInstance, []string{"event-sources"})
	require.NoError(t, err)
	srv := mqtt5TestBroker(t, users, nil)
	shared := mqtt5TestDial(t, srv.ClientURL(), ServiceUser, "")
	js, err := shared.JetStream(nats.MaxWait(time.Second))
	require.NoError(t, err)

	cfg := nats.StreamConfig{Name: "app_probe", Subjects: []string{"app.probe"}, Storage: nats.FileStorage}
	_, err = js.AddStream(&cfg)
	require.NoError(t, err, "a v1.12 shared login must still be able to create its APP stream")
	cfg.Description = "updated during overlap"
	_, err = js.UpdateStream(&cfg)
	require.NoError(t, err, "a v1.12 shared login must still be able to update its APP stream")
}

func TestMQTT5PreviewAddsOnlyItsRuntimeAPPGrants(t *testing.T) {
	users, err := ServiceUsers(mqtt5TestInstance)
	require.NoError(t, err)
	app := users[AppAccount]
	responder := LoginUser(calloutArea)
	handoff := LoginUser("event-sources")
	stamped := MQTT5StampedAuthorizeSubject(mqtt5TestInstance)
	capture := messaging.DeviceEventsSubject(mqtt5TestInstance, "acme", "sensor")
	require.False(t, app[responder].subscribes(stamped))
	require.False(t, app[handoff].publishes(capture))
	_, err = AddMQTT5PreviewPermissions(mqtt5TestInstance, "1", users)
	require.NoError(t, err)
	require.True(t, app[responder].subscribes(stamped))
	require.False(t, app[handoff].publishes(capture))
	bridge, err := MQTT5HandoffAPPPermissions(mqtt5TestInstance, false)
	require.NoError(t, err)
	require.True(t, bridge.publishes(capture))
	require.False(t, bridge.publishes(messaging.DeviceEventsSubject("another", "acme", "sensor")))
	require.False(t, bridge.publishes(messaging.DeviceUplinkSubject(mqtt5TestInstance, "acme", "sensor")))
	require.False(t, bridge.publishes(mqtt5TestSubject))
}

func TestMQTT5PreviewAccountBoundary(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared=%t", shared), func(t *testing.T) {
			users, err := ServiceUsers(mqtt5TestInstance)
			require.NoError(t, err)
			if shared {
				users, err = ServiceUsersWithSharedLogin(mqtt5TestInstance, []string{"event-sources"})
				require.NoError(t, err)
			}
			exports, err := AddMQTT5PreviewPermissions(mqtt5TestInstance, "1", users)
			require.NoError(t, err)
			srv := mqtt5TestBroker(t, users, exports)
			url := srv.ClientURL()
			app := mqtt5TestDial(t, url, "app-probe", "")
			device := mqtt5TestDial(t, url, "device-probe", "")
			listener := mqtt5TestDial(t, url, MQTT5PreviewListenerUser, mqtt5Listener)
			worker := mqtt5TestDial(t, url, MQTT5PreviewWorkerUser, mqtt5Worker)
			ops := mqtt5TestDial(t, url, MQTT5OpsUser, mqtt5Ops)

			appJS, err := app.JetStream(nats.MaxWait(time.Second))
			require.NoError(t, err)
			opsJS, err := ops.JetStream(nats.APIPrefix(MQTT5OpsAPIPrefix), nats.MaxWait(time.Second))
			require.NoError(t, err)
			listenerJS, err := listener.JetStream(nats.MaxWait(time.Second))
			require.NoError(t, err)
			workerJS, err := worker.JetStream(nats.MaxWait(time.Second))
			require.NoError(t, err)

			queue := messaging.MQTT5QueueStream(mqtt5TestInstance, "1", messaging.MQTT5LaneEvents)
			subject := mqtt5TestSubject
			queueAdmin := opsJS
			_, err = queueAdmin.AddStream(&nats.StreamConfig{
				Name: queue, Subjects: []string{subject}, Retention: nats.WorkQueuePolicy,
				Storage: nats.FileStorage, Discard: nats.DiscardNew, MaxMsgs: 4,
			})
			require.NoError(t, err)
			_, err = appJS.StreamInfo(queue)
			require.ErrorIs(t, err, nats.ErrStreamNotFound, "the queue must be outside APP")
			_, err = opsJS.StreamInfo(queue)
			require.NoError(t, err, "the named cross-account service reaches the Preview queue")

			appConnections := []*nats.Conn{app, device}
			if shared {
				appConnections = append(appConnections, mqtt5TestDial(t, url, ServiceUser, ""))
			}
			appSubscriptions := make([]*nats.Subscription, 0, len(appConnections))
			for _, nc := range appConnections {
				sub, err := nc.SubscribeSync(subject)
				require.NoError(t, err)
				require.NoError(t, nc.Flush())
				appSubscriptions = append(appSubscriptions, sub)
			}
			ack, err := listenerJS.Publish(subject, []byte("accepted"), nats.ExpectStream(queue))
			require.NoError(t, err)
			require.Equal(t, queue, ack.Stream)
			require.Positive(t, ack.Sequence)
			for _, sub := range appSubscriptions {
				_, err := sub.NextMsg(50 * time.Millisecond)
				require.ErrorIs(t, err, nats.ErrTimeout, "an APP subscription received a Preview record")
			}

			_, err = appJS.AddStream(&nats.StreamConfig{Name: "app_twin", Subjects: []string{subject}, Storage: nats.FileStorage})
			require.NoError(t, err)
			for _, nc := range appConnections {
				require.NoError(t, nc.Publish(subject, []byte("app only")))
				require.NoError(t, nc.Flush())
			}
			require.Eventually(t, func() bool {
				info, err := appJS.StreamInfo("app_twin")
				return err == nil && info.State.Msgs == uint64(len(appConnections))
			}, time.Second, 10*time.Millisecond, "the identical spelling works in APP")
			info, err := workerJS.StreamInfo(queue)
			require.NoError(t, err)
			require.EqualValues(t, 1, info.State.Msgs, "an APP connection injected a record into Preview")
			if shared {
				requireSharedLoginOffPolicyRoute(t, url)
			}
		})
	}
}

// mqtt5TestBroker uses the module's account and service-import layout with the generated Go grants.
// The two APP probes deliberately have permission for the queue spelling, so the broker account
// boundary has to do the isolating. The shared login uses the actual v1.12-overlap grant.
func mqtt5TestBroker(t *testing.T, users map[string]map[string]Permissions, adminSubjects []string) *natsserver.Server {
	t.Helper()
	brokerUser := func(user string, permissions Permissions) map[string]any {
		return map[string]any{"user": user, "password": user, "permissions": permissions}
	}
	appUsers := []map[string]any{
		{"user": "app-probe", "password": "app-probe"},
	}
	authUsers := []string{"app-probe"}
	if shared, ok := users[AppAccount][ServiceUser]; ok {
		appUsers = append(appUsers, brokerUser(ServiceUser, shared))
		authUsers = append(authUsers, ServiceUser)
	}
	accounts := map[string]any{
		AppAccount:    map[string]any{"jetstream": "enabled", "users": appUsers},
		SystemAccount: map[string]any{},
	}
	if len(adminSubjects) != 0 {
		authUsers = append(authUsers, MQTT5PreviewListenerUser, MQTT5PreviewWorkerUser, MQTT5OpsUser)
		exports := make([]map[string]any, 0, len(adminSubjects))
		imports := make([]map[string]any, 0, len(adminSubjects))
		for _, subject := range adminSubjects {
			exports = append(exports, map[string]any{"service": subject, "accounts": []string{MQTT5OpsAccount}})
			imports = append(imports, map[string]any{
				"service": map[string]string{"account": MQTT5PreviewAccount, "subject": subject},
				"to":      MQTT5OpsAPIPrefix + "." + strings.TrimPrefix(subject, jsAPI),
			})
		}
		accounts[MQTT5PreviewAccount] = map[string]any{
			"jetstream": "enabled",
			"users": []map[string]any{
				brokerUser(MQTT5PreviewListenerUser, users[MQTT5PreviewAccount][MQTT5PreviewListenerUser]),
				brokerUser(MQTT5PreviewWorkerUser, users[MQTT5PreviewAccount][MQTT5PreviewWorkerUser]),
			},
			"exports": exports,
		}
		accounts[MQTT5OpsAccount] = map[string]any{
			"users":   []map[string]any{brokerUser(MQTT5OpsUser, users[MQTT5OpsAccount][MQTT5OpsUser])},
			"imports": imports,
		}
	}
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	pub, err := issuer.PublicKey()
	require.NoError(t, err)
	seed, err := issuer.Seed()
	require.NoError(t, err)
	dir := dctest.JetStreamStoreDir(t)
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(map[string]any{
		"host":           "127.0.0.1",
		"port":           -1,
		"jetstream":      map[string]string{"store_dir": dir},
		"accounts":       accounts,
		"system_account": SystemAccount,
		"authorization": map[string]any{"auth_callout": map[string]any{
			"issuer": pub, "account": AppAccount, "auth_users": authUsers,
		}},
	}))
	conf := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(conf, encoded.Bytes(), 0o600))
	opts, err := natsserver.ProcessConfigFile(conf)
	require.NoError(t, err)
	opts.NoLog, opts.NoSigs = true, true
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(20*time.Second))

	responder := mqtt5TestDial(t, srv.ClientURL(), "app-probe", "")
	_, err = responder.Subscribe(AuthCalloutRequestSubject, func(msg *nats.Msg) {
		req, err := jwt.DecodeAuthorizationRequestClaims(string(msg.Data))
		if err != nil || req.ConnectOptions.Username != "device-probe" {
			return
		}
		user := jwt.NewUserClaims(req.UserNkey)
		user.Audience = AppAccount
		user.Pub.Allow = []string{mqtt5TestSubject}
		user.Sub.Allow = []string{mqtt5TestSubject}
		deviceJWT, err := user.Encode(issuer)
		if err != nil {
			return
		}
		reply, err := EncodeAuthResponse(string(seed), req.Server.ID, req.UserNkey, deviceJWT, "")
		if err == nil {
			_ = msg.Respond([]byte(reply))
		}
	})
	require.NoError(t, err)
	require.NoError(t, responder.Flush())
	return srv
}

func mqtt5TestDial(t *testing.T, url, user, principal string) *nats.Conn {
	t.Helper()
	opts := []nats.Option{nats.UserInfo(user, user)}
	if principal != "" {
		opts = append(opts, nats.CustomInboxPrefix(messaging.InboxPrefix(principal)))
	}
	nc, err := nats.Connect(url, opts...)
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return nc
}

// requireSharedLoginOffPolicyRoute proves on the rendered broker that the retained shared login,
// whose rules are deny-only, can neither ask nor overhear the MQTT 5 policy question. An
// unrestricted APP login listens as the control: it hears its own publish, and nothing of the
// shared login's.
func requireSharedLoginOffPolicyRoute(t *testing.T, url string) {
	t.Helper()
	policy := messaging.MQTT5PolicySubject(mqtt5TestInstance)
	control := mqtt5TestDial(t, url, "app-probe", "")
	heard, err := control.SubscribeSync(policy)
	require.NoError(t, err)
	require.NoError(t, control.Flush())
	require.NoError(t, control.Publish(policy, []byte("control")))
	_, err = heard.NextMsg(2 * time.Second)
	require.NoError(t, err, "premise: the control hears the policy route")

	refused := make(chan error, 4)
	shared, err := nats.Connect(url, nats.UserInfo(ServiceUser, ServiceUser),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { refused <- err }))
	require.NoError(t, err)
	t.Cleanup(shared.Close)
	require.NoError(t, shared.Publish(policy, []byte("question")))
	_, err = shared.SubscribeSync(policy)
	require.NoError(t, err)
	require.NoError(t, shared.Flush())
	for _, verb := range []string{"Publish", "Subscription"} {
		select {
		case err := <-refused:
			require.ErrorContains(t, err, "Permissions Violation")
		case <-time.After(2 * time.Second):
			t.Fatalf("the shared login's %s on the policy route was not refused", verb)
		}
	}
	_, err = heard.NextMsg(100 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout, "the shared login's question reached the responder")
}

// TestMQTT5PolicySubjectIsUnnamedUntilThePreviewIsActive pins why the shared login's policy
// deny can wait for activation. Off, the retained shared login's deny-only rules leave the
// subject open, but no other login in the APP account may publish or subscribe it, so the
// shared login has no one to ask and no one to overhear, and the Preview-off render names no
// MQTT 5 subject. On, the shared login is denied it both ways, and only the responder subscribes.
func TestMQTT5PolicySubjectIsUnnamedUntilThePreviewIsActive(t *testing.T) {
	policy := messaging.MQTT5PolicySubject(mqtt5TestInstance)
	users, err := ServiceUsersWithSharedLogin(mqtt5TestInstance, config.NatsLoginAreas())
	require.NoError(t, err)
	app := users[AppAccount]
	shared, ok := app[ServiceUser]
	require.True(t, ok, "premise: the render retains the shared login")
	require.Nil(t, shared.Publish.Allow, "premise: the shared login is deny-only")
	require.NotContains(t, shared.Publish.Deny, policy)
	require.NotContains(t, shared.Subscribe.Deny, policy)
	for user, p := range app {
		if user == ServiceUser {
			continue
		}
		require.False(t, p.publishes(policy), "%s publishes the policy subject while the Preview is off", user)
		require.False(t, p.subscribes(policy), "%s subscribes the policy subject while the Preview is off", user)
	}

	_, err = AddMQTT5PreviewPermissions(mqtt5TestInstance, "1", users)
	require.NoError(t, err)
	shared = app[ServiceUser]
	require.Contains(t, shared.Publish.Deny, policy)
	require.Contains(t, shared.Subscribe.Deny, policy)
	for user, p := range app {
		require.False(t, p.publishes(policy), "%s publishes the policy subject; only the listener may", user)
		require.Equal(t, user == LoginUser(calloutArea), p.subscribes(policy), user)
	}
}
