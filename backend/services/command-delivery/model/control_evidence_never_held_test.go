// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// evidenceClock is a clock a test moves by hand.
type evidenceClock struct{ now time.Time }

func (c *evidenceClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// neverHeldFixture is an Api with a confirming enqueue validator, a scripted evidence reader,
// observable metrics and a hand-moved clock. The reader answers as device-management does for a
// tenant with no claim head (ADMITTED at generation 0) until a test scripts otherwise.
func neverHeldFixture(t *testing.T) (*Api, *fakeEvidence, *evidenceClock) {
	t.Helper()
	api := newBatchTestApi(t)
	api.EnqueueValidator = passingEnqueueValidator{}
	api.BatchValidator = &countingValidator{}
	api.ControlEvidenceMetrics = observableEvidenceMetrics()
	clock := &evidenceClock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	api.controlEvidenceNow = func() time.Time { return clock.now }
	f := watchEvidence(t, api, "")
	f.answer = answerAll(string(control.OutcomeAdmitted), 0)
	return api, f, clock
}

// answerAll judges every device asked about as outcome at generation.
func answerAll(outcome string, generation int64) func(evidenceCall) (ControlEvidenceAnswer, error) {
	return func(c evidenceCall) (ControlEvidenceAnswer, error) {
		out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
		for _, d := range c.devices {
			out.Evidence[d] = ControlEvidence{WouldRefuse: outcome, Generation: generation}
		}
		return out, nil
	}
}

func (f *fakeEvidence) script(answer func(evidenceCall) (ControlEvidenceAnswer, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

var neverHeldSeq int

// enqueueOne creates one command for tenant on a device of its own and returns it.
func enqueueOne(t *testing.T, api *Api, tenant string) *Command {
	t.Helper()
	neverHeldSeq++
	ctx := as(core.WithTenant(context.Background(), tenant), personClaims())
	created, err := api.CreateCommand(ctx, &CommandCreateRequest{
		Token: fmt.Sprintf("nh-%d", neverHeldSeq), DeviceToken: fmt.Sprintf("dev-%d", neverHeldSeq), Name: "reboot"})
	require.NoError(t, err)
	return created
}

// TestANeverHeldTenantIsAskedOnceAndThenStampedWithoutAsking: the first command of a tenant with
// no claim head asks; the commands after it ask NOTHING and still record ADMITTED at generation
// 0, on the returned row and the stored one. What is remembered is per tenant: another tenant's
// first command asks for itself.
func TestANeverHeldTenantIsAskedOnceAndThenStampedWithoutAsking(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	first := enqueueOne(t, api, "A")
	requireEvidence(t, first, "ADMITTED", 0)
	require.Len(t, f.asked(), 1)

	for i := 0; i < 5; i++ {
		created := enqueueOne(t, api, "A")
		requireEvidence(t, created, "ADMITTED", 0)
		ctx := core.WithTenant(context.Background(), "A")
		requireEvidence(t, loadOrFail(t, api, ctx, created.ID), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 1, "a tenant remembered as never-held was asked about again")

	requireEvidence(t, enqueueOne(t, api, "B"), "ADMITTED", 0)
	calls := f.asked()
	require.Len(t, calls, 2, "tenant B was stamped from what tenant A's answer said")
	require.Equal(t, "B", calls[1].tenant)

	m := api.ControlEvidenceMetrics.devices
	require.Equal(t, float64(2), counterValue(t, m, evidencePathSingle, evidenceRecorded))
	require.Equal(t, float64(5), counterValue(t, m, evidencePathSingle, evidenceShortCircuit))
	require.Zero(t, counterValue(t, m, evidencePathSingle, evidenceUnavailable))
}

// TestAFirstHoldShowsAfterTheWindowAndNoLater: the stated approximation, at its edges. Once a
// tenant's first claim is placed, commands record ADMITTED at generation 0 until the window that
// began when the question was SENT has run out; the first command at or after that asks and
// records the claim's verdict. Hits in between do not extend the window, and neither does the
// time the answer took to arrive.
func TestAFirstHoldShowsAfterTheWindowAndNoLater(t *testing.T) {
	api, f, clock := neverHeldFixture(t)
	sent := clock.now
	// The answer takes 300 ms to come back: the window is measured from the send.
	f.script(func(c evidenceCall) (ControlEvidenceAnswer, error) {
		clock.advance(300 * time.Millisecond)
		return answerAll("ADMITTED", 0)(c)
	})
	requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)

	// The tenant's first hold is placed now.
	f.script(answerAll(control.CodeControlHold, 1))
	for _, at := range []time.Duration{time.Second, DefaultControlEvidenceNeverHeldTTL - time.Nanosecond} {
		clock.now = sent.Add(at)
		requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 1, "asked inside the window")

	clock.now = sent.Add(DefaultControlEvidenceNeverHeldTTL)
	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 2, "the window outlived its TTL: the first hold is still invisible")

	// And from here the tenant holds a claim: asked every time.
	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 3)
}

// TestOnlyACleanNeverHeldAnswerIsRemembered: every answer that is not "every device judged was
// ADMITTED at generation 0, none unavailable" teaches nothing, so every command asks. The first
// row is the one that matters most: a tenant that holds a claim is never remembered, whether the
// claim covers the device asked about or not.
func TestOnlyACleanNeverHeldAnswerIsRemembered(t *testing.T) {
	answers := map[string]func(evidenceCall) (ControlEvidenceAnswer, error){
		"a hold at a non-zero generation":          answerAll(control.CodeControlHold, 3),
		"a claim refusal at a non-zero generation": answerAll(control.CodeControlClaim, 3),
		"admitted, but the tenant holds a claim":   answerAll("ADMITTED", 9),
		"manual over a hold":                       answerAll(string(control.OutcomeManualOverHold), 4),
		"a refusal that claims generation zero":    answerAll(control.CodeControlHold, 0),
		"an outcome this build does not know":      answerAll("LATER_RELEASE", 0),
		"an empty outcome":                         answerAll("", 0),
		"a negative generation":                    answerAll("ADMITTED", -1),
		"a device that could not be judged": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Unavailable: 1}, nil
		},
		"admitted at zero beside an unavailable device": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			out, _ := answerAll("ADMITTED", 0)(c)
			out.Unavailable = 1
			return out, nil
		},
		"no device found": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}, nil
		},
		"an answer about some other device": func(c evidenceCall) (ControlEvidenceAnswer, error) {
			return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{"elsewhere": neverHeldEvidence}}, nil
		},
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			api, f, _ := neverHeldFixture(t)
			f.script(answer)
			for i := 0; i < 3; i++ {
				enqueueOne(t, api, "A")
			}
			require.Len(t, f.asked(), 3, "the answer was remembered as never-held")
			require.Zero(t, api.neverHeld.size())
			require.Zero(t, counterValue(t, api.ControlEvidenceMetrics.devices, evidencePathSingle, evidenceShortCircuit))
		})
	}
}

