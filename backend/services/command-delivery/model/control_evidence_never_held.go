// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// THE NEVER-HELD SHORT-CIRCUIT.
//
// The enqueue budget for tenants that have never held a claim is +1 ms at single-command p99 and
// +5% at batch p50 (hack/enqueue-budget-measure.sh). For such a tenant the answer is known before
// it is asked: its claim generation is zero, nothing covers any of its devices, and every device
// that exists is ADMITTED at generation 0. This replica remembers that a real answer confirmed
// generation 0 and briefly stamps ADMITTED at generation 0 without asking.
//
// A tenant with a live hold normally pays one device-management request per single command and
// one per chunk of up to 500 distinct devices in a batch, a few milliseconds each in the
// benchmark. Those latencies are reported separately. The Preview records evidence only.
//
// 🔴 WHAT IS REMEMBERED IS ONE FACT, "THIS TENANT HAD NO CLAIM HEAD", AND NEVER AN ANSWER.
//
//   - It is learned only from a real answer in which every device judged was ADMITTED at
//     generation 0 and none was unavailable (neverHeldProof). Every other outcome of a question
//     (an error of any kind, an older device-management that does not serve the query, an answer
//     that does not parse, a non-zero generation, a refusal, a device that could not be judged)
//     FORGETS the tenant instead. An answer about a tenant that holds a claim is never kept in
//     any form: such a tenant is asked every time.
//   - It is used only for devices the enqueue validator has already confirmed exist
//     (controlEvidenceFor's confirmed), because that is the one thing the remembered fact does
//     not say: device-management answers DEVICE_NOT_FOUND, and so no evidence, for a device that
//     is not there. With no validator wired, and on the proposal path, every question is asked.
//   - It lasts DefaultControlEvidenceNeverHeldTTL from the moment the question that taught it was SENT, and a hit does
//     not extend it. Only another real answer does.
//
// 🔴 THE APPROXIMATION, STATED. A tenant's FIRST claim is invisible to this replica's evidence
// for at most DefaultControlEvidenceNeverHeldTTL after it is placed: commands enqueued in that window on a device the
// claim covers record ADMITTED at generation 0 where an ask would have recorded the claim's
// verdict. That is inside what the evidence is for (counts, read as approximate), and it changes
// nothing that happens to a command, because nothing acts on evidence. The bound holds across
// concurrent questions too: an entry expires DefaultControlEvidenceNeverHeldTTL after its own question was sent, and
// device-management observed the tenant no earlier than that, so a late-arriving gen-0 answer
// cannot outlive the claim by more than the TTL however the answers interleave.
//
// WHY TWO SECONDS. Short enough that a first hold is reflected within the time an operator takes
// to place it and look; long enough to do its job: a tenant asks about once per TTL instead of
// once per command, so above about fifty commands a second fewer than one enqueue in a hundred
// pays the round trip and the p99 does not see it. At one second that threshold doubles; five
// would more than double the blind window to move a share of asks that is already under one in
// a hundred.
//
// MEMORY. At most neverHeldMaxTenants entries, each a tenant id and a time (well under 200
// bytes with the map's overhead), so under 1 MB per replica. When the table is full, expired
// entries are dropped; if none has expired the new tenant is simply not remembered and keeps
// asking, which is the behaviour without the short-circuit.
const (
	DefaultControlEvidenceNeverHeldTTL = 2 * time.Second
	neverHeldMaxTenants                = 4096
)

// neverHeldTenants is the set of tenants a recent real answer showed to have no claim head. The
// zero value is ready to use, and a nil one remembers nothing.
type neverHeldTenants struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// holds reports whether tenant is remembered as never-held at now.
func (c *neverHeldTenants) holds(tenant string, now time.Time) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[tenant]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(c.until, tenant)
		return false
	}
	return true
}

// learn remembers tenant until the given time. A full table drops what has expired and, when
// nothing has, does not remember the tenant.
func (c *neverHeldTenants) learn(tenant string, until, now time.Time) {
	if c == nil || !now.Before(until) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	if _, known := c.until[tenant]; !known && len(c.until) >= neverHeldMaxTenants {
		for t, u := range c.until {
			if !now.Before(u) {
				delete(c.until, t)
			}
		}
		if len(c.until) >= neverHeldMaxTenants {
			return
		}
	}
	c.until[tenant] = until
}

func (c *neverHeldTenants) forget(tenant string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.until, tenant)
}

func (c *neverHeldTenants) size() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.until)
}

// neverHeldEvidence is what the short-circuit stamps: what device-management answers for an
// existing device of a tenant with no claim head.
var neverHeldEvidence = ControlEvidence{WouldRefuse: string(control.OutcomeAdmitted), Generation: 0}

// neverHeldProof reports whether a real answer about chunk proves the tenant has no claim head:
// at least one device was judged, every device judged was ADMITTED at generation 0, and none was
// unavailable. Anything else proves nothing and the caller forgets the tenant.
func neverHeldProof(chunk []string, answer ControlEvidenceAnswer) bool {
	if answer.Unavailable != 0 {
		return false
	}
	judged := 0
	for _, device := range chunk {
		found, ok := answer.Evidence[device]
		if !ok {
			continue
		}
		if found != neverHeldEvidence {
			return false
		}
		judged++
	}
	return judged > 0
}

// neverHeldWindow is how long a never-held answer is remembered; false when the short-circuit is
// off.
func (api *Api) neverHeldWindow() (time.Duration, bool) {
	switch {
	case api.ControlEvidenceNeverHeldTTL < 0:
		return 0, false
	case api.ControlEvidenceNeverHeldTTL > 0:
		return api.ControlEvidenceNeverHeldTTL, true
	}
	return DefaultControlEvidenceNeverHeldTTL, true
}

func (api *Api) evidenceNow() time.Time {
	if api.controlEvidenceNow != nil {
		return api.controlEvidenceNow()
	}
	return time.Now()
}
