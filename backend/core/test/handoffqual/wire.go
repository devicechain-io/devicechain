// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nuid"
)

type Site string

const (
	MQTT          Site = "mqtt"
	LwM2MLive     Site = "lwm2m-live"
	LwM2MWake     Site = "lwm2m-wake"
	SparkplugLive Site = "sparkplug-live"
	SparkplugWake Site = "sparkplug-wake"
	LPWAN         Site = "lpwan"
	HTTPPull      Site = "http-pull"
)

func (s Site) valid() bool {
	switch s {
	case MQTT, LwM2MLive, LwM2MWake, SparkplugLive, SparkplugWake, LPWAN, HTTPPull:
		return true
	default:
		return false
	}
}

// Frame identifies native wire bytes without retaining payloads or credentials.
// Status is the HTTP response status for a device pull, zero for other sites.
type Frame struct {
	Route  string
	Status int
	Digest [sha256.Size]byte
}

func Fingerprint(route string, status int, body []byte) Frame {
	return Frame{Route: route, Status: status, Digest: sha256.Sum256(body)}
}

type WireWindow struct {
	Site     Site
	Complete bool
	Frames   []Frame
}

// Broker reads what JetStream stored at CD's initial handoff. Take the cursor
// before releasing the producer, and use a retained stream and an exact device
// subject. An evicted record or a reset stream invalidates the window.
type Broker struct {
	JS              nats.JetStreamContext
	Stream, Subject string
}

type BrokerCursor struct {
	stream, subject string
	created         time.Time
	sequence        uint64
}

func (b Broker) Cursor(ctx context.Context) (BrokerCursor, error) {
	if b.JS == nil || b.Stream == "" || b.Subject == "" || strings.ContainsAny(b.Subject, "*>") {
		return BrokerCursor{}, errors.New("broker observer requires a stream and exact subject")
	}
	stream, err := b.JS.StreamNameBySubject(b.Subject, nats.Context(ctx))
	if err != nil {
		return BrokerCursor{}, err
	}
	if stream != b.Stream {
		return BrokerCursor{}, fmt.Errorf("broker subject resolved to %q, want %q", stream, b.Stream)
	}
	info, err := b.JS.StreamInfo(b.Stream, nats.Context(ctx))
	if err != nil {
		return BrokerCursor{}, err
	}
	if info.Config.Retention != nats.LimitsPolicy {
		return BrokerCursor{}, errors.New("broker observer requires limits retention")
	}
	return BrokerCursor{stream: b.Stream, subject: b.Subject, created: info.Created, sequence: info.State.LastSeq}, nil
}

func (b Broker) Read(ctx context.Context, after BrokerCursor) (WireWindow, error) {
	window := WireWindow{Site: MQTT}
	end, err := b.Cursor(ctx)
	if err != nil {
		return window, err
	}
	if after.stream != end.stream || after.subject != end.subject ||
		!after.created.Equal(end.created) || end.sequence < after.sequence {
		return window, errors.New("broker capture cursor does not match the stream")
	}
	for seq := after.sequence; seq < end.sequence; {
		seq++
		msg, err := b.JS.GetMsg(b.Stream, seq, nats.Context(ctx))
		if err != nil {
			return window, fmt.Errorf("broker capture at sequence %d: %w", seq, err)
		}
		if msg.Subject == b.Subject {
			window.Frames = append(window.Frames, Fingerprint(msg.Subject, 0, msg.Data))
		}
	}
	window.Complete = true
	return window, nil
}

// Peer records one isolated fixture's receiving endpoint. Use separate peers
// or successive windows for live and wake traffic, whose wire formats match.
// Take a window after the fixture has synchronized the endpoint with the probe.
type Peer struct {
	site   Site
	mu     sync.Mutex
	frames []Frame
	err    error
}

func NewPeer(site Site) (*Peer, error) {
	if !site.valid() || site == MQTT {
		return nil, fmt.Errorf("no receiving peer for %q", site)
	}
	return &Peer{site: site}, nil
}

func (p *Peer) record(frame Frame) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frames = append(p.frames, frame)
	return len(p.frames)
}

func (p *Peer) fail(err error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err == nil {
		p.err = err
	}
	return err
}

func (p *Peer) Read() (WireWindow, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.site == SparkplugLive || p.site == SparkplugWake {
		return WireWindow{Site: p.site}, errors.New("Sparkplug requires the subscriber's wire fence")
	}
	return p.window()
}

func (p *Peer) window() (WireWindow, error) {
	return WireWindow{Site: p.site, Complete: p.err == nil, Frames: append([]Frame(nil), p.frames...)}, p.err
}

// ReceiveCoAP runs on the registration peer after CoAP/DTLS decoding, before
// answering. Record every operation, including the individual device-info GETs.
func (p *Peer) ReceiveCoAP(code, path string, body io.Reader) error {
	if p.site != LwM2MLive && p.site != LwM2MWake {
		return p.fail(errors.New("CoAP receiver needs an LwM2M peer"))
	}
	return p.receive(code+" "+path, 0, body)
}

// subscribeTimeout bounds one SUBSCRIBE when the caller's context has no
// nearer deadline.
const subscribeTimeout = 10 * time.Second

