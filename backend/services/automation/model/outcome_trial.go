// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type trialState struct {
	o.Batch
	Published map[string]publication
	Reset     bool
}

type publication struct {
	Owner, Refusal string
	Baseline       o.Facts
	Head           o.Position
	Since          time.Time `json:",omitzero"`
}

func (api *Api) observeTrial(ctx context.Context, b o.Batch) o.Answer {
	seam, ok := api.Seam.(interface {
		ObserveOutcomes(context.Context, o.Batch) (o.Answer, error)
	})
	if !ok {
		return o.Answer{Reason: FailNoSeam}
	}
	a, err := seam.ObserveOutcomes(ctx, b)
	if err != nil {
		return o.Answer{Reason: o.Reason(failureCode(err))}
	}
	return a
}

// All writers take api.write's tenant lock, including publication and pruning.
func (api *Api) writeTrial(ctx context.Context, fn func(*gorm.DB, *outcomeRuntime, *trialState, time.Time) error) error {
	if !api.OutcomePreview {
		return ErrSeamUnserved
	}
	return api.writeStoredTrial(ctx, fn)
}

// Retirement and withdrawal still need the tenant lock and incarnation fence with Preview off.
func (api *Api) writeStoredTrial(ctx context.Context, fn func(*gorm.DB, *outcomeRuntime, *trialState, time.Time) error) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if core.IsSystemContext(ctx) {
		return ErrSeamUnserved
	}
	ctx, inc := rdb.ObserveFreshTenantIncarnation(ctx)
	return api.write(ctx, tenant, func(tx *gorm.DB, _ time.Time) error {
		rt, s, err := loadTrial(tx, tenant, inc)
		if err != nil {
			return err
		}
		now, err := api.dbNow(tx)
		if err != nil {
			return err
		}
		return fn(tx, rt, s, now)
	})
}

func loadTrial(tx *gorm.DB, tenant string, inc *rdb.TenantIncarnation) (*outcomeRuntime, *trialState, error) {
	var rt outcomeRuntime
	if err := tx.Where("tenant_id = ?", tenant).Limit(1).Find(&rt).Error; err != nil {
		return nil, nil, err
	}
	s := trialState{Batch: o.Batch{Epoch: inc.Epoch.UTC()}, Published: map[string]publication{}}
	if !inc.Known || rt.TenantId != "" && (!o.Decode(rt.State, &s) || !s.Epoch.Equal(inc.Epoch) ||
		len(s.Targets) != len(s.Published) || len(s.Targets) > 0 && !s.ValidSize()) {
		return nil, nil, ErrClaimLost
	}
	return &rt, &s, nil
}

func (rt *outcomeRuntime) store(tx *gorm.DB, s *trialState) error {
	wire, err := json.Marshal(s)
	if err != nil {
		return err
	}
	rt.State = string(wire)
	if rt.TenantId == "" {
		return tx.Create(rt).Error
	}
	result := tx.Model(rt).Select("state", "claim_gen", "claim_until", "due_at").Updates(rt)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrClaimLost
	}
	return nil
}

type OutcomeCheck struct {
	o.Inspection
	CanonicalSpec, SpecDigest string
	NextVersion               int32
}

func nextOutcomeVersion(tx *gorm.DB, tenant, token string) (int32, error) {
	var last OutcomeVersion
	err := tx.Select("version").Where("tenant_id = ? AND token = ?", tenant, token).
		Order("version DESC").Limit(1).Find(&last).Error
	if last.Version == math.MaxInt32 {
		return 0, refuse(CodeConflict, "outcome versions exhausted")
	}
	return last.Version + 1, err
}