// TestAnAnswerThatIsNotNeverHeldForgetsTheTenant: a tenant remembered as never-held is forgotten
// at once by any real answer that says otherwise, without waiting for the window. Here the
// answer arrives on a path that always asks.
func TestAnAnswerThatIsNotNeverHeldForgetsTheTenant(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	enqueueOne(t, api, "A")
	enqueueOne(t, api, "A")
	require.Len(t, f.asked(), 1)

	f.script(answerAll(control.CodeControlHold, 1))
	ctx := core.WithTenant(context.Background(), "A")
	got := api.controlEvidenceFor(ctx, evidencePathProposal, []string{"unconfirmed"}, "reboot", ControlEffect{}, false)
	require.Equal(t, map[string]ControlEvidence{"unconfirmed": {WouldRefuse: control.CodeControlHold, Generation: 1}}, got)

	requireEvidence(t, enqueueOne(t, api, "A"), control.CodeControlHold, 1)
	require.Len(t, f.asked(), 3, "a tenant seen holding a claim was still stamped ADMITTED from memory")
}

// TestAFailedReadTeachesNothingAndForgets: no answer is never "no claim". A read that fails,
// whatever the failure, leaves the command without evidence, is not remembered, and takes with
// it whatever was remembered about the tenant.
func TestAFailedReadTeachesNothingAndForgets(t *testing.T) {
	failures := map[string]error{
		"an error":                     errors.New("connection refused"),
		"a deadline":                   context.DeadlineExceeded,
		"an older device-management":   errors.New(`graphql: Cannot query field "controlAdmission" on type "Query"`),
		"an answer that did not parse": errors.New("verify: control-admission claim generation \"x\" is not a non-negative 64-bit decimal"),
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			api, f, _ := neverHeldFixture(t)
			failing := func(evidenceCall) (ControlEvidenceAnswer, error) { return ControlEvidenceAnswer{}, failure }
			f.script(failing)
			for i := 0; i < 3; i++ {
				requireNoEvidence(t, enqueueOne(t, api, "A"))
			}
			require.Len(t, f.asked(), 3, "a failed read was remembered as never-held")

			// Remembered from a real answer, then a failure on a path that always asks.
			f.script(answerAll("ADMITTED", 0))
			enqueueOne(t, api, "A")
			enqueueOne(t, api, "A")
			require.Len(t, f.asked(), 4)
			f.script(failing)
			ctx := core.WithTenant(context.Background(), "A")
			require.Empty(t, api.controlEvidenceFor(ctx, evidencePathProposal, []string{"unconfirmed"}, "reboot", ControlEffect{}, false))
			requireNoEvidence(t, enqueueOne(t, api, "A"))
			require.Len(t, f.asked(), 6, "the tenant was still remembered after a failed read")
		})
	}
}

