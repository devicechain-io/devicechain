// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-edge-agent/industrial"
	"github.com/devicechain-io/dc-microservice/ota"
)

const (
	gatewayFile = "gateway-config"
	// While this file exists in the store directory, no equipment is read.
	industrialStopFile = "industrial-reads.stop"

	// A site keeps reading its last accepted plan this long after the platform last sent it.
	planLease = 24 * time.Hour
	// How often the time used so far is written down.
	leaseCharge = 10 * time.Minute
)

// Last fences even a rejected revision. Only a successful replacement changes
// Accepted, so a rejected document (which might contain secrets) never lands.
type gatewayState struct {
	Owner    string
	Last     ota.ConfigStatusReport
	Accepted ota.ConfigRevision

	// Renewed is when the platform last sent the accepted revision. Used is how much of the lease
	// has been spent since, counted while running and charged ahead, so that a box whose clock
	// starts in the past after a power cut cannot read for ever.
	Renewed time.Time
	Used    time.Duration
}

type gatewayConfig struct {
	dir, owner string
	inbox      chan []byte
	connected  chan struct{}
	send       func([]byte) error
	reads      *industrial.Supervisor
	log        *slog.Logger
	state      gatewayState
	blocked    bool
	// unrunnable is why the stored accepted plan did not pass at this start: the agent or the
	// site's own settings changed since it was accepted.
	unrunnable string
	have       atomic.Int64
}

// Cover identity, revision and outcome as well as the document, so even a
// syntactically valid bit flip fails closed. The sum is over the stored bytes, not
// over what this version would write: a later or earlier agent may know other fields.
func (s gatewayState) record() string {
	data, _ := json.Marshal(s)
	return gatewaySum(data) + "\n" + string(data)
}