type SparkplugCapture struct {
	peer               *Peer
	client             mqtt.Client
	fenceTopic, marker string
	fenced             <-chan struct{}
}

// SubscribeSparkplug connects a dedicated edge observer. Supply a private
// fence topic on this broker that no service or device consumes. Start the
// subscriber before triggering live dispatch or waking a parked command.
func (p *Peer) SubscribeSparkplug(ctx context.Context, options mqtt.ClientOptions, topic, fenceTopic string) (*SparkplugCapture, error) {
	if (p.site != SparkplugLive && p.site != SparkplugWake) || topic == "" ||
		fenceTopic == "" || topic == fenceTopic || strings.ContainsAny(topic+fenceTopic, "#+") {
		return nil, p.fail(errors.New("Sparkplug receiver needs a peer and exact command topic"))
	}
	options.SetAutoReconnect(false).SetConnectRetry(false).SetOrderMatters(true).SetCleanSession(true)
	options.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		p.fail(fmt.Errorf("Sparkplug subscription lost: %w", err))
	})
	client := mqtt.NewClient(&options)
	connect := client.Connect()
	select {
	case <-connect.Done():
		if err := connect.Error(); err != nil {
			return nil, p.fail(err)
		}
	case <-ctx.Done():
		client.Disconnect(0)
		return nil, p.fail(ctx.Err())
	}
	fenced := make(chan struct{})
	var fenceOnce sync.Once
	marker := nuid.Next()
	receive := func(_ mqtt.Client, msg mqtt.Message) {
		if msg.Topic() == fenceTopic {
			if !msg.Retained() && string(msg.Payload()) == marker {
				fenceOnce.Do(func() { close(fenced) })
			}
			return
		}
		if msg.Retained() {
			p.fail(errors.New("retained Sparkplug command in new capture"))
		}
		p.record(Fingerprint(msg.Topic(), 0, msg.Payload()))
	}
	// A refused filter must not read as a capture that saw no traffic. The
	// command topic comes first, so nothing is fenced before it is granted.
	for _, filter := range []string{topic, fenceTopic} {
		timeout := subscribeTimeout
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
		}
		err := ctx.Err()
		if err == nil {
			err = messaging.SubscribeMqttConfirmed(client, filter, 1, receive, timeout)
		}
		if err != nil {
			client.Disconnect(0)
			return nil, p.fail(err)
		}
	}
	return &SparkplugCapture{peer: p, client: client, fenceTopic: fenceTopic, marker: marker, fenced: fenced}, nil
}

// Finish closes one capture after dispatch has stopped at the checkpoint.
// Wait for the private marker at the ordered subscriber, so delayed command
// callbacks already queued by the broker cannot disappear from the evidence.
func (s *SparkplugCapture) Finish(ctx context.Context) (WireWindow, error) {
	defer s.Close()
	published := s.client.Publish(s.fenceTopic, 1, false, s.marker)
	select {
	case <-published.Done():
		if err := published.Error(); err != nil {
			return WireWindow{}, s.peer.fail(err)
		}
	case <-ctx.Done():
		return WireWindow{}, s.peer.fail(ctx.Err())
	}
	select {
	case <-s.fenced:
	case <-ctx.Done():
		return WireWindow{}, s.peer.fail(ctx.Err())
	}
	s.peer.mu.Lock()
	defer s.peer.mu.Unlock()
	return s.peer.window()
}

func (s *SparkplugCapture) Close() {
	s.client.Disconnect(0)
}

// ChirpStack receives real enqueue requests at a fixture network server.
// The rig should dedicate a listener to the case and configure the connector
// to use it. A 2xx reply returns a deterministic queue item for settlement.
func (p *Peer) ChirpStack(w http.ResponseWriter, r *http.Request) {
	if p.site != LPWAN || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/queue") {
		p.fail(errors.New("unexpected request at LPWAN enqueue receiver"))
		http.Error(w, "unexpected enqueue", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWireBody)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		p.fail(err)
		http.Error(w, "invalid enqueue body", http.StatusBadRequest)
		return
	}
	n := p.record(Fingerprint(r.Method+" "+r.URL.EscapedPath(), 0, body))
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, "{\"id\":\"qualification-%d\"}", n)
}

// Pull runs the device-side GET. Call again for a re-pull; each entire ordered
// response is fingerprinted separately. Use a client with redirect following
// disabled, and preserve the response status even for an empty or refused pull.
func (p *Peer) Pull(client *http.Client, req *http.Request) error {
	if p.site != HTTPPull || req.Method != http.MethodGet {
		return p.fail(errors.New("HTTP pull receiver needs a device GET"))
	}
	resp, err := client.Do(req)
	if err != nil {
		return p.fail(err)
	}
	defer resp.Body.Close()
	return p.receive(req.Method+" "+req.URL.EscapedPath(), resp.StatusCode, resp.Body)
}

const maxWireBody = 1 << 20

func (p *Peer) receive(route string, status int, body io.Reader) error {
	var data []byte
	if body != nil {
		var err error
		data, err = io.ReadAll(io.LimitReader(body, maxWireBody+1))
		if err != nil {
			return p.fail(err)
		}
		if len(data) > maxWireBody {
			return p.fail(errors.New("wire body exceeds capture limit"))
		}
	}
	p.record(Fingerprint(route, status, data))
	return nil
}
