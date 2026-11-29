// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package brokerprobe answers one question for an area that must never hold a broker
// credential: would the broker let an anonymous client in?
//
// An area-bound area (IL-S2b) talks to the platform only through user-management and
// device-management, and its whole safety argument rests on the broker refusing a
// connection that presents nothing. That is a property of the broker's configuration,
// not of this process, so nothing the area does at startup can establish it once and
// for all: broker auth can be switched off under a running pod. The probe re-asks the
// question on the wire, with no credential of any kind, and the Watcher keeps the
// answer fresh.
//
// The probe has exactly three answers, and only one of them is a failure:
//
//   - Refused: the broker said "authorization violation" after CONNECT. The boundary
//     is held, and this is the answer a correctly configured instance gives.
//   - Open: CONNECT was accepted and PING was answered with PONG. An anonymous client
//     is in; the boundary is NOT held.
//   - Unreachable: anything else — a dial or DNS failure, a refused port, a TLS
//     failure, a timeout, a callout that never answers, any other -ERR. An anonymous
//     client from this pod cannot use the broker either, so the boundary is held for
//     now; under an enforcing egress policy this is the steady state.
//
// 🔴 UNREACHABLE IS AN ANSWER, NOT AN ABSTENTION. What "cannot decide" means here is
// that no answer exists: no probe has completed, the last one is older than three
// intervals, or the probe panicked. Those are what the Watcher reports as NOT held.
//
// Scope: one endpoint, infrastructure.nats.hostname:port. Shard groups are placement
// inside one broker cluster today. A second broker endpoint added later must be added
// here too.
package brokerprobe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/nats-io/nats.go"
)

// Result is one probe's classification.
type Result string

const (
	// Refused is an explicit broker authorization error after CONNECT.
	Refused Result = "refused"
	// Open is CONNECT accepted and PONG received: an anonymous client got in.
	Open Result = "open"
	// Unreachable is every other outcome, including dial, DNS, TLS and timeout failures.
	Unreachable Result = "unreachable"
)

// Results are every Result, in the order the metric pre-seeds them.
var Results = []Result{Open, Refused, Unreachable}

// DefaultTimeout bounds one probe: the dial, the TLS handshake and the wait for the
// broker's answer to CONNECT.
const DefaultTimeout = 3 * time.Second

// connectionName is the client name the probe announces in CONNECT, so a broker
// operator reading connection logs can tell the probe from a real client. It is not a
// credential and the broker does not authenticate on it.
const connectionName = "devicechain-broker-probe"

// Probe dials one broker endpoint anonymously and classifies the answer.
type Probe struct {
	url string
	// tls is nil for a plaintext broker. Classify hands nats.go a clone, because
	// nats.go writes into the tls.Config it is given.
	tls     *tls.Config
	timeout time.Duration
}

// New builds a probe for the broker endpoint in cfg, dialling over TLS and verifying
// the server against cfg's CA when cfg enables TLS.
//
// It refuses a configuration it cannot probe faithfully — no hostname, no port, TLS
// enabled with no usable CA — rather than probing something else: a probe that dialled
// plaintext because the CA did not parse would be answering a different question.
//
// Nothing in cfg.Auth is read. The probe is anonymous by construction, not by
// filtering: no user, password, token, JWT, nkey or credentials file is ever set.
func New(cfg config.NatsConfiguration) (*Probe, error) {
	if cfg.Hostname == "" {
		return nil, errors.New("brokerprobe: infrastructure.nats.hostname is empty")
	}
	if cfg.Port == 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("brokerprobe: infrastructure.nats.port %d is not a TCP port", cfg.Port)
	}
	tlsConfig, err := cfg.TLSConfig(cfg.Hostname)
	if err != nil {
		return nil, fmt.Errorf("brokerprobe: %w", err)
	}
	p := &Probe{
		url:     "nats://" + net.JoinHostPort(cfg.Hostname, strconv.FormatUint(uint64(cfg.Port), 10)),
		timeout: DefaultTimeout,
	}
	p.tls = tlsConfig
	return p, nil
}

// Classify makes one anonymous connection and returns its classification. The
// connection is closed as soon as it is classified. It never returns anything outside
// Results.
func (p *Probe) Classify(ctx context.Context) Result {
	opts := []nats.Option{
		nats.Name(connectionName),
		nats.Timeout(p.timeout),
		nats.SetCustomDialer(&contextDialer{ctx: ctx, timeout: p.timeout}),
		// One attempt, one endpoint. Without these a classified connection could
		// linger reconnecting, or wander to a server the first one advertised.
		nats.NoReconnect(),
		nats.IgnoreDiscoveredServers(),
		nats.DontRandomize(),
		nats.NoCallbacksAfterClientClose(),
		// The probe reports through its Result; nats.go's default handler would log
		// to stderr in a format no one parses.
		nats.ErrorHandler(func(*nats.Conn, *nats.Subscription, error) {}),
	}
	if p.tls != nil {
		opts = append(opts, nats.Secure(p.tls.Clone()))
	}
	nc, err := nats.Connect(p.url, opts...)
	return classify(nc, err)
}

// classify maps what nats.Connect returned to a Result.
//
// Open needs a positive proof — no error AND a connection whose status is CONNECTED —
// because nats.go can return a nil error before it has connected (with
// RetryOnFailedConnect). Refused needs the broker's own authorization violation.
// Everything else is Unreachable.
func classify(nc *nats.Conn, err error) Result {
	if nc != nil {
		defer nc.Close()
	}
	if err != nil {
		if errors.Is(err, nats.ErrAuthorization) {
			return Refused
		}
		return Unreachable
	}
	if nc != nil && nc.IsConnected() {
		return Open
	}
	return Unreachable
}

// contextDialer dials with the probe's timeout and the caller's context, so a probe
// started during shutdown does not hold the shutdown up for a full dial.
type contextDialer struct {
	ctx     context.Context
	timeout time.Duration
}

func (d *contextDialer) Dial(network, address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: d.timeout}
	return dialer.DialContext(d.ctx, network, address)
}