func (api *Api) CheckOutcome(ctx context.Context, token, raw string) (x OutcomeCheck, err error) {
	seam, ok := api.Seam.(interface {
		InspectOutcomeTarget(context.Context, string) (o.Inspection, error)
	})
	if !api.OutcomePreview || core.IsSystemContext(ctx) || !ok {
		return x, ErrSeamUnserved
	}
	tenant, err := tenantOf(ctx)
	if err != nil {
		return x, err
	}
	spec, err := o.ParseCandidate([]byte(raw))
	if err != nil || intent.ValidateToken("token", token) != nil {
		return x, refuse(CodeInvalidSpec, "invalid outcome publication")
	}
	doc, err := ledger.Canonical(spec.Parameters())
	if err != nil {
		return x, err
	}
	x.CanonicalSpec, x.SpecDigest = string(doc), spec.Digest()
	c, inc := rdb.ObserveFreshTenantIncarnation(ctx)
	if err := rdb.CheckTenantFence(c, api.RDB.DB(c), tenant); err != nil {
		return x, err
	}
	x.Inspection, err = seam.InspectOutcomeTarget(ctx, x.CanonicalSpec)
	if err != nil {
		return x, err
	}
	if !inc.Known || !x.Epoch.Equal(inc.Epoch) || x.TrialAllowed && (x.Profile != spec.Parameters().Profile || x.Incarnation == 0 || x.TargetDigest == "") {
		return x, refuse(CodeTargetRejected, "outcome target changed")
	}
	x.NextVersion, err = nextOutcomeVersion(api.RDB.DB(ctx), tenant, token)
	return x, err
}

// PublishOutcome inspects again before pinning a fresh window. The version
// comparison runs under the tenant lock, after all remote reads.
func (api *Api) PublishOutcome(ctx context.Context, token, raw string, expected int32, digest, actor string) (*OutcomeVersion, error) {
	x, err := api.CheckOutcome(ctx, token, raw)
	if err != nil {
		return nil, err
	}
	if !x.TrialAllowed || digest != x.TargetDigest {
		return nil, refuse(CodeTargetRejected, "outcome target changed")
	}
	if checkActor(actor) != nil || expected < 1 {
		return nil, refuse(CodeInvalidSpec, "invalid outcome publication")
	}
	tenant, _ := tenantOf(ctx)
	t := o.Target{Token: token, Version: int64(expected), Spec: x.CanonicalSpec, Incarnation: x.Incarnation, Generation: x.Generation}
	a := api.observeTrial(ctx, o.Batch{Epoch: x.Epoch, Targets: []o.Target{t}})
	if !a.Complete {
		return nil, refuse(CodeDependencyUnavailable, "cannot pin outcome head: %s", a.Reason)
	}
	if len(a.Rows) != 1 || a.Rows[0].Reason != "" {
		return nil, refuse(CodeTargetRejected, "outcome target changed")
	}
	t.Window, t.Start = a.Rows[0].Window, a.Position.Sequence
	if t.Version > 1 {
		defer api.stopStaleOutcomes(ctx)
	}
	var v OutcomeVersion
	err = api.writeTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, s *trialState, now time.Time) error {
		if len(s.Targets) == 0 {
			s.After, s.Reset, rt.DueAt = a.Position, false, now
		}
		if !s.Epoch.Equal(x.Epoch) || s.After.Subject != a.Position.Subject || !s.After.Generation.Equal(a.Position.Generation) || s.After.Sequence > t.Start {
			return refuse(CodeConflict, "outcome stream moved")
		}
		i := slices.IndexFunc(s.Targets, func(x o.Target) bool { return x.Token == t.Token })
		if i < 0 {
			if len(s.Targets) >= o.MaxTargets {
				return &Error{Code: CodeQuotaExceeded, Quota: "publishedOutcomesPerTenant", Message: "outcome publication limit reached"}
			}
			i = len(s.Targets)
			s.Targets = append(s.Targets, o.Target{})
		}
		next, err := nextOutcomeVersion(tx, tenant, token)
		if err != nil {
			return err
		}
		if expected != next {
			return refuse(CodeConflict, "expected the next outcome version")
		}
		s.Targets[i], s.Published[t.Token] = t, publication{Owner: actor, Baseline: a.Rows[0].Facts, Head: a.Position, Since: now}
		v = OutcomeVersion{Token: t.Token, Version: int32(t.Version), Spec: t.Spec, SpecDigest: x.SpecDigest, CompilerBuild: intent.CompilerBuild, PublishedBy: actor, PublishedAt: now}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		rt.ClaimUntil = time.Time{}
		return rt.store(tx, s)
	})
	return &v, err
}

