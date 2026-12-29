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
	configRetry       = 11 * time.Second // DM's sync cooldown is ten seconds
	configLease       = 50 * time.Minute // from first send, shorter than DM's hour
	configRenew       = 30 * time.Minute
)

type configSession struct {
	route   ota.GatewayConfigRoute
	expires time.Time
}

func (s configSession) renewalDue(now time.Time) bool {
	return !now.Before(s.expires.Add(configRenew - configLease))
}

// Only reports and their admission order survive. Neither a document nor
// authority to deliver one can be recovered from this file.
type childState struct {
	Sync     []byte
	LastSync []byte // settled, for agent-initiated sessions
	Order    uint64
	Statuses [][]byte // immutable encoded reports, including their original route

	configSession
	opening           configSession
	next, retryStatus time.Time
	revision          int64
	digest            string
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
	if info != nil {
		if up.bridge != nil && info.Config.Metadata["gateway"] == up.gateway && slices.Equal(info.Config.Subjects, []string{filter}) {
			return nil
		}
		if err := js.DeleteStream(childReportStream); err != nil {
			return err
		}
	}
	if up.bridge == nil {
		return nil
	}
	_, err = js.AddStream(&nats.StreamConfig{
		Name: childReportStream, Subjects: []string{filter}, Metadata: map[string]string{"gateway": up.gateway},
		Storage: nats.FileStorage, Retention: nats.WorkQueuePolicy, Discard: nats.DiscardOld,
		MaxMsgs: maxConfigChildren, MaxBytes: maxConfigChildren * ota.MaxReportBytes,
	})
	return err
}

func (a *Agent) startChildConfig(ctx context.Context) error {
	up := a.uplink
	b := up.bridge
	b.file = "child-config-" + up.instanceID + "." + up.tenant + "." + up.gateway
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
	sub, err := a.js.Subscribe(filter, b.capture, nats.BindStream(childReportStream),
		nats.Durable(childReportStream), nats.MaxAckPending(maxConfigChildren))
	if err != nil {
		return err
	}
	if err := sub.SetPendingLimits(maxConfigChildren, maxConfigChildren*ota.MaxReportBytes); err != nil {
		return err
	}
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		defer sub.Unsubscribe()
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
	}()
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

// Commit eviction and admission together. A failed write leaves the old queue intact.
func (b *configBridge) save(child string, c childState) {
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
			return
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
		return
	}
	b.children = children
}

func (b *configBridge) capture(m *nats.Msg) {
	child, ok := messaging.ParseDeviceFromScopedSubject(m.Subject, messaging.SubjectDeviceReports)
	if _, err := b.a.uplink.childTopic(child, messaging.SegmentReports); !ok || err != nil {
		return
	}
	report, err := ota.DecodeDeviceReport(m.Data)
	if err != nil || report.Sync == nil && report.ConfigStatus == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.children[child]
	if report.Sync != nil {
		// Coalesce retries without cancelling an identical exchange. Leave
		// the current binding available for late statuses until replacement.
		if !bytes.Equal(c.Sync, m.Data) {
			c.opening = configSession{}
			c.Sync = m.Data
		}
		for _, v := range b.children {
			c.Order = max(c.Order, v.Order)
		}
		c.Order++
	} else {
		s := report.ConfigStatus
		if c.route.AssignmentID == "" || c.revision != s.Revision || c.digest != s.Digest || !time.Now().Before(c.expires) {
			return
		}
		if len(c.Statuses) >= maxChildStatuses {
			b.refuse("configuration_spool_full")
			return
		}
		wire, err := ota.EncodeGatewayReport(c.route, m.Data)
		if err != nil {
			return
		}
		c.Statuses = append(c.Statuses, wire)
	}
	b.save(child, c)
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

func (c *childState) invalidate() {
	c.configSession, c.opening = configSession{}, configSession{}
	c.next = time.Time{}
	c.revision, c.digest = 0, ""
}

func (c *childState) confirm() {
	if c.route != c.opening.route {
		c.configSession = c.opening
		c.revision, c.digest = 0, ""
	}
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
		b.mu.Lock()
		c, ok := b.children[child]
		if !ok || client != b.client {
			b.mu.Unlock()
			continue
		}
		listening := b.subscribed(child)
		if !listening {
			c.invalidate() // its next subscription needs a fresh session
		}
		now := time.Now()
		var wire []byte
		if len(c.Statuses) > 0 && !now.Before(c.retryStatus) {
			wire = c.Statuses[0]
			c.retryStatus = now.Add(configRetry)
		}
		sync := c.Sync
		if sync == nil && (c.opening.route.SessionID != "" || c.renewalDue(now)) {
			sync = c.LastSync
		}
		// The old binding is needed even between status retransmissions.
		if len(c.Statuses) == 0 && listening && sync != nil && !now.Before(c.next) {
			if c.opening.renewalDue(now) {
				report, err := ota.DecodeDeviceReport(sync)
				if err != nil || report.Sync == nil {
					b.mu.Unlock()
					continue
				}
				id := uuid.NewString()
				for id == report.Sync.SyncID {
					id = uuid.NewString()
				}
				c.opening = configSession{route: ota.GatewayConfigRoute{SessionID: id}, expires: now.Add(configLease)}
			}
			wire, err = ota.EncodeGatewayReport(c.opening.route, sync)
			if err == nil {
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
	if route == c.opening.route && !c.next.IsZero() {
		c.confirm() // a revision can arrive before the bound sync echo
	}
	if c.route.AssignmentID == "" || c.route != route || !time.Now().Before(c.expires) {
		if route.SessionID == c.route.SessionID && c.route.AssignmentID != "" && route.AssignmentID != c.route.AssignmentID {
			c.invalidate()
			b.children[child] = c
		}
		return
	}
	rev, _ := ota.DecodeConfigRevision(inner)
	if rev.Revision < c.revision || rev.Revision == c.revision && rev.Digest != c.digest {
		return
	}
	// A plain core NATS publish crosses the local MQTT gateway at QoS 0.
	// No retained flag, persistent session queue or retry of the document.
	if !b.subscribed(child) || !client.IsConnectionOpen() || !time.Now().Before(c.expires) {
		return
	}
	if b.a.nc.IsConnected() && b.a.nc.Publish(b.localDesired(child), inner) == nil {
		c.revision, c.digest = rev.Revision, rev.Digest
		b.children[child] = c
	}
}

// On desired, DM challenges with a sync whose syncId is the fresh session
// nonce. An exact echo settles a recorded or permanently refused report,
// even if the child now has a different binding.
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
	if c.opening.route.AssignmentID == "" {
		r, _ := ota.DecodeDeviceReport(body)
		if r.Sync != nil && r.Sync.SyncID == route.SessionID && r.Sync.Config.HaveRevision == 0 {
			c.opening.route = route
			c.next = time.Time{}
			b.children[child] = c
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
		b.save(child, c)
	} else {
		b.children[child] = c
	}
}
