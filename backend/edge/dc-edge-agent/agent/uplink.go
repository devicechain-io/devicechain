// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"
)

// Uplink is the cloud-facing MQTT connection. The agent is a GATEWAY: it authenticates
// to the cloud broker as its own device (the gateway device's credential, through the
// broker's auth callout, with that device's plain MQTT client id) and publishes every
// local device's events in the gateway's own namespace,
// {instance}/{tenant}/gateways/{gateway}/devices/{child}/events, so the cloud's
// MQTT-gateway capture (ADR-030) ingests them with no platform-side publish path and the
// platform can check each child against the gateway's assignments.
//
// The only way to build an uplink topic is EventTopic, which takes a child token and
// nothing else: the agent cannot express a topic outside its own namespace, so the one
// failure the broker would hide (a publish outside the grant is PUBACKed and dropped,
// MQTT 3.1.1 having no way to refuse it) is not reachable from this code.
//
// Reconnect is hand-rolled with bounded backoff and paho auto-reconnect is OFF —
// the same discipline as sparkplug-ingest: the agent owns the connection lifecycle
// so a flapping WAN is not hammered and reconnect behaviour is observable rather
// than hidden inside the library.
type Uplink struct {
	broker         string // paho-normalised broker URL (tls:// → ssl://)
	instanceID     string
	tenant         string
	gateway        string // the gateway device's token (this agent's identity)
	clientID       string
	username       string
	password       string
	tlsConfig      *tls.Config
	connectTimeout time.Duration
	backoffMin     time.Duration
	backoffMax     time.Duration
	log            *slog.Logger

	// noticesTopic is the MQTT topic the platform tells this gateway about refused
	// publishes on; onNotice receives each one. Both are set before Run.
	noticesTopic string
	onNotice     func(messaging.GatewayNotice)

	// onCommand, when set (the downlink is enabled), receives each command the platform
	// routes to one of this gateway's children, with the child named by the SUBJECT the
	// broker's grant confined to this gateway. It returns true once the command is durable on
	// this box; only then is the MQTT message acknowledged to the broker. Set before Run; nil
	// leaves the uplink exactly as it was before the downlink existed.
	onCommand func(child string, payload []byte) bool
	// onLost is told that a connection ended, and report makes the agent's status report. Both are
	// set with onCommand. storeSettle is how long the platform gets to apply this process's first
	// report before the agent listens for commands.
	onLost      func()
	report      func(connected bool) ([]byte, error)
	storeSettle time.Duration
	// commandsRefused is true while the broker does not let this gateway listen for commands.
	commandsRefused atomic.Bool

	// acceptsTopic is the MQTT topic the platform tells this gateway which events it durably
	// accepted on; onAccept receives each acceptance's keys. Subscribed only when the agent
	// retires on accept (retireOnAccept): an agent that retires on PUBACK has no use for it.
	acceptsTopic   string
	onAccept       func([]string)
	retireOnAccept bool

	// connected has a value after a connect that the status report has not answered yet.
	connected chan struct{}

	// Separate bounded consumers share the gateway's confirmed subscription.
	preview    chan ota.EdgePreview
	desired    chan []byte
	listening  chan struct{}
	config     *gatewayConfig
	subscribed bool // protected by mu, for periodic sync

	callbacks sync.RWMutex

	mu     sync.RWMutex
	client mqtt.Client
	bridge *configBridge
}

// storeSettleTime is much longer than the platform normally needs to apply a report.
const storeSettleTime = 3 * time.Second

// uplinkSubscribeTimeout bounds the notices SUBSCRIBE at connect.
const uplinkSubscribeTimeout = 10 * time.Second