func (s *trialState) index(token string, version int32) int {
	return slices.IndexFunc(s.Targets, func(t o.Target) bool { return t.Token == token && t.Version == int64(version) })
}

// RetireOutcome fences in-flight ticks and leaves the immutable version stream intact.
// A zero due time parks the tenant row when the last publication leaves.
func (api *Api) RetireOutcome(ctx context.Context, token string, version int32) error {
	defer api.stopStaleOutcomes(ctx)
	return api.writeStoredTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, s *trialState, _ time.Time) error {
		i := s.index(token, version)
		if i < 0 {
			return refuse(CodeVersionMismatch, "expected the current outcome publication")
		}
		s.Targets = slices.Delete(s.Targets, i, i+1)
		delete(s.Published, token)
		if len(s.Targets) == 0 {
			rt.DueAt = time.Time{}
		}
		rt.ClaimUntil = time.Time{}
		return rt.store(tx, s)
	})
}

func (api *Api) tickOutcomes(ctx context.Context) error {
	// Always reload, including after a lost commit reply. Never resubmit old decisions.
	var claim outcomeRuntime
	var state *trialState
	err := api.writeTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, s *trialState, now time.Time) error {
		if len(s.Targets) == 0 || now.Before(rt.DueAt) || now.Before(rt.ClaimUntil) {
			return nil
		}
		rt.ClaimGen++
		rt.ClaimUntil = now.Add(ClaimLease)
		claim, state = *rt, s
		return rt.store(tx, s)
	})
	if err != nil || state == nil {
		return err
	}

	// A reset retries from a new head. Preserve the durable cursor until that succeeds.
	before := state.After
	if state.Reset {
		state.After = o.Position{}
		for i := range state.Targets {
			state.Targets[i].Start, state.Targets[i].Window = 0, o.Window{}
		}
	}
	a := api.observeTrial(ctx, state.Batch)
	standing := map[string]StandingAnswer{}
	if obs, ok := api.Seam.(Observer); ok && a.Complete {
		budget, cancel := context.WithTimeout(ctx, DefaultLockTimeout)
		defer cancel()
		for _, p := range state.Published {
			if _, asked := standing[p.Owner]; !asked {
				standing[p.Owner], _ = obs.Standing(budget, p.Owner)
			}
		}
	}
	now, err := api.dbNow(api.RDB.DB(ctx))
	if err != nil {
		return err
	}
	rows, err := state.evaluate(claim.TenantId, before, a, standing, now)
	if err != nil {
		return err
	}
	return api.writeTrial(ctx, func(tx *gorm.DB, rt *outcomeRuntime, old *trialState, at time.Time) error {
		// State equality checks every publication, window and the input position.
		if now.Before(rt.DueAt) || rt.ClaimGen != claim.ClaimGen || rt.State != claim.State || !at.Before(rt.ClaimUntil) {
			return ErrClaimLost
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		if !a.Complete {
			old.Reset = old.Reset || a.Reason == o.ResetRequired
			state = old
		}
		rt.DueAt, rt.ClaimUntil = now.Truncate(time.Minute).Add(time.Minute), time.Time{}
		if err := rt.store(tx, state); err != nil {
			return err
		}
		end, err := api.dbNow(tx)
		if err == nil && !end.Before(claim.ClaimUntil) {
			return ErrClaimLost
		}
		return err
	})
}

func trialSpec(t o.Target) (o.Spec, error) {
	return o.ParseCandidate([]byte(t.Spec))
}

