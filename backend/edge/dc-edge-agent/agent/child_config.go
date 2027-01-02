// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
)

const (
	childReportStream = "child-config-reports"
	maxConfigChildren = 64
	maxChildStatuses  = 8
	childReportLimit  = maxChildStatuses + 1
	childReportSlots  = maxConfigChildren * childReportLimit

	// JetStream charges subject, headers and record overhead against MaxBytes.
	childReportBytes = childReportSlots * (ota.MaxReportBytes + 1024)
	configRetry      = 11 * time.Second // DM's sync cooldown is ten seconds
	configLease      = 50 * time.Minute // from first send, shorter than DM's hour
	configRenew      = 30 * time.Minute
)

type configSession struct {
	route      ota.GatewayConfigRoute
	expires    time.Time
	boundSends int
}

type delivery struct {
	Revision int64
	Digest   string
	Sent     time.Time
}

// Evidence for reports only. Never restore downlink authority or a document.
type reportSession struct {
	Route ota.GatewayConfigRoute
	Until time.Time
	Sent  []delivery
}

func (s configSession) renewalDue(now time.Time) bool {
	return !now.Before(s.expires.Add(configRenew - configLease))
}

// Older spools have no delivery evidence. A queued sync alone proves nothing.
type childState struct {
	Sync     []byte
	LastSync []byte // settled, for agent-initiated sessions
	Order    uint64
	Statuses [][]byte // immutable encoded reports, including their original route

	// Persist before the first bound send, even if its echo is lost.
	// Missing on legacy spools: wait for a child publication.
	SyncAssignment string

	Current, Previous reportSession
	DetachedAt        time.Time

	configSession
	revision          int64
	digest            string
	opening           configSession
	next, retryStatus time.Time
}

type configBridge struct {
	a       *Agent
	file    string
	refused atomic.Int64
	dropped atomic.Int64

	mu       sync.Mutex
	client   mqtt.Client
	children map[string]childState
}

func (up *Uplink) childReportsFilter() string {
	return messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceReports, "*")
}

// Like command responses, reports need a file-backed capture before the
// embedded broker starts accepting MQTT. Never replay another gateway's inbox.
func (a *Agent) ensureChildCapture(js nats.JetStreamContext) error {
	up := a.uplink
	filter := up.childReportsFilter()
	info, err := js.StreamInfo(childReportStream)
	if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
		return err
	}
	if info != nil && (info.Config.Metadata["gateway"] != up.gateway || !slices.Equal(info.Config.Subjects, []string{filter})) {
		if err := js.DeleteStream(childReportStream); err != nil {
			return err
		}
		info = nil
	}
	if up.bridge == nil {
		return nil
	}
	ensure := js.AddStream
	cfg := nats.StreamConfig{
		Name: childReportStream, Subjects: []string{filter}, Metadata: map[string]string{"gateway": up.gateway},
		Storage: nats.FileStorage, Retention: nats.WorkQueuePolicy, Discard: nats.DiscardOld,
	}
	if info != nil {
		cfg, ensure = info.Config, js.UpdateStream
	}
	cfg.MaxMsgsPerSubject = childReportLimit
	cfg.MaxMsgs, cfg.MaxBytes = childReportSlots, childReportBytes
	_, err = ensure(&cfg)
	return err
}

func (up *Uplink) childConfigFile() string {
	return "child-config-" + up.instanceID + "." + up.tenant + "." + up.gateway
}

func (a *Agent) startChildConfig(ctx context.Context) error {
	up := a.uplink
	b := up.bridge
	b.children = make(map[string]childState)
	b.client = nil
	b.file = up.childConfigFile()
	data, err := os.ReadFile(filepath.Join(a.cfg.Local.StoreDir, b.file))
	if err == nil {
		if err := json.Unmarshal(data, &b.children); err != nil {
			return err
		}
		if b.children == nil || len(b.children) > maxConfigChildren {
			return errors.New("invalid child configuration spool")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	filter := up.childReportsFilter()
	capture := func(m *nats.Msg) {
		up.callbacks.RLock()
		defer up.callbacks.RUnlock()
		if ctx.Err() == nil {
			b.capture(m)
		}
	}
	sub, err := a.js.Subscribe(filter, capture, nats.ManualAck(), nats.BindStream(childReportStream),
		nats.Durable(childReportStream), nats.MaxAckPending(maxConfigChildren))
	if err != nil {
		return err
	}
	if err := sub.SetPendingLimits(childReportSlots, childReportBytes); err != nil {
		return err
	}
	a.workers.Go(func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		// As for telemetry, nc.Close detaches without deleting the durable.
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if n, err := sub.Dropped(); err == nil {
					b.dropped.Store(int64(n))
				}
				b.retry()
			}
		}
	})
	return nil
}

