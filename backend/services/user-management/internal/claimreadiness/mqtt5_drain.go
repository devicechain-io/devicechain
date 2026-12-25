// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// MQTT5Inventory is independent of the listeners' answers. Resolve must combine user-management's
// current tenant row ID, device-management's verified CLOSED readback and the complete qualified
// deployment and broker roster, retiring listeners included. A boot it cannot qualify (an older
// listener among them) must stay in the set or fail the read. ValidUntil bounds the inventory and
// every process key's qualification.
//
// NoListener is the one way a roster may be empty: MQTT5Absence.Inventory sets it from a positive
// reading of the deployment, never from a failed or silent one. It excludes any listener.
type MQTT5Inventory struct {
	Closure    cj.MQTT5Closure
	Listeners  map[string]MQTT5Listener // by pod name
	NoListener bool
	ValidUntil time.Time
	// AdmissionGeneration identifies the admission that kept every other listener
	// out while this roster was read. Without one the listener parts stay unproven.
	AdmissionGeneration int64
}

type MQTT5Listener struct {
	PodUID, ContainerID string
	Boot                cj.MQTT5Boot
}

// MQTT5Collector is a preflight transport apart from session control, which accepts one lease
// holder's answer for its silent peers. WithMQTT5Absence is the only provider: it reads a roster
// with no listener. No transport to a listener is wired, so an instance that runs one is not observed.
type MQTT5Collector struct {
	Resolve func(context.Context, string) (MQTT5Inventory, error)
	Sign    func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
	Live    cj.KeyLookup
	Probe   func(context.Context, cj.MQTT5Boot, []byte) ([]byte, error)
}

type mqtt5Observation struct {
	closure   cj.MQTT5Closure
	until     time.Time
	admission int64
	roster    []byte // digest of the qualified listeners
}

// mqtt5PerListener bounds one listener's answer.
const mqtt5PerListener = 3 * time.Second

// CollectMQTT5Drain challenges every boot in the qualified roster and records the tenant as drained
// on this census only when each one answers, under the live keys, that it drained and that its policy
// door answered. It runs outside locks. Every failure, including no responder during an upgrade, is
// simply unproven, and the previous attempt is always invalidated first.
//
// The roster is resolved before and after the challenges and must be identical, with the same closure.
// An empty roster without the inventory's positive no-listener proof, a duplicated boot, expired
// evidence or a closure other than expected is unproven. The proof must hold on both reads, so a
// listener switched on between them is not forgotten.
func (c *Census) CollectMQTT5Drain(ctx context.Context, expected cj.MQTT5Closure, m MQTT5Collector) bool {
	c.mqtt5 = mqtt5Observation{}
	if m.Resolve == nil || m.Sign == nil || m.Live == nil || m.Probe == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, cj.MQTT5DrainLifetime)
	defer cancel()
	before, err := m.Resolve(ctx, expected.Tenant)
	if err != nil || before.Closure != expected || before.NoListener != (len(before.Listeners) == 0) {
		return false
	}
	until, _ := ctx.Deadline()
	if before.ValidUntil.Before(until) {
		until = before.ValidUntil
	}
	// Freeze the first read even if discovery reuses its map.
	roster := maps.Clone(before.Listeners)
	if roster == nil {
		roster = map[string]MQTT5Listener{} // no listener has one digest
	}
	seenMember, seenKey, seenContainer := map[string]bool{}, map[[32]byte]bool{}, map[string]bool{}
	type exchange struct {
		q              cj.MQTT5Challenge
		request, reply []byte
	}
	var responses []exchange
	for name, l := range roster {
		b := l.Boot
		if name == "" || l.PodUID == "" || l.ContainerID == "" || seenContainer[l.ContainerID] ||
			seenMember[b.Member] || seenKey[b.PublicKey] {
			return false
		}
		seenContainer[l.ContainerID], seenMember[b.Member], seenKey[b.PublicKey] = true, true, true
		q, err := cj.NewMQTT5Challenge(expected, b, time.Now(), until)
		if err != nil {
			return false
		}
		payload, err := q.Encode()
		if err != nil {
			return false
		}
		raw, err := m.Sign(ctx, cj.PurposeMQTT5Challenge, payload)
		if err != nil {
			return false
		}
		rpc, stop := context.WithTimeout(ctx, mqtt5PerListener)
		reply, err := m.Probe(rpc, b, raw)
		late := rpc.Err() != nil
		stop()
		if err != nil || late || len(reply) == 0 || len(reply) > cj.MaxOwnerBytes {
			return false
		}
		responses = append(responses, exchange{q, raw, reply})
	}
	after, err := m.Resolve(ctx, expected.Tenant)
	if err != nil || after.Closure != expected || after.NoListener != before.NoListener ||
		after.AdmissionGeneration != before.AdmissionGeneration || !maps.Equal(roster, after.Listeners) {
		return false
	}
	if after.ValidUntil.Before(until) {
		until = after.ValidUntil
	}
	for _, x := range responses {
		report, err := x.q.Verify(x.request, x.reply, m.Live, time.Now())
		if err != nil || !report.Drained || !report.PolicyAnswered {
			return false
		}
	}
	if ctx.Err() != nil || !time.Now().Before(until) {
		return false
	}
	members, err := json.Marshal(roster)
	if err != nil {
		return false
	}
	digest := sha256.Sum256(members)
	c.mqtt5 = mqtt5Observation{expected, until, before.AdmissionGeneration, digest[:]}
	return true
}

// ForIncarnation discards a result for an earlier occupant of the tenant token, even one that has not
// expired. Admission and recovery know the required row ID independently of the collector.
func (c Census) ForIncarnation(id uint) Census {
	if c.mqtt5.closure.Incarnation != id {
		c.mqtt5 = mqtt5Observation{}
	}
	return c
}

func (c Census) mqtt5Drained(tenant string) bool {
	return tenant != "" && c.mqtt5.closure.Tenant == tenant && time.Now().Before(c.mqtt5.until)
}