type trialEvidence struct {
	Before, After o.Position
	Publication   publication
	Target        o.Target
	Standing      StandingAnswer
	BatchReason   o.Reason
	Result        o.Result
	Posts         []o.Post
	Complete      bool
}

func (s *trialState) evaluate(tenant string, before o.Position, a o.Answer, standing map[string]StandingAnswer, now time.Time) ([]OutcomeDecision, error) {
	rows := make([]OutcomeDecision, len(s.Targets))
	for i, t := range s.Targets {
		p := s.Published[t.Token]
		e := trialEvidence{Before: before, After: before, Publication: p, Target: t, Standing: standing[p.Owner], BatchReason: a.Reason}
		d := o.Decision{Action: o.Wait, Reason: string(a.Reason)}
		if a.Complete {
			r := a.Rows[i]
			// The first read after a baseline change has no binding to compare.
			if !s.Reset && r.Reason == "" && t.Window.Binding == "" && r.Facts != p.Baseline {
				r.Reason, r.Window = o.BaselineChanged, o.Window{}
			}
			if s.Reset || r.Reason == o.BaselineChanged {
				p.Head, p.Baseline, p.Since = a.Position, r.Facts, now
				e.Publication = p
			}
			e.After, e.Result = a.Position, r
			s.Targets[i].Window, s.Targets[i].Start = r.Window, 0
			spec, err := trialSpec(t)
			if err != nil {
				return nil, err
			}
			switch {
			case p.Refusal != "":
				d = o.Decision{Action: o.Refuse, Reason: p.Refusal}
			case r.Reason == o.BaselineChanged || r.Reason == o.Unavailable:
				d.Reason = string(r.Reason)
				s.Targets[i].Start = a.Position.Sequence
			case r.Reason != "":
				d = o.Decision{Action: o.Refuse, Reason: string(r.Reason)}
			case r.Window.Conflict != nil:
				d = o.Decision{Action: o.Refuse, Reason: "CONFLICT"}
			case r.AppliedAt().IsZero():
				d.Reason = "APPLIED"
			default:
				inputs := r.Window.Evidence(r.AppliedAt())
				d = o.Evaluate(spec, p.Baseline.Value, inputs, e.Posts, now)
				e.Complete = d.Action == o.Step || d.Action == o.Hold || d.Reason == "STREAK" ||
					d.Reason == "SETTLE" && inputs.FreshReadings(spec, now)
			}
			if d.Action == o.Refuse {
				p.Refusal = d.Reason
			}
			s.Published[t.Token] = p
		}
		raw, err := ledger.Canonical(e)
		if err != nil {
			return nil, err
		}
		row := OutcomeDecision{TenantScoped: rdb.TenantScoped{TenantId: tenant}, Token: t.Token, Version: int32(t.Version), EvaluatedAt: now, Evidence: string(raw), Action: string(d.Action), Reason: d.Reason}
		if d.Action == o.Step {
			row.Next = &d.Next
		}
		row.Digest, err = ledger.Digest(row)
		if err != nil {
			return nil, err
		}
		rows[i] = row
	}
	if a.Complete {
		s.After, s.Reset = a.Position, false
	}
	return rows, nil
}

func (r *Reconciler) outcomePass(ctx context.Context) error {
	tenants, err := r.API.RDB.TenantsWithMatching(ctx, &outcomeRuntime{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("due_at <> ? AND due_at <= ? AND claim_until <= ?", time.Time{}, rdb.WallNowExpr(db, r.API.now), rdb.WallNowExpr(db, r.API.now))
	})
	if err != nil {
		return err
	}
	_, err = core.ForEachTenantN(ctx, tenants, ReconcileWorkers, func(ctx context.Context, _ string) error {
		if !r.held() {
			return core.ErrStopSweep
		}
		ctx, cancel := context.WithTimeout(ctx, ClaimLease)
		defer cancel()
		return r.API.tickOutcomes(ctx)
	})
	return err
}