// NewUplink resolves an Uplink from config: TLS is selected by URL scheme, the
// password is read once from the named environment variable (a projected Secret,
// never cleartext — the edge box has no ADR-059 store), and the client id is the
// gateway device's plain client id, so it is stable across restarts.
func NewUplink(cfg config.UplinkConfiguration, instanceId string, log *slog.Logger) (*Uplink, error) {
	u, err := url.Parse(cfg.BrokerURL)
	if err != nil {
		return nil, fmt.Errorf("uplink.brokerUrl %q is not a valid URL: %w", cfg.BrokerURL, err)
	}

	// paho understands tcp:// and ssl://; normalise tls:// (which config.Validate
	// also accepts) onto ssl:// so the two schemes cannot drift.
	broker := cfg.BrokerURL
	var tlsConfig *tls.Config
	switch u.Scheme {
	case "ssl", "tls":
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		broker = "ssl://" + u.Host + u.Path
	case "tcp":
		// plaintext; no TLS config.
	default:
		return nil, fmt.Errorf("uplink.brokerUrl scheme %q unsupported (want tcp://, ssl://, or tls://)", u.Scheme)
	}

	var password string
	if cfg.PasswordEnv != "" {
		password = os.Getenv(cfg.PasswordEnv)
		if password == "" {
			return nil, fmt.Errorf("uplink.passwordEnv %q is set but that environment variable is empty (the uplink Secret was not projected)", cfg.PasswordEnv)
		}
	}

	// The plain client id of the gateway DEVICE. The broker's callout admits only the
	// authenticating device's own id, and the id is the same one that device's presence is
	// asserted under, so it is deliberately NOT discriminated per agent: two agents
	// authenticating as one gateway device would take each other's session over, which is
	// the right failure for a duplicated gateway identity.
	clientID, err := messaging.DeviceClientID(instanceId, cfg.Tenant, cfg.GatewayToken)
	if err != nil {
		return nil, fmt.Errorf("uplink identity: %w", err)
	}

	return &Uplink{
		storeSettle:    storeSettleTime,
		broker:         broker,
		instanceID:     instanceId,
		tenant:         cfg.Tenant,
		gateway:        cfg.GatewayToken,
		clientID:       clientID,
		username:       cfg.Username,
		password:       password,
		tlsConfig:      tlsConfig,
		connectTimeout: time.Duration(cfg.ConnectTimeoutSeconds) * time.Second,
		backoffMin:     time.Duration(cfg.BackoffMinSeconds) * time.Second,
		backoffMax:     time.Duration(cfg.BackoffMaxSeconds) * time.Second,
		log:            log,
		connected:      make(chan struct{}, 1),
		noticesTopic:   messaging.SubjectToMqttTopic(messaging.GatewayNoticesSubject(instanceId, cfg.Tenant, cfg.GatewayToken)),
		acceptsTopic:   messaging.SubjectToMqttTopic(messaging.GatewayAcceptsSubject(instanceId, cfg.Tenant, cfg.GatewayToken)),
		retireOnAccept: cfg.RetireOn == config.RetireOnAccept,
	}, nil
}

// EventTopic is the ONE constructor of an uplink topic. It accepts a child device token
// and builds that child's events topic inside this gateway's own namespace. It refuses
// anything that is not a plain child token (a metacharacter would escape the namespace)
// and the gateway's own token (a gateway is not its own child; the platform refuses it
// too, and refusing it here keeps it out of the cloud and lets the caller keep it).
func (up *Uplink) EventTopic(child string) (string, error) {
	return up.childTopic(child, messaging.SegmentEvents)
}

// ResponseTopic is the sibling constructor for the downlink's answers: a child's response to
// a command, in this gateway's namespace, under the same child-token discipline as EventTopic.
func (up *Uplink) ResponseTopic(child string) (string, error) {
	return up.childTopic(child, messaging.SegmentResponses)
}

// reportsTopic is the topic the agent speaks for itself on: its gateway device's own reports.
func (up *Uplink) reportsTopic() string {
	return messaging.SubjectToMqttTopic(up.instanceID + "." + up.tenant + "." + streams.DeviceReports + "." + up.gateway)
}

// childTopic is the one place a gateway-namespace topic is built.
func (up *Uplink) childTopic(child, leaf string) (string, error) {
	if err := core.ValidateToken(child); err != nil {
		return "", fmt.Errorf("not a child device token: %w", err)
	}
	if child == up.gateway {
		return "", ErrGatewayAddressedItself
	}
	return messaging.SubjectToMqttTopic(messaging.GatewayDeviceSubject(up.instanceID, up.tenant, up.gateway, child, leaf)), nil
}

// commandsFilter is the MQTT filter covering every child's commands in this gateway's
// namespace; the broker's grant (constant-size, wildcarded) is what permits it.
func (up *Uplink) commandsFilter() string {
	return messaging.SubjectToMqttTopic(messaging.GatewayLeafWildcard(up.instanceID, up.tenant, up.gateway, messaging.SegmentCommands))
}

// ErrGatewayAddressedItself is returned by EventTopic for the gateway's own token.
var ErrGatewayAddressedItself = errors.New("the gateway's own token is not a child of itself")

