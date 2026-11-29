// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"github.com/devicechain-io/dc-microservice/intent"
)

// Op is an intent mutation that moves, or may move, its lifecycle.
type Op string

const (
	OpCreate      Op = "create"
	OpUpdateDraft Op = "updateDraft"
	OpPublish     Op = "publish"
	OpRollback    Op = "rollback"
	OpSuspend     Op = "suspend"
	OpResume      Op = "resume"
	OpRetire      Op = "retire"
)

// Event kinds, one per transition that records one.
const (
	EventCreated    = "CREATED"
	EventPublished  = "PUBLISHED"
	EventRolledBack = "ROLLED_BACK"
	EventSuspended  = "SUSPENDED"
	EventResumed    = "RESUMED"
	EventRetired    = "RETIRED"
)

// NoLifecycle is the "from" of create: the intent does not exist yet.
const NoLifecycle intent.Lifecycle = ""

// Outcome is an allowed transition: the lifecycle the intent ends in, whether its epoch bumps,
// and the event recorded with it ("" for none).
type Outcome struct {
	To        intent.Lifecycle
	BumpEpoch bool
	Event     string
}

type cell struct {
	from intent.Lifecycle
	op   Op
}

// transitions is the whole table. A (from, op) pair that is absent is refused NOT_IN_STATE. No
// cell leads to ACTIVE, and ACTIVE leads nowhere: it is in the vocabulary but unreachable while
// intent.ActivationServed is false, so an intent found in it is refused everything rather than
// guessed at.
//
// Ruling R-C-1: rollback from DRAFT is refused. The plan's table writes "publish / rollback" as one
// column, but a DRAFT intent has never been published, so it has no version to roll back to.
var transitions = map[cell]Outcome{
	{NoLifecycle, OpCreate}: {To: intent.LifecycleDraft, Event: EventCreated},

	{intent.LifecycleDraft, OpUpdateDraft}: {To: intent.LifecycleDraft},
	{intent.LifecycleDraft, OpPublish}:     {To: intent.LifecycleShadow, BumpEpoch: true, Event: EventPublished},
	{intent.LifecycleDraft, OpRetire}:      {To: intent.LifecycleRetired, BumpEpoch: true, Event: EventRetired},

	{intent.LifecycleShadow, OpUpdateDraft}: {To: intent.LifecycleShadow},
	{intent.LifecycleShadow, OpPublish}:     {To: intent.LifecycleShadow, BumpEpoch: true, Event: EventPublished},
	{intent.LifecycleShadow, OpRollback}:    {To: intent.LifecycleShadow, BumpEpoch: true, Event: EventRolledBack},
	{intent.LifecycleShadow, OpSuspend}:     {To: intent.LifecycleSuspended, BumpEpoch: true, Event: EventSuspended},
	{intent.LifecycleShadow, OpRetire}:      {To: intent.LifecycleRetired, BumpEpoch: true, Event: EventRetired},

	// R3: publish and rollback from SUSPENDED are refused; resume first.
	{intent.LifecycleSuspended, OpUpdateDraft}: {To: intent.LifecycleSuspended},
	{intent.LifecycleSuspended, OpResume}:      {To: intent.LifecycleShadow, BumpEpoch: true, Event: EventResumed},
	{intent.LifecycleSuspended, OpRetire}:      {To: intent.LifecycleRetired, BumpEpoch: true, Event: EventRetired},
}

// Transition returns what op does to an intent in lifecycle from, or a NOT_IN_STATE refusal.
func Transition(from intent.Lifecycle, op Op) (Outcome, error) {
	if out, ok := transitions[cell{from, op}]; ok {
		return out, nil
	}
	if from == NoLifecycle {
		return Outcome{}, refuse(CodeNotInState, "no intent exists to %s", op)
	}
	return Outcome{}, refuse(CodeNotInState, "an intent in lifecycle %s cannot %s", from, op)
}
