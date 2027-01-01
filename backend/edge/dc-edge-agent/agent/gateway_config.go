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
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
)

const (
	gatewayFile = "gateway-config"
	// While this file exists in the store directory, no equipment is read.
	industrialStopFile = "industrial-reads.stop"
)

// Last fences even a rejected revision. Only a successful replacement changes
// Accepted, so a rejected document (which might contain secrets) never lands.
type gatewayState struct {
	Owner    string
	Last     ota.ConfigStatusReport
	Accepted ota.ConfigRevision
}

type gatewayConfig struct {
	dir, owner string
	inbox      chan []byte
	connected  chan struct{}
	send       func([]byte) error
	state      gatewayState
	blocked    bool
	have       atomic.Int64
}

// Cover identity, revision and outcome as well as the document. Compare the
// exact record on recovery so even a syntactically valid bit flip fails closed.
func (s gatewayState) record() string {
	data, _ := json.Marshal(s)
	return fmt.Sprintf("%x\n%s", sha256.Sum256(data), data)
}

func (c *gatewayConfig) load() error {
	data, err := os.ReadFile(filepath.Join(c.dir, gatewayFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var s gatewayState
	_, payload, _ := bytes.Cut(data, []byte("\n"))
	if err != nil || json.Unmarshal(payload, &s) != nil || s.Owner != c.owner || s.record()+"\n" != string(data) ||
		s.Last.Validate() != nil || s.Last.Status == ota.ConfigReceived {
		c.blocked = true
		return errors.New("gateway configuration store damaged, unreadable or owned by another gateway")
	}
	c.state = s
	c.have.Store(s.Accepted.Revision)
	return nil
}

func validateIndustrialReads(document string) string {
	const invalid = "invalid configuration document"
	data := []byte(document)
	if !json.Valid(data) {
		return invalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if first, _ := dec.Token(); first != json.Delim('{') {
		return invalid
	}
	var plan json.RawMessage
	for dec.More() {
		key, _ := dec.Token()
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return invalid
		}
		if key == "industrialReadsV1" {
			if plan != nil {
				return invalid
			}
			plan = value
		}
	}
	if plan == nil {
		return ""
	}
	var object map[string]json.RawMessage
	if len(plan) > 16*1024 || json.Unmarshal(plan, &object) != nil || object == nil {
		return "industrialReadsV1 must be an object of at most 16384 bytes"
	}
	if len(object) != 0 {
		return "this agent cannot run industrial reads"
	}
	return ""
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
	case rev.Revision == last.Revision:
		if rev.Digest != last.Digest {
			reject("conflicting configuration revision")
			return
		}
		c.report(last)
	default:
		next := gatewayState{Owner: c.owner, Last: status, Accepted: c.state.Accepted}
		if reason := validateIndustrialReads(rev.Document); reason != "" {
			next.Last.Status, next.Last.Errors = ota.ConfigRejected, []string{reason}
		} else {
			next.Last.Status, next.Accepted = ota.ConfigApplied, rev
		}
		if writeTokenAtomic(c.dir, gatewayFile, next.record()) != nil {
			reject("gateway configuration write failed")
			return
		}
		c.state = next
		c.have.Store(next.Accepted.Revision)
		if next.Last.Status == ota.ConfigApplied {
			status.Status = ota.ConfigReceived
			c.report(status)
		}
		c.report(next.Last)
	}
}

func (a *Agent) newGatewayConfig() *gatewayConfig {
	up := a.uplink
	c := &gatewayConfig{
		dir: a.cfg.Local.StoreDir, owner: up.desiredTopic(),
		inbox: make(chan []byte, 8), connected: make(chan struct{}, 1),
		send: reportSender{up}.Send,
	}
	if err := c.load(); err != nil {
		a.log.Error(err.Error())
	}
	return c
}

func (a *Agent) startGatewayConfig(ctx context.Context) func() {
	up := a.uplink
	c := up.config
	done := make(chan struct{})
	go func() {
		defer close(done)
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
			}
			periodic = time.After(25*time.Minute + rand.N(10*time.Minute))
		}
	}()
	return func() { <-done }
}

func (c *gatewayConfig) replay() {
	if c.state.Last.Revision != 0 {
		c.report(c.state.Last)
	}
}

func (c *gatewayConfig) sync() {
	body, _ := json.Marshal(ota.SyncReport{V: ota.ReportVersion, Kind: ota.KindSync, Config: &ota.SyncConfig{HaveRevision: c.have.Load()}})
	_ = c.send(body)
}