// TestADeviceTheValidatorDidNotConfirmIsAlwaysAskedAbout: what is remembered says the tenant has
// no claim, not that a device exists, and device-management records nothing for a device that is
// not there. So with no validator wired every command and every batch asks, a remembered tenant
// included; an answer for such a device is still a real answer and is still learned from.
func TestADeviceTheValidatorDidNotConfirmIsAlwaysAskedAbout(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	api.EnqueueValidator, api.BatchValidator = nil, nil
	for i := 0; i < 3; i++ {
		requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 3, "a device nobody confirmed was stamped without asking")
	require.Equal(t, 1, api.neverHeld.size(), "a real never-held answer was not learned from")

	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	_, err := api.CreateCommandBatch(ctx, batchRequest("unconfirmed", deviceTokens(3)))
	require.NoError(t, err)
	require.Len(t, f.asked(), 4, "a batch nobody validated was stamped without asking")

	// The device does not exist: device-management finds nothing, and nothing is recorded.
	f.script(func(evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}, nil
	})
	require.Empty(t, api.controlEvidenceFor(ctx, evidencePathSingle, []string{"ghost"}, "reboot", ControlEffect{}, false))
	require.Len(t, f.asked(), 5)
	require.Zero(t, counterValue(t, api.ControlEvidenceMetrics.devices, evidencePathSingle, evidenceShortCircuit))
}

// TestAnApprovedProposalAlwaysAsks: the enqueue validator does not run on the proposal path, so
// its command is asked about even for a tenant this replica remembers as never-held.
func TestAnApprovedProposalAlwaysAsks(t *testing.T) {
	r := newCommandRig(t)
	f := watchEvidence(t, r.api, "")
	f.answer = answerAll("ADMITTED", 0)
	r.api.neverHeld = &neverHeldTenants{}
	r.api.neverHeld.learn("acme", time.Now().Add(time.Hour), time.Now())
	require.True(t, r.api.neverHeld.holds("acme", time.Now()))
	p := r.propose(t, commandReq("one")).Proposal
	done, err := r.approve(p)
	require.NoError(t, err)
	require.Equal(t, "EXECUTED", done.State)
	require.Len(t, f.asked(), 1, "a proposal's command was stamped without asking")
}

// TestABatchStopsAskingOnceAChunkShowsNoClaim: 1,201 validated devices of a never-held tenant
// cost one question, not three; every command records ADMITTED at generation 0; and the next
// batch inside the window asks nothing. A tenant that holds a claim still costs all three.
func TestABatchStopsAskingOnceAChunkShowsNoClaim(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	batch, err := api.CreateCommandBatch(ctx, batchRequest("first", deviceTokens(1201)))
	require.NoError(t, err)
	require.Equal(t, 1201, batch.Accepted)
	calls := f.asked()
	require.Len(t, calls, 1)
	require.Len(t, calls[0].devices, 500)
	rows := commandsOf(t, api, ctx, "first")
	require.Len(t, rows, 1201)
	for _, c := range rows {
		requireEvidence(t, c, "ADMITTED", 0)
	}
	m := api.ControlEvidenceMetrics.devices
	require.Equal(t, float64(500), counterValue(t, m, evidencePathBatch, evidenceRecorded))
	require.Equal(t, float64(701), counterValue(t, m, evidencePathBatch, evidenceShortCircuit))

	_, err = api.CreateCommandBatch(ctx, batchRequest("second", deviceTokens(1201)))
	require.NoError(t, err)
	require.Len(t, f.asked(), 1, "a batch inside the window asked")
	require.Equal(t, float64(1902), counterValue(t, m, evidencePathBatch, evidenceShortCircuit))
	for _, c := range commandsOf(t, api, ctx, "second") {
		requireEvidence(t, c, "ADMITTED", 0)
	}

	held, asked, _ := neverHeldFixture(t)
	asked.script(answerAll(control.CodeControlHold, 2))
	_, err = held.CreateCommandBatch(ctx, batchRequest("held", deviceTokens(1201)))
	require.NoError(t, err)
	require.Len(t, asked.asked(), 3, "a tenant that holds a claim was not asked about every chunk")
	for _, c := range commandsOf(t, held, ctx, "held") {
		requireEvidence(t, c, control.CodeControlHold, 2)
	}
}

