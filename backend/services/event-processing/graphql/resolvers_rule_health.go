// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

// Rule-health status values (mirror the RuleStatus enum in schema.graphql).
const (
	statusActive       = "ACTIVE"
	statusCompileError = "COMPILE_ERROR"
)

// firingsWithheld is what a caller without location:read is told about a rule that reads a position.
const firingsWithheld = "When and how often this rule fired is withheld: it needs location:read."

// RuleHealth resolves the per-rule health of a device profile's ACTIVE published version
// (ADR-051 slice 7b): for each live DETECT rule it composes a status from a re-compile check
// and joins the durable RuleStat firing projection for last-fired / fire-count. It is
// tenant-scoped to the caller's tenant (the storage-layer predicate, injected from the
// tenant the stores put in the context) and gated on device:read — the least-privilege
// authority for a read over the profile aggregate the rules belong to.
func (r *SchemaResolver) RuleHealth(ctx context.Context, args struct {
	ProfileToken string
}) ([]*RuleHealthResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	if r.Profiles == nil || r.DetectRules == nil || r.RuleStats == nil {
		// The stores are wired in production (main.go); only a bare resolver on the
		// pure-validation path lacks them. Fail closed rather than panic if that changes.
		return nil, fmt.Errorf("rule health: not available")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		// Fail closed: a tenant-scoped read with no tenant in context must not run — the
		// same tenant source the platform's storage-scope callback uses.
		return nil, core.ErrNoTenant
	}

	// Resolve the profile's active version; an unpublished profile has no live rules.
	active, found, err := r.Profiles.Load(ctx, tenant, args.ProfileToken)
	if err != nil {
		return nil, fmt.Errorf("rule health: load active profile version: %w", err)
	}
	if !found {
		return []*RuleHealthResolver{}, nil
	}

	rulesRows, err := r.DetectRules.LoadByProfileVersion(ctx, tenant, active.ActiveVersionToken)
	if err != nil {
		return nil, fmt.Errorf("rule health: load rules: %w", err)
	}
	ids := make([]string, len(rulesRows))
	for i, rr := range rulesRows {
		ids[i] = rr.RuleId
	}
	stats, err := r.RuleStats.LoadByIDs(ctx, tenant, ids)
	if err != nil {
		return nil, fmt.Errorf("rule health: load stats: %w", err)
	}
	// A rollback can make a version active again after the stranded-stat sweep removed its
	// history; the counts then cover only the fires since, and the row says so.
	sweptAt, swept, err := r.RuleStats.LoadSweptAt(ctx, tenant, active.ActiveVersionToken)
	if err != nil {
		return nil, fmt.Errorf("rule health: load sweep record: %w", err)
	}

	// Share the same platform compile limits the publish gate + runtime use, so the recompile
	// check agrees with what the engine would accept.
	limits := rules.DefaultLimits()
	canLocate := auth.Authorize(ctx, auth.LocationRead) == nil
	out := make([]*RuleHealthResolver, 0, len(rulesRows))
	for _, rr := range rulesRows {
		stat, hasStat := stats[rr.RuleId]
		rh := buildRuleHealth(rr, stat, hasStat, limits, canLocate)
		if swept {
			rh.historyRemovedAt = sweptAt
			rh.historyRemoved = true
		}
		out = append(out, rh)
	}
	return out, nil
}

// buildRuleHealth composes one rule's health row: its name (from the authored definition), a
// status from re-decoding+compiling the stored definition under current limits, and the joined
// firing stats. A projected rule compiled at publish (publish fails closed otherwise), so
// COMPILE_ERROR here means it stopped compiling AFTER publish — e.g. a lowered maxRuleDurationSeconds.
//
// When a rule that reads a position fired says where a device was. A caller without location:read gets
// no firing stats for one, nor for a rule that does not compile and so cannot be judged, which is what
// detectionStream leaves out (positionFilter). The message says they are withheld.
func buildRuleHealth(rr model.DetectRule, stat model.RuleStat, hasStat bool, limits rules.Limits, canLocate bool) *RuleHealthResolver {
	rh := &RuleHealthResolver{
		ruleID:    rr.RuleId,
		ruleToken: rr.RuleToken,
		name:      rr.RuleToken,
		status:    statusActive,
	}
	readsPosition := true
	decoded, derr := rules.Decode([]byte(rr.Definition))
	if derr != nil {
		rh.status = statusCompileError
		rh.message = derr.Error()
	} else {
		if decoded.Name != "" {
			rh.name = decoded.Name
		}
		decoded.ID = rr.RuleId // Compile requires a non-empty id (anchors its messages)
		if compiled, cerr := rules.Compile(decoded, limits); cerr != nil {
			rh.status = statusCompileError
			rh.message = cerr.Error()
		} else {
			readsPosition = compiled.RequiresPosition
		}
	}
	if readsPosition && !canLocate {
		rh.message = strings.TrimSpace(rh.message + " " + firingsWithheld)
		return rh
	}
	if hasStat {
		rh.fireCount = stat.FireCount
		rh.lastFiredAt = stat.LastFiredAt
		rh.lastSignal = stat.LastEdge
		rh.hasFired = true
	}
	return rh
}

// RuleHealthResolver resolves one RuleHealth. Firing fields are zero-valued until a rule
// fires; hasFired distinguishes "never fired" (null last-fired / null signal) from a real fire.
type RuleHealthResolver struct {
	ruleID      string
	ruleToken   string
	name        string
	status      string
	message     string
	hasFired    bool
	fireCount   int64
	lastFiredAt time.Time
	lastSignal  string
	// historyRemoved is set when the stranded-stat sweep removed this version's firing history
	// at historyRemovedAt (the version was superseded and later made active again).
	historyRemoved   bool
	historyRemovedAt time.Time
}

// HistoryRemovedAt returns when the rule's firing history was removed, or null when it never was.
func (r *RuleHealthResolver) HistoryRemovedAt() *string {
	if !r.historyRemoved {
		return nil
	}
	s := r.historyRemovedAt.UTC().Format(time.RFC3339Nano)
	return &s
}

func (r *RuleHealthResolver) RuleId() string    { return r.ruleID }
func (r *RuleHealthResolver) RuleToken() string { return r.ruleToken }
func (r *RuleHealthResolver) Name() string      { return r.name }
func (r *RuleHealthResolver) Status() string    { return r.status }

// FireCount is int32 for the GraphQL Int scalar; a lifetime edge-triggered count cannot
// realistically reach 2^31, but clamp rather than wrap negative on the pathological case.
func (r *RuleHealthResolver) FireCount() int32 {
	if r.fireCount > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(r.fireCount)
}

// LastFiredAt returns the RFC3339Nano fire time, or null when the rule has never fired.
func (r *RuleHealthResolver) LastFiredAt() *string {
	if !r.hasFired {
		return nil
	}
	s := r.lastFiredAt.UTC().Format(time.RFC3339Nano)
	return &s
}

// LastSignal returns the last fire's edge, or null when the rule has never fired.
func (r *RuleHealthResolver) LastSignal() *string {
	if !r.hasFired {
		return nil
	}
	s := r.lastSignal
	return &s
}

// Message returns the compile diagnostic when status is COMPILE_ERROR, and that the firing stats are
// withheld when they are; else null.
func (r *RuleHealthResolver) Message() *string {
	if r.message == "" {
		return nil
	}
	s := r.message
	return &s
}
