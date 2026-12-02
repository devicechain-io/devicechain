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
// The probe has four answers, and two of them hold the boundary:
//
//   - Refused: the broker said "authorization violation" after CONNECT. The boundary
//     is held, and this is the answer a correctly configured instance gives.
//   - Unreachable: the network denied the TCP connection — the name did not resolve,
//     the port refused, there was no route to the host or network, or the dial ran out
//     of time. The broker never spoke, so an anonymous client from this pod cannot
//     reach it either; under an enforcing egress policy this is the steady state, and
//     it holds the boundary. Only those recognised denials count: a dial that failed
//     for a local reason (out of file descriptors, out of buffers) or for a reason not
//     recognised says nothing about the network, and is Inconclusive.
//   - Open: CONNECT was accepted and PING was answered with PONG. An anonymous client
//     is in; the boundary is NOT held.
//   - Inconclusive: the dial failed for a reason that is not a recognised network
//     denial, or a TCP connection was made and then the exchange failed for any
//     reason other than an authorization violation — a TLS mismatch in either
//     direction, a certificate that does not verify, a failed handshake, any other
//     -ERR, a broker or callout that never answers. That says nothing about whether
//     ANOTHER client, with another transport or no certificate check, would get in, so
//     it does NOT hold the boundary.
//
// 🔴 ONCE THE SOCKET IS UP, ONLY THE BROKER'S OWN REFUSAL IS EVIDENCE. A probe that
// classed a TLS failure as unreachable would read as held against a broker whose TLS
// and authentication had both been switched off.
//
// Beyond Inconclusive, "cannot decide" means no answer exists: no probe has completed,
// the last one is older than three intervals, the probe panicked, or it was cut short.
// The Watcher reports all of those as NOT held.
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
	"net/url"
	"regexp"
	"strconv"
	"sync/atomic"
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
	// Unreachable is a recognised network denial of the TCP connection: DNS, refused
	// port, no route, dial timeout.
	Unreachable Result = "unreachable"
	// Inconclusive is every other failure: an unrecognised or local dial failure, or
	// anything after the TCP connection was made other than an authorization violation.
	Inconclusive Result = "inconclusive"
)

// Results are every Result, in the order the metric pre-seeds them.
var Results = []Result{Open, Refused, Unreachable, Inconclusive}

// DefaultTimeout bounds one probe as a whole: name resolution, the dial, the TLS
// handshake and the wait for the broker's answer to CONNECT share this one budget.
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
	// via, when set, is the address the TCP connection is made to in place of the one the
	// URL names. The URL's host still decides the TLS server name.
	via string
}

// hostnamePattern is a DNS name: dot-separated labels of letters, digits and inner
// hyphens. An IP literal is checked separately.
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)

// validHost reports whether h is one IP literal or one DNS name — nothing a URL parser
// could read as user information, a path, a port or a list of servers.
func validHost(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	return len(h) <= 253 && hostnamePattern.MatchString(h)
}

// New builds a probe for the broker endpoint in cfg, dialling over TLS and verifying
// the server against cfg's CA when cfg enables TLS.
//
// It refuses a configuration it cannot probe faithfully — a hostname that is not one IP
// literal or DNS name, no port, TLS enabled with no usable CA — rather than probing
// something else: a probe that dialled plaintext because the CA did not parse would be
// answering a different question.
//
// 🔴 THE HOSTNAME CHECK IS PART OF KEEPING THE PROBE ANONYMOUS. nats.go reads
// credentials from a URL's user information, so a hostname of "secret@nats" would make
// the probe present the token "secret". The URL is also built structurally, never by
// concatenation.
//
// Nothing in cfg.Auth is read. No user, password, token, JWT, nkey or credentials file
// is ever set.
func New(cfg config.NatsConfiguration) (*Probe, error) {
	if !validHost(cfg.Hostname) {
		return nil, fmt.Errorf("brokerprobe: infrastructure.nats.hostname %q is not one IP address or DNS name", cfg.Hostname)
	}
	if cfg.Port == 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("brokerprobe: infrastructure.nats.port %d is not a TCP port", cfg.Port)
	}
	tlsConfig, err := cfg.TLSConfig(cfg.Hostname)
	if err != nil {
		return nil, fmt.Errorf("brokerprobe: %w", err)
	}
	endpoint := url.URL{Scheme: "nats", Host: net.JoinHostPort(cfg.Hostname, strconv.FormatUint(uint64(cfg.Port), 10))}
	return &Probe{url: endpoint.String(), tls: tlsConfig, timeout: DefaultTimeout}, nil
}