func (b *configBridge) refuse(reason string) {
	b.refused.Add(1)
	if b.a.refusalLog.allow(reason, refusalLogEvery) {
		b.a.log.Warn("child configuration refused", "reason", reason)
	}
}

func (b *configBridge) localDesired(child string) string {
	up := b.a.uplink
	return messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceDesired, child)
}

func (b *configBridge) subscribed(child string) bool {
	return b.a.srv.GlobalAccount().SubscriptionInterest(b.localDesired(child))
}

// Commit eviction and admission together. Only a failed write needs redelivery.
func (b *configBridge) save(child string, c childState) bool {
	children := maps.Clone(b.children)
	if _, exists := children[child]; !exists && len(children) >= maxConfigChildren {
		var oldest string
		for id, v := range children {
			if len(v.Statuses) != 0 || b.subscribed(id) {
				continue
			}
			if oldest == "" || v.Order < children[oldest].Order {
				oldest = id
			}
		}
		if oldest == "" {
			b.refuse("configuration_children_full")
			return true
		}
		delete(children, oldest)
	}
	children[child] = c
	data, err := json.Marshal(children)
	if err == nil {
		err = writeTokenAtomic(b.a.cfg.Local.StoreDir, b.file, string(data))
	}
	if err != nil {
		b.refuse("configuration_store_error")
		return false
	}
	b.children = children
	return true
}

func (b *configBridge) capture(m *nats.Msg) {
	if b.storeReport(m) {
		_ = m.Ack()
	}
}

// Stored and finally refused reports settle. A store failure leaves the
// report pending for the durable consumer's AckWait, without a hot retry.
func (b *configBridge) storeReport(m *nats.Msg) bool {
	child, ok := messaging.ParseDeviceFromScopedSubject(m.Subject, messaging.SubjectDeviceReports)
	up := b.a.uplink
	if _, err := up.childTopic(child, messaging.SegmentReports); !ok || err != nil ||
		m.Subject != messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceReports, child) {
		b.refuse("configuration_subject")
		return true
	}
	report, err := ota.DecodeDeviceReport(m.Data)
	if err != nil || report.Sync == nil && report.ConfigStatus == nil {
		b.refuse("configuration_report")
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.children[child]
	if report.Sync != nil {
		// Coalesce retries without cancelling an identical exchange. Leave
		// the current binding available for late statuses until replacement.
		if bytes.Equal(c.Sync, m.Data) && c.SyncAssignment == ota.GatewayConfigOpen {
			return true
		}
		c.opening = configSession{}
		c.SyncAssignment = ota.GatewayConfigOpen
		c.Sync = m.Data
		c.next = time.Time{}
		for _, v := range b.children {
			c.Order = max(c.Order, v.Order)
		}
		c.Order++
	} else {
		meta, err := m.Metadata()
		if err != nil || meta.Stream != childReportStream {
			b.refuse("configuration_metadata")
			return true
		}
		// Redelivery keeps the original broker timestamp. During a detach
		// only pre-detach publications qualify. A returning subscriber can
		// report its own exact delivery without reopening the old downlink.
		if !c.DetachedAt.IsZero() && meta.Timestamp.After(c.DetachedAt) && !b.subscribed(child) {
			b.refuse("configuration_detached")
			return true
		}
		route := c.reportRoute(report.ConfigStatus, meta.Timestamp)
		if route.AssignmentID == "" {
			b.refuse("configuration_unmatched")
			return true
		}
		if len(c.Statuses) >= maxChildStatuses {
			b.refuse("configuration_spool_full")
			return true
		}
		wire, err := ota.EncodeGatewayReport(route, m.Data)
		if err != nil {
			b.refuse("configuration_encoding")
			return true
		}
		c.Statuses = append(c.Statuses, wire)
	}
	return b.save(child, c)
}

// The client pointer identifies one clean MQTT connection. Only a confirmed
// wildcard SUBACK installs it. Stale callbacks cannot grant a new link access.
func (b *configBridge) activate(client mqtt.Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.client = client
	for id, c := range b.children {
		c.invalidate()
		c.retryStatus = time.Time{}
		b.children[id] = c
	}
}