// TestARememberedTenantIsStampedEvenWithNoTimeToAsk: a caller with less left than the floor is
// not asked for, and without the short-circuit records nothing. Stamping from memory takes no
// time from it, so it is served.
func TestARememberedTenantIsStampedEvenWithNoTimeToAsk(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	enqueueOne(t, api, "A")
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "A"), evidenceCallerFloor/2)
	defer cancel()
	got := api.controlEvidenceFor(ctx, evidencePathSingle, []string{"dev-x"}, "reboot", ControlEffect{}, true)
	require.Equal(t, map[string]ControlEvidence{"dev-x": neverHeldEvidence}, got)
	require.Len(t, f.asked(), 1)
}

// TestTheShortCircuitIsOffWhenItsWindowIsNegative: every command asks, and nothing is remembered.
func TestTheShortCircuitIsOffWhenItsWindowIsNegative(t *testing.T) {
	api, f, _ := neverHeldFixture(t)
	api.ControlEvidenceNeverHeldTTL = -1
	for i := 0; i < 3; i++ {
		requireEvidence(t, enqueueOne(t, api, "A"), "ADMITTED", 0)
	}
	require.Len(t, f.asked(), 3)
	require.Zero(t, api.neverHeld.size())
}

// TestTheNeverHeldTableIsBounded: it never holds more than neverHeldMaxTenants tenants. A tenant
// that does not fit is not remembered (it keeps asking); a tenant already in it is refreshed;
// and room is made from entries that have expired, never from live ones.
func TestTheNeverHeldTableIsBounded(t *testing.T) {
	var c neverHeldTenants
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < neverHeldMaxTenants; i++ {
		c.learn(fmt.Sprintf("tenant-%d", i), now.Add(DefaultControlEvidenceNeverHeldTTL), now)
	}
	require.Equal(t, neverHeldMaxTenants, c.size())

	c.learn("one-too-many", now.Add(DefaultControlEvidenceNeverHeldTTL), now)
	require.Equal(t, neverHeldMaxTenants, c.size(), "the table grew past its bound")
	require.False(t, c.holds("one-too-many", now))
	require.True(t, c.holds("tenant-0", now), "a live entry was evicted to make room")

	later := now.Add(time.Second)
	c.learn("tenant-0", later.Add(DefaultControlEvidenceNeverHeldTTL), later)
	require.True(t, c.holds("tenant-0", now.Add(DefaultControlEvidenceNeverHeldTTL)), "a tenant already in a full table was not refreshed")

	// Everything but tenant-0 has expired: the next tenant fits, and the expired are gone.
	expired := now.Add(DefaultControlEvidenceNeverHeldTTL)
	c.learn("after", expired.Add(DefaultControlEvidenceNeverHeldTTL), expired)
	require.True(t, c.holds("after", expired))
	require.Equal(t, 2, c.size())

	// An entry that is already over is never stored, and one read after its time is dropped.
	c.learn("stale", expired, expired)
	require.False(t, c.holds("stale", expired))
	require.False(t, c.holds("after", expired.Add(DefaultControlEvidenceNeverHeldTTL)))
	require.Equal(t, 1, c.size())
}

// TestTheDefaultWindowIsWithinTheRuledRange: between one and five seconds, and what an Api with
// nothing set uses.
func TestTheDefaultWindowIsWithinTheRuledRange(t *testing.T) {
	require.GreaterOrEqual(t, DefaultControlEvidenceNeverHeldTTL, time.Second)
	require.LessOrEqual(t, DefaultControlEvidenceNeverHeldTTL, 5*time.Second)
	window, on := (&Api{}).neverHeldWindow()
	require.True(t, on)
	require.Equal(t, DefaultControlEvidenceNeverHeldTTL, window)
}
