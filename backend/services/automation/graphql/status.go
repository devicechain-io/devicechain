// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"sync"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/rs/zerolog/log"
)

// statusBatch reads the status of every intent one operation resolved, in one model call, the
// first time any of them is asked for it. An operation that does not select status reads nothing;
// a page of intents reads two tables once, not once per intent.
type statusBatch struct {
	api     *model.Api
	intents []*model.Intent

	once    sync.Once
	answers map[uint]model.StatusAnswer
	err     error
}

func newStatusBatch(api *model.Api, intents []model.Intent) *statusBatch {
	b := &statusBatch{api: api, intents: make([]*model.Intent, len(intents))}
	for i := range intents {
		b.intents[i] = &intents[i]
	}
	return b
}

// errStatusUnread is what a caller sees when a status could not be read. The cause is logged here
// and is not the caller's to read: it names a row of the area's database.
var errStatusUnread = errors.New("automation: the intent's status could not be read")

// of answers one intent's status: nil when it has none.
//
// 🔴 AN INTENT THE BATCH DID NOT READ HAS AN ERROR, NOT A NIL. A nil here is served as "no status",
// which is a decided answer; an intent missing from the answers was never asked about.
func (b *statusBatch) of(ctx context.Context, in *model.Intent) (*model.ServedStatus, error) {
	if b == nil || b.api == nil {
		return nil, errStatusUnread
	}
	b.once.Do(func() {
		if b.answers, b.err = b.api.IntentStatuses(ctx, b.intents); b.err != nil {
			log.Warn().Err(b.err).Msg("Intent statuses could not be read.")
		}
	})
	if b.err != nil {
		return nil, errStatusUnread
	}
	a, ok := b.answers[in.ID]
	switch {
	case !ok:
		return nil, errStatusUnread
	case a.Err != nil:
		log.Warn().Err(a.Err).Uint("intent", in.ID).Msg("An intent's stored status could not be read.")
		return nil, errStatusUnread
	}
	return a.Status, nil
}

func (r *IntentResolver) Status(ctx context.Context) (*IntentStatusResolver, error) {
	if err := auth.Authorize(ctx, auth.IntentRead); err != nil {
		return nil, err
	}
	st, err := r.statuses.of(ctx, r.m)
	if err != nil || st == nil {
		return nil, err
	}
	return &IntentStatusResolver{m: st}, nil
}

// IntentStatusResolver resolves IntentStatus. It serves codes, counts, flags and times, and holds
// no field of free text.
type IntentStatusResolver struct{ m *model.ServedStatus }

func (r *IntentStatusResolver) Shadow() bool  { return r.m.Shadow }
func (r *IntentStatusResolver) State() string { return string(r.m.State) }
func (r *IntentStatusResolver) Code() *string {
	if r.m.Code == "" {
		return nil
	}
	return &r.m.Code
}

// Health names the healthy value, which is stored as the empty string.
func (r *IntentStatusResolver) Health() string {
	if r.m.Health == intent.HealthOK {
		return "OK"
	}
	return string(r.m.Health)
}
func (r *IntentStatusResolver) EvaluatedAt() string { return rfc3339(r.m.EvaluatedAt) }
func (r *IntentStatusResolver) ObservedAt() *string {
	if r.m.ObservedAt == nil {
		return nil
	}
	s := rfc3339(*r.m.ObservedAt)
	return &s
}
func (r *IntentStatusResolver) OwnerQualifies() *bool { return r.m.OwnerQualifies }
func (r *IntentStatusResolver) OwnerCheckedAt() *string {
	if r.m.OwnerCheckedAt == nil {
		return nil
	}
	s := rfc3339(*r.m.OwnerCheckedAt)
	return &s
}
func (r *IntentStatusResolver) EffectiveIntervalSeconds() *int32 { return r.m.EffectiveIntervalSeconds }
func (r *IntentStatusResolver) BulkChangeReady() *bool           { return r.m.BulkChangeReady }

// Plan is nil for a status that rests on no plan: the intent's epoch has recorded none yet.
func (r *IntentStatusResolver) Plan() *IntentPlanResolver {
	if r.m.Plan == nil {
		return nil
	}
	return &IntentPlanResolver{m: r.m.Plan}
}

// IntentPlanResolver resolves IntentPlan.
type IntentPlanResolver struct{ m *model.ServedPlan }

func (r *IntentPlanResolver) Version() int32      { return r.m.Version }
func (r *IntentPlanResolver) EvaluatedAt() string { return rfc3339(r.m.EvaluatedAt) }
func (r *IntentPlanResolver) TargetRejectedCode() *string {
	if r.m.TargetRejectedCode == "" {
		return nil
	}
	return &r.m.TargetRejectedCode
}
func (r *IntentPlanResolver) CeilingExceeded() bool { return r.m.CeilingExceeded }
func (r *IntentPlanResolver) MemberCount() *int32   { return r.m.MemberCount }

// count serves one count of the diff: nil when the plan made none, and an error rather than a
// truncated number for one GraphQL's Int cannot carry.
func (r *IntentPlanResolver) count(what string, pick func(intent.Counts) int64) (*int32, error) {
	if r.m.Counts == nil {
		return nil, nil
	}
	n, err := int32Of(what, pick(*r.m.Counts))
	if err != nil {
		return nil, err
	}
	return &n, nil
}
func (r *IntentPlanResolver) InSyncCount() (*int32, error) {
	return r.count("in-sync count", func(c intent.Counts) int64 { return c.InSync })
}
func (r *IntentPlanResolver) DriftedCount() (*int32, error) {
	return r.count("drifted count", func(c intent.Counts) int64 { return c.Drifted })
}
func (r *IntentPlanResolver) KeyUndeclaredCount() (*int32, error) {
	return r.count("key-undeclared count", func(c intent.Counts) int64 { return c.KeyUndeclared })
}
func (r *IntentPlanResolver) DeclaredTypeMismatchCount() (*int32, error) {
	return r.count("declared-type-mismatch count", func(c intent.Counts) int64 { return c.DeclaredTypeMismatch })
}
func (r *IntentPlanResolver) PlannedLines() *int32      { return r.m.PlannedLines }
func (r *IntentPlanResolver) JoinedCount() *int32       { return r.m.Joined }
func (r *IntentPlanResolver) LeftCount() *int32         { return r.m.Left }
func (r *IntentPlanResolver) BacklogReconciles() *int32 { return r.m.BacklogReconciles }
func (r *IntentPlanResolver) BulkChangeReady() *bool    { return r.m.BulkChangeReady }
func (r *IntentPlanResolver) Epoch() (int32, error)     { return int32Of("plan epoch", r.m.Epoch) }
func (r *IntentPlanResolver) Shadow() bool              { return r.m.Shadow }
