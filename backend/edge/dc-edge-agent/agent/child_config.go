// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	maxConfigChildren = 64
	maxChildStatuses  = 8
	configRetry       = 11 * time.Second // DM's sync cooldown is ten seconds
	configLease       = 45 * time.Second // shorter than DM's minute, measured from first send
)

// Only uncommitted reports survive. In particular, neither a document nor
// authority to deliver one can be recovered from this file.
type childState struct {
	Sync     []byte
	Statuses [][]byte // immutable encoded reports, including their original route

	route         ota.GatewayConfigRoute
	expires, next time.Time
	retryStatus   time.Time
	revision      int64
	digest        string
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
	filter := messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceReports, "*")
	sub, err := a.nc.Subscribe(filter, b.capture)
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

// Serialize admission and retirement. Restore the old queue on a failed disk write.
func (b *configBridge) save(child string, c childState) {
	old, exists := b.children[child]
	b.children[child] = c
	if len(c.Sync) == 0 && len(c.Statuses) == 0 && c.route.SessionID == "" {
		delete(b.children, child)
	}
	data, err := json.Marshal(b.children)
	if err == nil {
		err = writeTokenAtomic(b.a.cfg.Local.StoreDir, b.file, string(data))
	}
	if err != nil {
		if exists {
			b.children[child] = old
		} else {
			delete(b.children, child)
		}
		b.refuse("configuration_store_error")
	}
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
	c, exists := b.children[child]
	if !exists && len(b.children) >= maxConfigChildren {
		b.refuse("configuration_children_full")
		return
	}
	if report.Sync != nil {
		c = childState{Sync: m.Data, Statuses: c.Statuses, next: c.next, retryStatus: c.retryStatus}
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
		b.children[id] = c
	}
}

func (c *childState) invalidate() {
	*c = childState{Sync: c.Sync, Statuses: c.Statuses, next: c.next, retryStatus: c.retryStatus}
}

func (b *configBridge) retry() {
	b.mu.Lock()
	client := b.client
	if client == nil || !client.IsConnectionOpen() {
		b.mu.Unlock()
		return
	}
	out := make(map[string][][]byte)
	up := b.a.uplink
	now := time.Now()
	for child, c := range b.children {
		topic, err := up.childTopic(child, messaging.SegmentReports)
		if err != nil {
			continue
		}
		if !now.Before(c.expires) {
			c.invalidate()
			if len(c.Statuses) == 0 && c.Sync == nil {
				delete(b.children, child)
				continue
			}
		}
		if c.Sync != nil && !now.Before(c.next) {
			if c.route.SessionID == "" {
				c.route.SessionID = uuid.NewString()
				c.expires = now.Add(configLease)
			}
			wire, err := ota.EncodeGatewayReport(c.route, c.Sync)
			if err == nil {
				out[topic] = append(out[topic], wire)
			}
			c.next = now.Add(configRetry)
		}
		if len(c.Statuses) > 0 && !now.Before(c.retryStatus) {
			out[topic] = append(out[topic], c.Statuses[0])
			c.retryStatus = now.Add(configRetry)
		}
		b.children[child] = c
	}
	b.mu.Unlock()

	for topic, batch := range out {
		for _, wire := range batch {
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
	local := messaging.DeviceScopedSubject(up.instanceID, up.tenant, messaging.SubjectDeviceDesired, child)
	if !b.a.srv.GlobalAccount().SubscriptionInterest(local) || !client.IsConnectionOpen() || !time.Now().Before(c.expires) {
		return
	}
	if b.a.nc.IsConnected() && b.a.nc.Publish(local, inner) == nil {
		c.revision, c.digest = rev.Revision, rev.Digest
		b.children[child] = c
	}
}

// On desired, DM challenges with a sync whose syncId is the fresh session
// nonce. The bound original sync goes back. Only an exact post-commit echo
// retires a report, even if the child now has a different binding.
func (b *configBridge) receive(child string, c childState, wire []byte) {
	if len(c.Statuses) != 0 && bytes.Equal(c.Statuses[0], wire) {
		c.Statuses = c.Statuses[1:]
		c.retryStatus = time.Time{}
		b.save(child, c)
		return
	}
	route, body, err := ota.DecodeGatewayReport(wire)
	if err != nil || route.AssignmentID == "" || route.SessionID != c.route.SessionID || !time.Now().Before(c.expires) {
		return
	}
	if c.route.AssignmentID != "" && route != c.route {
		c.invalidate()
		b.children[child] = c
		return
	}
	if c.Sync == nil {
		return
	}
	if c.route == route && bytes.Equal(body, c.Sync) {
		c.Sync = nil
		b.save(child, c)
		return
	}
	r, _ := ota.DecodeDeviceReport(body)
	if r.Sync != nil && c.route.AssignmentID == "" && r.Sync.SyncID == route.SessionID && !bytes.Equal(body, c.Sync) {
		c.route = route
		c.next = time.Time{}
		b.children[child] = c
	}
}