const (
	// mqttKeepAlive is the keep-alive stated explicitly (paho's own default).
	mqttKeepAlive = 30 * time.Second
	// mqttWriteTimeout bounds one socket write to the broker, matching outbound-connectors'
	// publish client.
	mqttWriteTimeout = 5 * time.Second
)

// clientOptions builds a fresh paho option set for one connection attempt. Auto-
// reconnect and connect-retry are OFF: this Uplink owns the reconnect loop.
func (up *Uplink) clientOptions() *mqtt.ClientOptions {
	opts := mqtt.NewClientOptions()
	opts.AddBroker(up.broker)
	opts.SetClientID(up.clientID)
	if up.username != "" {
		opts.SetUsername(up.username)
	}
	if up.password != "" {
		opts.SetPassword(up.password)
	}
	if up.tlsConfig != nil {
		opts.SetTLSConfig(up.tlsConfig)
	}
	opts.SetAutoReconnect(false)
	opts.SetConnectRetry(false)
	opts.SetConnectTimeout(up.connectTimeout)
	// Bound one socket write and state the keep-alive: the uplink is the loaded publisher,
	// and at paho's default of no write timeout a write to a dead peer blocks for good and
	// the ping timeout is never checked.
	opts.SetKeepAlive(mqttKeepAlive)
	opts.SetWriteTimeout(mqttWriteTimeout)
	opts.SetCleanSession(true)
	// KNOWN LIMIT. The session is clean on purpose: the client id is the gateway device's
	// presence identity, and a persistent session would change what the broker means by that
	// device being online. The cost is on commands: a QoS 1 delivery whose acknowledgement is
	// still withheld when the connection drops (the agent crashed between receiving it and
	// storing it) is discarded by the broker and is not redelivered. The agent then holds
	// neither the command nor a ledger entry, so nothing is actuated and nothing is said; the
	// platform sees a dispatched command that no one answered and ends it as timed out, and a
	// re-dispatch arrives as a fresh message that is accepted normally.
	// (TestWithheldAckOnCleanSessionIsNotRedelivered pins this.)
	if up.onCommand != nil {
		// A command is acknowledged to the broker only once it is durable here, so paho must
		// not acknowledge it when the handler returns.
		opts.SetAutoAckDisabled(true)
		opts.SetConnectionLostHandler(func(mqtt.Client, error) { up.onLost() })
	}
	return opts
}