// NewVia is New for a caller that reaches the broker through a tunnel: the TCP connection goes to
// dialAddr (host:port), while the URL, and so the TLS server name the certificate is verified
// against, stays cfg's hostname. Pointing New at the tunnel's loopback address instead would make a
// TLS instance fail verification against "127.0.0.1", and the fix that suggests itself, skipping
// verification, would change the question the probe answers.
func NewVia(cfg config.NatsConfiguration, dialAddr string) (*Probe, error) {
	if _, port, err := net.SplitHostPort(dialAddr); err != nil || port == "" {
		return nil, fmt.Errorf("brokerprobe: dial address %q is not host:port", dialAddr)
	}
	p, err := New(cfg)
	if err != nil {
		return nil, err
	}
	p.via = dialAddr
	return p, nil
}

// Classify makes one anonymous connection and returns its classification. The
// connection is closed as soon as it is classified. It never returns anything outside
// Results, and it returns within the probe's timeout or when ctx is done, whichever
// comes first.
func (p *Probe) Classify(ctx context.Context) Result {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	dialer := &boundedDialer{ctx: ctx, via: p.via}
	opts := []nats.Option{
		nats.Name(connectionName),
		nats.Timeout(p.timeout),
		nats.SetCustomDialer(dialer),
		// nats.go otherwise resolves the name itself, before calling the dialer and
		// outside both the context and the timeout. The dialer resolves it instead.
		nats.SkipHostLookup(),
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
	if nc != nil {
		nc.Close()
	}
	return classify(err, dialer.connected.Load(), dialer.failure())
}

// classify maps what nats.Connect returned, whether a TCP connection was ever made,
// and the dial's own error when it failed, to a Result. The dial error is kept apart
// because nats.go replaces a refused connection with "no servers available".
//
// A nil error is Open. With reconnect and retry-on-failed-connect both off, nats.go
// returns nil only after the broker answered PING with PONG, so admission has
// happened; a connection that closed a moment later does not undo that.
func classify(err error, connected bool, dialErr error) Result {
	switch {
	case err == nil:
		return Open
	case errors.Is(err, nats.ErrAuthorization):
		return Refused
	case !connected && networkDenied(dialErr):
		return Unreachable
	default:
		return Inconclusive
	}
}

// networkDenied reports whether a dial error is the network refusing the connection,
// as opposed to this process failing to make one. Anything not recognised is not.
func networkDenied(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsNotFound || dnsErr.IsTemporary || dnsErr.IsTimeout
	}
	for _, errno := range deniedErrnos {
		if errors.Is(err, errno) {
			return true
		}
	}
	// A dial that ran out of time. Timeout(), never Temporary(): EMFILE and ENOBUFS
	// report Temporary, and they are this process's failure, not the network's.
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// boundedDialer dials inside the probe's context and records whether a TCP connection
// was made. Once one is, the context's end closes it: nats.go sets a fresh deadline for
// each step of the handshake, so without this the steps would not share one budget,
// and a cancelled probe would keep waiting.
type boundedDialer struct {
	ctx       context.Context
	via       string
	connected atomic.Bool
	dialErr   atomic.Pointer[error]
}

// failure is the dial's error, or nil if it did not fail (or never ran).
func (d *boundedDialer) failure() error {
	if e := d.dialErr.Load(); e != nil {
		return *e
	}
	return nil
}

func (d *boundedDialer) Dial(network, address string) (net.Conn, error) {
	var dialer net.Dialer
	if d.via != "" {
		address = d.via
	}
	conn, err := dialer.DialContext(d.ctx, network, address)
	if err != nil {
		d.dialErr.Store(&err)
		return nil, err
	}
	d.connected.Store(true)
	context.AfterFunc(d.ctx, func() { _ = conn.Close() })
	return conn, nil
}