// Pick the newest exact delivery as of the original publication. A sync
// never transfers evidence to another assignment, even on a live renewal.
func (c *childState) reportRoute(s *ota.ConfigStatusReport, published time.Time) ota.GatewayConfigRoute {
	for _, session := range []*reportSession{&c.Current, &c.Previous} {
		// A replay after a crash can come long after the lease that covered it.
		if !published.Before(session.Until) {
			continue
		}
		for _, d := range session.Sent {
			if d.Revision == s.Revision && d.Digest == s.Digest && !published.Before(d.Sent) {
				return session.Route
			}
		}
	}
	return ota.GatewayConfigRoute{}
}

func (c *childState) invalidate() {
	c.configSession, c.revision, c.digest = configSession{}, 0, ""
	c.opening = configSession{}
	c.next = time.Time{}
}

func (c *childState) confirm() {
	// A live renewal may confirm without another document.
	if !time.Now().Before(c.expires) {
		c.revision, c.digest = 0, ""
	}
	c.configSession = c.opening
	if c.Current.Route != c.route {
		c.Previous = c.Current
		// DM keeps a confirmed route for one hour from establishment.
		c.Current = reportSession{Route: c.route, Until: c.expires.Add(time.Hour - configLease)}
		c.DetachedAt = time.Time{} // only a returned subscriber gets here
	}
}

// syncDue returns the sync to send now, or nil.
func (c *childState) syncDue(now time.Time, listening bool) []byte {
	// The old binding is needed even between status retransmissions.
	if len(c.Statuses) != 0 || !listening || c.SyncAssignment == "" || now.Before(c.next) {
		return nil
	}
	if c.Sync == nil && (c.opening.route.SessionID != "" || c.renewalDue(now)) {
		return c.LastSync
	}
	return c.Sync
}

// drained says that every report the child published is in the spool or
// refused. Capture acknowledges, and so removes, a report only after that.
func (b *configBridge) drained(child string) bool {
	up := b.a.uplink
	subject := messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceReports, child)
	info, err := b.a.js.StreamInfo(childReportStream, &nats.StreamInfoRequest{SubjectsFilter: subject})
	return err == nil && info.State.Subjects[subject] == 0
}

func (b *configBridge) retry() {
	b.mu.Lock()
	client := b.client
	if client == nil || !client.IsConnectionOpen() {
		b.mu.Unlock()
		return
	}
	children := slices.Collect(maps.Keys(b.children))
	b.mu.Unlock()
	up := b.a.uplink
	for _, child := range children {
		topic, err := up.childTopic(child, messaging.SegmentReports)
		if err != nil {
			continue
		}
		// A new session replaces the route of an expired one. Ask before
		// reading the spool, so that no waiting report can be missed.
		b.mu.Lock()
		c := b.children[child]
		b.mu.Unlock()
		drained := c.syncDue(time.Now(), b.subscribed(child)) != nil && b.drained(child)
		b.mu.Lock()
		c, ok := b.children[child]
		if !ok || client != b.client {
			b.mu.Unlock()
			continue
		}
		listening := b.subscribed(child)
		now := time.Now()
		if !listening {
			if c.revision != 0 {
				c.DetachedAt = now
			}
			c.invalidate()
		}
		var wire []byte
		if len(c.Statuses) > 0 && !now.Before(c.retryStatus) {
			wire = c.Statuses[0]
			c.retryStatus = now.Add(configRetry)
		}
		if sync := c.syncDue(now, listening); sync != nil && drained {
			// A refused bound sync is silent. After three unanswered sends,
			// rotate the nonce but keep the same assignment constraint.
			if c.opening.boundSends >= 3 || c.opening.renewalDue(now) {
				report, err := ota.DecodeDeviceReport(sync)
				if err != nil || report.Sync == nil {
					b.mu.Unlock()
					continue
				}
				id := uuid.NewString()
				for id == report.Sync.SyncID {
					id = uuid.NewString()
				}
				c.opening = configSession{
					route:   ota.GatewayConfigRoute{SessionID: id, AssignmentID: c.SyncAssignment},
					expires: now.Add(configLease),
				}
			}
			wire, err = ota.EncodeGatewayReport(c.opening.route, sync)
			if err == nil {
				if !c.opening.route.OpensSession() {
					c.opening.boundSends++
				}
				c.next = now.Add(configRetry)
			}
		}
		b.children[child] = c
		b.mu.Unlock()
		if wire != nil {
			if !client.IsConnectionOpen() {
				return
			}
			tok := client.Publish(topic, 1, false, wire)
			if !tok.WaitTimeout(mqttWriteTimeout) || tok.Error() != nil {
				return
			}
			// PUBACK proves transport only. Retirement happens in receive.
		}
	}
}

