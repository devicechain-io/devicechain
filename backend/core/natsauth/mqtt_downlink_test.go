// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

const (
	downlinkDeviceUser = denyTenant + ":fixture"
	downlinkPassword   = "fixture"
	downlinkMQTTArea   = "event-sources" // bootstrap's mqttPlatformPrincipal
	downlinkWait       = 5 * time.Second
)

// Use the install's generated subject grants and the module's allowed_connection_types.
// Install the callout's device grant as an MQTT-only test user to exercise the grant at the broker.
func downlinkAccounts(t *testing.T, legacy bool) (string, []string) {
	t.Helper()
	users, err := ServiceUsers(denyInstance)
	if legacy {
		users, err = ServiceUsersWithSharedLogin(denyInstance, config.NatsLoginAreas())
	}
	require.NoError(t, err)
	AddReplayPermissions(denyInstance, users, false)
	users[IdentityAccount] = map[string]Permissions{IdentityUser: {}}
	device, err := DevicePermissions(denyInstance, denyTenant, denyDevice)
	require.NoError(t, err)
	users[AppAccount][downlinkDeviceUser] = Permissions{
		Publish:   &Rules{Allow: device.Pub.Allow, Deny: device.Pub.Deny},
		Subscribe: &Rules{Allow: device.Sub.Allow, Deny: device.Sub.Deny},
	}
	accounts := map[string]any{}
	var natsOnly []string
	for account, grants := range users {
		var logins []map[string]any
		for user, grant := range grants {
			types := []string{"STANDARD"}
			switch user {
			case downlinkDeviceUser:
				types = []string{"MQTT"}
			case LoginUser(downlinkMQTTArea), ServiceUser:
				types = append(types, "MQTT")
			default:
				natsOnly = append(natsOnly, user)
			}
			logins = append(logins, map[string]any{"user": user, "password": downlinkPassword,
				"permissions": grant, "allowed_connection_types": types})
		}
		accountConfig := map[string]any{"users": logins}
		if account != SystemAccount {
			accountConfig["jetstream"] = "enabled"
		}
		accounts[account] = accountConfig
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // nats-server's parser needs literal subject wildcards.
	require.NoError(t, enc.Encode(accounts))
	return "system_account: SYS\naccounts: " + buf.String(), natsOnly
}

func TestMQTTDownlinksAcrossPersistentReconnect(t *testing.T) {
	for _, name := range []string{"fresh-install", "shared-login-control"} {
		t.Run(name, func(t *testing.T) {
			legacy := name == "shared-login-control"
			accounts, natsOnly := downlinkAccounts(t, legacy)
			srv, port := mqttPermissionBroker(t, accounts)
			address := fmt.Sprintf("tcp://127.0.0.1:%d", port)
			options := func(user, id string) *mqtt.ClientOptions {
				return mqtt.NewClientOptions().AddBroker(address).SetProtocolVersion(4).
					SetUsername(user).SetPassword(downlinkPassword).SetClientID(id).
					SetConnectTimeout(downlinkWait).SetAutoReconnect(false)
			}
			if !legacy {
				for _, user := range append(natsOnly, ServiceUser) {
					require.ErrorIs(t, mqtt.WaitTokenTimeout(mqtt.NewClient(options(user, user)).Connect(), downlinkWait),
						packets.ErrorRefusedNotAuthorised, "%s must be refused at MQTT CONNECT", user)
				}
			}

			jetStream := func(user, principal string) nats.JetStreamContext {
				t.Helper()
				nc, err := nats.Connect(srv.ClientURL(), nats.UserInfo(user, downlinkPassword),
					nats.CustomInboxPrefix(messaging.InboxPrefix(principal)))
				require.NoError(t, err)
				t.Cleanup(nc.Close)
				js, err := nc.JetStream(nats.MaxWait(downlinkWait))
				require.NoError(t, err)
				return js
			}
			admin := jetStream(AdminUser, config.NatsAdminPrincipal)
			type downlink struct {
				subject, stream string
				js              nats.JetStreamContext
			}
			topics := make(map[string]downlink)
			for suffix, writer := range map[string]string{streams.DeviceCommands: "command-delivery", streams.DeviceDesired: "device-management"} {
				subject := messaging.DeviceScopedSubject(denyInstance, denyTenant, suffix, denyDevice)
				stream := messaging.StreamName(denyInstance, suffix)
				topics[messaging.SubjectToMqttTopic(subject)] = downlink{subject, stream, jetStream(LoginUser(writer), writer)}
				_, err := admin.AddStream(&nats.StreamConfig{Name: stream, Subjects: []string{subject}})
				require.NoError(t, err)
			}

			id, err := messaging.DeviceClientID(denyInstance, denyTenant, denyDevice)
			require.NoError(t, err)
			received := make(chan mqtt.Message, 64)
			deviceOpts := options(downlinkDeviceUser, id).
				SetDefaultPublishHandler(func(_ mqtt.Client, msg mqtt.Message) { received <- msg })
			device, resumed := dctest.ConnectPersistentMQTT(t, deviceOpts)
			require.False(t, resumed)
			subscribe := func(c mqtt.Client) {
				t.Helper()
				for topic := range topics {
					require.NoError(t, messaging.SubscribeMqttConfirmed(c, topic, 1, nil, downlinkWait))
				}
			}
			subscribe(device)
			device.Disconnect(250)
			require.Eventually(t, func() bool {
				conns, err := srv.Connz(&natsserver.ConnzOptions{MQTTClient: id})
				return err == nil && len(conns.Conns) == 0
			}, downlinkWait, 10*time.Millisecond, "broker still sees the original device online")

			// The broker sends the CONNACK of a resumed session before it restores the session's
			// subscriptions, one topic after another, and a native publish in between finds no
			// subscriber and is dropped. So the test waits until the server lists each topic's
			// subscription for the client before it publishes. restored is false for a client
			// that is connected and has nothing restored, which the publishers below check.
			restored := func(client string) bool {
				conns, err := srv.Connz(&natsserver.ConnzOptions{MQTTClient: client, Subscriptions: true})
				if err != nil || len(conns.Conns) != 1 {
					return false
				}
				for _, ch := range topics {
					if !slices.Contains(conns.Conns[0].Subs, ch.subject) {
						return false
					}
				}
				return true
			}
			publishers := []string{downlinkDeviceUser, LoginUser(downlinkMQTTArea)}
			if legacy {
				publishers = append(publishers, ServiceUser)
			}
			for _, user := range publishers {
				c := mqtt.NewClient(options(user, "publisher-"+user))
				require.NoError(t, mqtt.WaitTokenTimeout(c.Connect(), downlinkWait), user)
				t.Cleanup(func() { c.Disconnect(250) })
				require.False(t, restored("publisher-"+user), "a connected client with nothing restored must not count as restored")
				for topic := range topics {
					for _, qos := range []byte{0, 1, 2} {
						for _, retain := range []bool{false, true} {
							require.NoError(t, mqtt.WaitTokenTimeout(c.Publish(topic, qos, retain, user), downlinkWait),
								"MQTT publish from %s to %s, QoS %d, retain %v", user, topic, qos, retain)
						}
					}
				}
			}
			publishNative := func(payload string) {
				t.Helper()
				for _, ch := range topics {
					_, err := ch.js.Publish(ch.subject, []byte(payload), nats.ExpectStream(ch.stream))
					require.NoError(t, err, "native %s publish to %s", payload, ch.subject)
				}
			}
			publishNative("native-offline")
			if !legacy {
				detail, err := srv.JszAccount(&natsserver.JSzOptions{Account: AppAccount, Streams: true})
				require.NoError(t, err)
				counts := make(map[string]uint64)
				for _, stream := range detail.Streams {
					counts[stream.Name] = stream.State.Msgs
				}
				require.Subset(t, counts, map[string]uint64{messaging.MqttMessageStore: 0, messaging.MqttRetainedStore: 0})
				for _, ch := range topics {
					require.EqualValues(t, 1, counts[ch.stream], "%s should contain only the acknowledged native write", ch.stream)
				}
			}

			replacement, resumed := dctest.ConnectPersistentMQTT(t, deviceOpts)
			require.True(t, resumed, "broker did not restore the persistent session for %q", id)
			payload := "native-online"
			if !legacy {
				require.Eventually(t, func() bool { return restored(id) }, downlinkWait, 5*time.Millisecond,
					"the broker never listed the restored subscriptions")
			}
			if legacy {
				subscribe(replacement) // Ask for retained values, independently of queued copies.
				payload = ServiceUser
			} else {
				publishNative(payload) // Only the restored subscriptions can receive this.
			}
			seen := make(map[string]bool, len(topics))
			deadline := time.After(downlinkWait)
			for len(seen) < len(topics) {
				select {
				case msg := <-received:
					require.Contains(t, topics, msg.Topic())
					if legacy && !msg.Retained() {
						continue // The control can also have queued copies.
					}
					require.Equal(t, payload, string(msg.Payload()), msg.Topic())
					require.Equal(t, legacy, msg.Retained(), msg.Topic())
					seen[msg.Topic()] = true
				case <-deadline:
					t.Fatalf("received downlinks on %v, want both %v", seen, topics)
				}
			}
			if !legacy {
				subscribe(replacement)
				select {
				case msg := <-received:
					t.Fatalf("unexpected downlink on %s after reconnect: %q (retain=%v)", msg.Topic(), msg.Payload(), msg.Retained())
				case <-time.After(250 * time.Millisecond):
				}
			}
		})
	}
}