// Run keeps the uplink connected until ctx is cancelled, reconnecting with bounded
// exponential backoff. It returns when ctx is done.
func (up *Uplink) Run(ctx context.Context) {
	backoff := up.backoffMin
	for {
		if err := up.connectOnce(ctx); err != nil {
			up.log.Warn("uplink connect failed", "broker", up.broker, "err", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > up.backoffMax {
				backoff = up.backoffMax
			}
			continue
		}
		up.log.Info("uplink connected", "broker", up.broker, "client_id", up.clientID)
		backoff = up.backoffMin

		// Hold the connection until it drops or ctx is cancelled.
		if up.waitUntilDisconnected(ctx) {
			return // ctx cancelled
		}
		up.log.Warn("uplink disconnected; will reconnect")
	}
}

// Paho can still call a handler after Disconnect returns. Join callbacks
// already using the local store and fence late arrivals by broker lifetime.
func (up *Uplink) during(ctx context.Context, handle mqtt.MessageHandler) mqtt.MessageHandler {
	return func(c mqtt.Client, m mqtt.Message) {
		up.callbacks.RLock()
		defer up.callbacks.RUnlock()
		if ctx.Err() == nil {
			handle(c, m)
		}
	}
}

// connectOnce attempts a single connection and, on success, records the client.
func (up *Uplink) connectOnce(ctx context.Context) error {
	client := mqtt.NewClient(up.clientOptions())
	tok := client.Connect()
	if !tok.WaitTimeout(up.connectTimeout) {
		client.Disconnect(0)
		return fmt.Errorf("connect timed out after %s", up.connectTimeout)
	}
	if err := tok.Error(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		client.Disconnect(0)
		return ctx.Err()
	}
	// The session is clean, so the notices subscription is made on EVERY connect. It is
	// confirmed (a refused subscription leaves paho's error nil): a gateway that cannot
	// hear its refusals is a gateway whose silent loss is back, so a refusal here fails
	// the connect, loudly, and the backoff retries.
	if err := messaging.SubscribeMqttConfirmed(client, up.noticesTopic, 0, up.during(ctx, up.handleNotice), uplinkSubscribeTimeout); err != nil {
		client.Disconnect(0)
		return fmt.Errorf("subscribe to gateway notices: %w (does the platform grant this gateway device its notices subject? the broker and the platform must both be upgraded before an agent uses the gateway uplink)", err)
	}
	if up.onCommand != nil {
		up.commandsRefused.Store(false)
		if err := up.reportStore(ctx, client); err != nil {
			client.Disconnect(0)
			return fmt.Errorf("report the command store: %w", err)
		}
		// QoS 1 and confirmed, for the same reason as the notices: paho reports a refused
		// subscription as success. A platform older than this agent refuses it. Telemetry comes
		// first, so the uplink stays, the status report says that commands are not taken, and the
		// next connect asks again. Any other failure leaves the answer unknown and fails the connect.
		err := messaging.SubscribeMqttConfirmed(client, up.commandsFilter(), 1, up.during(ctx, up.handleCommand), uplinkSubscribeTimeout)
		if errors.Is(err, messaging.ErrSubscriptionRefused) {
			up.commandsRefused.Store(true)
			up.log.Error("the platform does not let this agent listen for commands, so none reach its devices; events are still sent. Upgrade the platform; the agent asks again when it next connects", "err", err)
		} else if err != nil {
			client.Disconnect(0)
			return fmt.Errorf("subscribe to gateway commands: %w", err)
		}
	}
	// An agent that retires on acceptance and cannot hear acceptances would resend every event
	// forever, so a refused subscription fails the connect for the same reason the notices do.
	if up.retireOnAccept {
		if err := messaging.SubscribeMqttConfirmed(client, up.acceptsTopic, 0, up.during(ctx, up.handleAccept), uplinkSubscribeTimeout); err != nil {
			client.Disconnect(0)
			return fmt.Errorf("subscribe to gateway acceptances: %w (retireOn is %q, which needs a platform that grants and sends them: upgrade the platform, or set uplink.retireOn to %q)", err, config.RetireOnAccept, config.RetireOnPuback)
		}
	}
	up.mu.Lock()
	up.client, up.subscribed = client, false
	up.mu.Unlock()
	// Telemetry comes first: an agent that cannot hear its upgrades keeps forwarding.
	up.listen(client)
	signalOne(up.connected)
	return nil
}

// listen subscribes to the gateway's own desired messages and tells those who wait for them. It
// returns false when that is to be tried again.
func (up *Uplink) listen(client mqtt.Client) bool {
	if up.desired == nil && up.config == nil && up.preview == nil {
		return true
	}
	if err := messaging.SubscribeMqttConfirmed(client, up.desiredTopic(), 1, up.handleDesired, uplinkSubscribeTimeout); err != nil {
		up.log.Error("cannot listen for gateway desired messages, will retry", "err", err)
		return false
	}
	up.mu.Lock()
	up.subscribed = up.client == client
	up.mu.Unlock()
	signalOne(up.listening)
	if up.config != nil {
		signalOne(up.config.connected)
	}
	return true
}

// reportStore tells the platform which command store is here before the agent listens for commands.
// Until it listens a command goes back to the platform's queue; after that, one still addressed to
// another store would be refused here and end with its outcome unknown.
func (up *Uplink) reportStore(ctx context.Context, client mqtt.Client) error {
	body, err := up.report(false)
	if err != nil {
		return err
	}
	tok := client.Publish(up.reportsTopic(), 1, false, body)
	if !tok.WaitTimeout(uplinkSubscribeTimeout) {
		return errors.New("the platform did not take the status report in time")
	}
	if err := tok.Error(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(up.storeSettle):
	}
	up.storeSettle = 0 // the store does not change while the process runs
	return nil
}

func signalOne(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// waitUntilDisconnected blocks until the current client reports not-connected or
// ctx is cancelled. Returns true iff ctx was cancelled (a clean shutdown).
func (up *Uplink) waitUntilDisconnected(ctx context.Context) bool {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	// Retry on this clean connection until its wildcard SUBACK is confirmed.
	// A refusal must leave telemetry running and a success activates only once.
	pending := up.bridge != nil
	up.mu.RLock()
	deaf := !up.subscribed && (up.desired != nil || up.config != nil || up.preview != nil)
	up.mu.RUnlock()
	// A refusal can last until the platform is upgraded, so this one is asked less and less often.
	wait := time.Second
	again := time.Now().Add(wait)
	for {
		up.mu.RLock()
		c := up.client
		up.mu.RUnlock()
		if c == nil || !c.IsConnectionOpen() {
			up.clearClient(c)
			return false
		}
		if pending {
			filter := messaging.SubjectToMqttTopic(messaging.GatewayDesiredSubject(up.instanceID, up.tenant, up.gateway, "*"))
			if err := messaging.SubscribeMqttConfirmed(c, filter, 1, up.during(ctx, up.bridge.desired), uplinkSubscribeTimeout); err != nil {
				up.log.Error("cannot listen for child configuration, will retry", "err", err)
			} else {
				up.bridge.activate(c)
				pending = false
			}
		}
		if deaf && !time.Now().Before(again) {
			deaf = !up.listen(c)
			wait = min(2*wait, time.Minute)
			again = time.Now().Add(wait)
		}
		select {
		case <-ctx.Done():
			up.disconnect()
			return true
		case <-ticker.C:
		}
	}
}

// Begin starts one QoS 1 publish and returns a function that waits for its PUBACK (or the
// timeout) and reports the outcome. Several can be in flight at once: the caller bounds the
// window, and acks its spool message on that message's own PUBACK. It returns an error at
// once when the uplink is not connected.
//
// A PUBACK says the broker took the message, not that the platform accepted the event
// (MQTT 3.1.1 cannot refuse a publish). A refusal by the platform comes back as a notice.
func (up *Uplink) Begin(topic string, payload []byte) (wait func() error, err error) {
	up.mu.RLock()
	c := up.client
	up.mu.RUnlock()
	if c == nil || !c.IsConnectionOpen() {
		return nil, fmt.Errorf("uplink not connected")
	}
	tok := c.Publish(topic, 1 /* QoS 1 */, false /* not retained */, payload)
	return func() error {
		if !tok.WaitTimeout(up.connectTimeout) {
			return fmt.Errorf("publish to %q timed out", topic)
		}
		return tok.Error()
	}, nil
}

// handleNotice decodes one notice and hands it to the agent. A notice that does not decode
// is logged and dropped: it is best-effort by design and carries no payload to lose.
func (up *Uplink) handleNotice(_ mqtt.Client, m mqtt.Message) {
	var n messaging.GatewayNotice
	if err := json.Unmarshal(m.Payload(), &n); err != nil {
		up.log.Warn("gateway notice did not decode", "err", err, "topic", m.Topic())
		return
	}
	if up.onNotice != nil {
		up.onNotice(n)
	}
}

// handleCommand takes one command off the cloud broker. The child comes from the topic, never
// the body; a topic that is not this gateway's own commands shape is acknowledged and
// ignored (it can only be a broker misconfiguration, and redelivering it would help nobody).
func (up *Uplink) handleCommand(_ mqtt.Client, m mqtt.Message) {
	subject := strings.ReplaceAll(m.Topic(), "/", ".")
	gateway, child, ok := messaging.ParseGatewayChildSubject(subject, messaging.SegmentCommands)
	if !ok || gateway != up.gateway || core.ValidateToken(child) != nil {
		up.log.Warn("ignoring a command on an unexpected topic", "topic", m.Topic())
		m.Ack()
		return
	}
	if up.onCommand(child, m.Payload()) {
		m.Ack()
	}
}

// handleAccept decodes one acceptance and hands its keys to the agent. One that does not decode
// is logged and dropped: the events it named are offered again, and the platform suppresses
// the duplicates.
func (up *Uplink) handleAccept(_ mqtt.Client, m mqtt.Message) {
	var acc messaging.GatewayAccept
	if err := json.Unmarshal(m.Payload(), &acc); err != nil {
		up.log.Warn("gateway acceptance did not decode", "err", err, "topic", m.Topic())
		return
	}
	if up.onAccept != nil {
		up.onAccept(acc.AltIds)
	}
}

// Connected reports whether the uplink currently has an open connection.
func (up *Uplink) Connected() bool {
	up.mu.RLock()
	c := up.client
	up.mu.RUnlock()
	return c != nil && c.IsConnectionOpen()
}

func (up *Uplink) disconnect() {
	up.mu.Lock()
	c := up.client
	up.client = nil
	up.mu.Unlock()
	if c != nil {
		c.Disconnect(250)
	}
}

// clearClient drops a client reference that has been observed disconnected.
func (up *Uplink) clearClient(c mqtt.Client) {
	up.mu.Lock()
	if up.client == c {
		up.client = nil
	}
	up.mu.Unlock()
}