func gatewaySum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (c *gatewayConfig) load() error {
	data, err := os.ReadFile(filepath.Join(c.dir, gatewayFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var s gatewayState
	sum, payload, _ := bytes.Cut(data, []byte("\n"))
	payload = bytes.TrimSuffix(payload, []byte("\n"))
	if err != nil || string(sum) != gatewaySum(payload) || json.Unmarshal(payload, &s) != nil || s.Owner != c.owner ||
		s.Last.Validate() != nil || s.Last.Status == ota.ConfigReceived {
		c.blocked = true
		return errors.New("gateway configuration store damaged, unreadable or owned by another gateway")
	}
	c.state = s
	c.have.Store(s.Accepted.Revision)
	return nil
}

// judge finds the reading plan in a document and says why it cannot run here, if it cannot.
func (c *gatewayConfig) judge(document string) (*industrial.Plan, string) {
	const invalid = "invalid configuration document"
	data := []byte(document)
	if !json.Valid(data) {
		return nil, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if first, _ := dec.Token(); first != json.Delim('{') {
		return nil, invalid
	}
	var plan json.RawMessage
	for dec.More() {
		key, _ := dec.Token()
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, invalid
		}
		if key == "industrialReadsV1" {
			if plan != nil {
				return nil, invalid
			}
			plan = value
		}
	}
	parsed, err := c.reads.Judge(plan)
	if err != nil {
		return nil, err.Error()
	}
	return parsed, ""
}

// resume starts the stored plan again, before the platform can be reached, with what is left of
// its time. It is judged again: this may be another version of the agent, or the site's own
// settings may have changed.
func (c *gatewayConfig) resume() {
	if c.blocked || c.state.Accepted.Revision == 0 {
		return
	}
	plan, reason := c.judge(c.state.Accepted.Document)
	if c.unrunnable = reason; reason != "" {
		c.have.Store(0)
		return
	}
	c.reads.Set(plan, planLease-max(c.state.Used, time.Since(c.state.Renewed)))
	c.charge()
}

// charge writes down that the next stretch of the lease is spent. A restart cannot win it back.
func (c *gatewayConfig) charge() {
	if !c.reads.Reads() {
		return
	}
	c.state.Used += leaseCharge
	c.save()
}

// renew starts the lease again: the platform has just sent the accepted revision.
func (c *gatewayConfig) renew() {
	c.state.Renewed, c.state.Used = time.Now(), leaseCharge
	c.save()
	c.reads.Renew(planLease)
}

func (c *gatewayConfig) save() {
	if err := writeTokenAtomic(c.dir, gatewayFile, c.state.record()); err != nil {
		c.log.Error("gateway configuration write failed", "err", err)
	}
}

// outcome is what is true now about the last revision. An accepted plan that is not being read
// is not reported as applied, whatever is stored.
func (c *gatewayConfig) outcome() ota.ConfigStatusReport {
	last := c.state.Last
	if last.Status == ota.ConfigApplied {
		reason := c.unrunnable
		if reason == "" {
			reason = c.reads.Halted()
		}
		if reason != "" {
			last.Status, last.Errors = ota.ConfigRejected, []string{reason}
		}
	}
	return last
}

func (c *gatewayConfig) report(r ota.ConfigStatusReport) {
	body, _ := json.Marshal(r)
	_ = c.send(body) // reconnect replays the durable outcome; sync solicits redelivery
}

func (c *gatewayConfig) receive(body []byte) {
	rev, err := ota.DecodeConfigRevision(body)
	if err != nil {
		return // no trustworthy revision/digest to answer
	}
	status := ota.ConfigStatusReport{V: ota.ReportVersion, Kind: ota.KindConfigStatus, Revision: rev.Revision, Digest: rev.Digest}
	reject := func(reason string) {
		status.Status, status.Errors = ota.ConfigRejected, []string{reason}
		c.report(status)
	}
	last := c.state.Last
	switch {
	case !rev.DigestMatches():
		reject("configuration digest mismatch")
	case c.blocked:
		reject("gateway configuration unavailable")
	case rev.Revision < last.Revision:
		reject("stale configuration revision")
	case rev.Revision == last.Revision && rev.Digest != last.Digest:
		reject("conflicting configuration revision")
	case rev.Revision == last.Revision && last.Status == ota.ConfigApplied:
		c.renew()
		c.report(c.outcome())
	default:
		// A repeat of a REJECTED revision is judged again rather than answered from the store:
		// an upgraded agent, or a site that changed its settings, may be able to run it now.
		next := c.state
		next.Owner, next.Last = c.owner, status
		plan, reason := c.judge(rev.Document)
		if reason != "" {
			next.Last.Status, next.Last.Errors = ota.ConfigRejected, []string{reason}
			if rev.Revision == last.Revision && slices.Equal(last.Errors, next.Last.Errors) {
				c.report(last)
				return
			}
		} else {
			next.Last.Status, next.Accepted = ota.ConfigApplied, rev
			next.Renewed, next.Used = time.Now(), leaseCharge
		}
		if writeTokenAtomic(c.dir, gatewayFile, next.record()) != nil {
			reject("gateway configuration write failed")
			return
		}
		c.state = next
		if next.Last.Status == ota.ConfigApplied {
			c.have.Store(rev.Revision)
			c.unrunnable = ""
			c.reads.Set(plan, planLease)
			// The platform refuses a receipt after an outcome of the same revision.
			if rev.Revision != last.Revision {
				status.Status = ota.ConfigReceived
				c.report(status)
			}
		}
		c.report(c.outcome())
	}
}

func (a *Agent) startGatewayConfig(ctx context.Context) func() {
	up := a.uplink
	c := &gatewayConfig{
		dir: a.cfg.Local.StoreDir, owner: up.desiredTopic(),
		inbox: make(chan []byte, 8), connected: make(chan struct{}, 1),
		send: reportSender{up}.Send,
		reads: industrial.New(up.gateway, industrial.Site{
			StopFile:  filepath.Join(a.cfg.Local.StoreDir, industrialStopFile),
			Endpoints: a.cfg.IndustrialReads.Endpoints,
		}, a.industrialDrivers, a.industrialSink, a.log), log: a.log,
	}
	up.config = c
	if err := c.load(); err != nil {
		a.log.Error(err.Error())
	}
	c.resume()
	var both sync.WaitGroup
	// Ending a plan must not wait for a report that is on its way to the platform.
	both.Go(func() { c.reads.Watch(ctx) })
	both.Go(func() {
		spent := time.NewTicker(leaseCharge)
		defer spent.Stop()
		var periodic <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.connected:
				// OnConnect already sends a combined sync (possibly with an
				// install-window syncId). Never compete with that question.
				if up.desired == nil {
					c.sync()
				}
				c.replay()
			case <-periodic:
				up.mu.RLock()
				confirmed := up.subscribed && up.client != nil
				up.mu.RUnlock()
				if confirmed {
					c.sync()
				}
			case body := <-c.inbox:
				c.receive(body)
				continue
			case <-spent.C:
				c.charge()
				continue
			case <-c.reads.Changed():
				c.replay()
				continue
			}
			periodic = time.After(25*time.Minute + rand.N(10*time.Minute))
		}
	})
	return func() {
		both.Wait()
		c.reads.Set(nil, 0) // a revision may have been taken while everything was ending
	}
}

func (c *gatewayConfig) replay() {
	if c.state.Last.Revision != 0 {
		c.report(c.outcome())
	}
}

func (c *gatewayConfig) sync() {
	body, _ := json.Marshal(ota.SyncReport{V: ota.ReportVersion, Kind: ota.KindSync, Config: &ota.SyncConfig{HaveRevision: c.have.Load()}})
	_ = c.send(body)
}