func (b *configBridge) desired(client mqtt.Client, m mqtt.Message) {
	defer m.Ack()
	if m.Retained() {
		return
	}
	up := b.a.uplink
	subject := strings.ReplaceAll(m.Topic(), "/", ".")
	_, child, ok := messaging.ParseGatewayChildSubject(subject, messaging.SegmentDesired)
	if !ok || !messaging.MatchesGatewayDesiredSubject(subject, up.instanceID, up.tenant, up.gateway, child) ||
		m.Topic() != messaging.SubjectToMqttTopic(subject) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if client != b.client || !client.IsConnectionOpen() {
		return
	}
	c := b.children[child]
	wire := m.Payload()
	route, inner, err := ota.DecodeGatewayDesired(wire)
	if err != nil {
		b.receive(child, c, wire)
		return
	}
	route.AttemptID = ""
	if route == c.opening.route && !route.OpensSession() && !c.next.IsZero() {
		c.confirm() // a revision can arrive before the bound sync echo
	}
	if c.route.AssignmentID == "" || c.route != route || !time.Now().Before(c.expires) {
		if route.SessionID == c.route.SessionID && c.route.AssignmentID != "" && route.AssignmentID != c.route.AssignmentID {
			c.invalidate()
			c.Current, c.Previous = reportSession{}, reportSession{}
			b.children[child] = c
			b.save(child, c)
		}
		return
	}
	rev, _ := ota.DecodeConfigRevision(inner)
	if rev.Revision < c.revision || rev.Revision == c.revision && rev.Digest != c.digest {
		return
	}
	if !b.a.nc.IsConnected() || !b.subscribed(child) || !client.IsConnectionOpen() || !time.Now().Before(c.expires) {
		return
	}
	// Checkpoint before the child can answer. A receipt alone never reports
	// success or suppresses a repeat publish of this revision.
	if len(c.Current.Sent) == 0 || c.Current.Sent[0].Revision != rev.Revision {
		c.revision, c.digest = rev.Revision, rev.Digest
		sent := c.Current.Sent
		c.Current.Sent = append([]delivery{{rev.Revision, rev.Digest, time.Now()}}, c.Current.Sent...)
		if len(c.Current.Sent) > maxChildStatuses {
			c.Current.Sent = c.Current.Sent[:maxChildStatuses]
		}
		if !b.save(child, c) {
			// No receipt, but a delayed older revision must still be refused.
			c.Current.Sent = sent
			b.children[child] = c
			return
		}
	}
	// Recheck after disk I/O. Plain core NATS crosses local MQTT at QoS 0.
	if b.subscribed(child) && client.IsConnectionOpen() && time.Now().Before(c.expires) {
		_ = b.a.nc.Publish(b.localDesired(child), inner)
	}
}

// On desired, DM challenges with a sync whose syncId is the fresh session
// nonce. Only a successful bound sync is echoed. An exact status echo
// settles a recorded or permanently refused status even after a rebind.
func (b *configBridge) receive(child string, c childState, wire []byte) {
	if len(c.Statuses) != 0 && bytes.Equal(c.Statuses[0], wire) {
		c.Statuses = c.Statuses[1:]
		c.retryStatus = time.Time{}
		b.save(child, c)
		return
	}
	route, body, err := ota.DecodeGatewayReport(wire)
	if err != nil || route.AssignmentID == "" || route.SessionID != c.opening.route.SessionID || !time.Now().Before(c.opening.expires) {
		return
	}
	if c.opening.route.OpensSession() {
		r, _ := ota.DecodeDeviceReport(body)
		if !route.OpensSession() && r.Sync != nil && r.Sync.SyncID == route.SessionID && r.Sync.Config.HaveRevision == 0 {
			c.opening.route = route
			c.SyncAssignment = ota.GatewayConfigRenew + route.AssignmentID
			c.next = time.Time{}
			b.save(child, c)
		}
		return
	}
	// The challenge clears next. Only sending the bound sync sets it
	// again, and changing the child sync cancels that opening.
	sync := c.Sync
	if sync == nil {
		sync = c.LastSync
	}
	want, err := ota.EncodeGatewayReport(c.opening.route, sync)
	if err != nil || c.next.IsZero() || !bytes.Equal(wire, want) {
		return
	}
	c.confirm()
	c.opening, c.next = configSession{}, time.Time{}
	if c.Sync != nil {
		c.LastSync, c.Sync = c.Sync, nil
	}
	b.save(child, c)
}
