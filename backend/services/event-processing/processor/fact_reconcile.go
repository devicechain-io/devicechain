// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

// factReconcileInterval is how often the leader compares its rule, active-version, roster and
// attribute projections with device-management and repairs what differs.
//
// 🔴 IT REPAIRS THE LOSS NO OTHER PATH CAN SEE: A FACT THAT NEVER REACHED THE STREAM. device-
// management announces a profile publish or rollback, a device create or re-type, and a threshold
// attribute change with ONE message each, sent after its transaction commits and best-effort — the
// change has committed and must not be failed by a wire problem. A broker disruption, or a restart
// between the commit and the send, therefore loses the announcement, and nothing redelivers a
// message that was never written. Before this sweep that silenced a whole profile (every device
// resolves the new version token and the registry held nothing under it), left a never-reporting
// device unwatched for silence, and kept a dynamic threshold at its old value — indefinitely, with
// the only remedy a republish. Like the geofence sweep, the trigger is the ABSENCE of an event,
// which is why it must be a timer.
//
// The cost per tenant is one read per page of each projection (see the Max…PageSize constants in
// device-management's model), plus one tenant listing per sweep; a tenant that diverges pays one
// conditional write per divergent row. Five minutes is the geofence sweep's trade.
const factReconcileInterval = 5 * time.Minute

// factSettle is how old device-management's instant for a change must be before the reconcile
// will act on a divergence it explains.
//
// The reconcile reads its own projection first and device-management second, so a change that
// commits between the two — or one whose fact is simply still in flight, published and not yet
// consumed — reads as a divergence without anything having been lost. Repairing it would be
// harmless (the fact, arriving later, finds the row already current) but COUNTING it would not: the
// repairs counter would read "notifications are being lost" on an instance that lost nothing, and
// an alert that fires on ordinary traffic is one operators learn to ignore. So a divergence whose
// device-management instant is newer than this is left for the next sweep. Two minutes is twice
// the fact consumers' AckWait: a fact that has not been consumed in that time is not in flight, it
// is lost or stuck, and repairing it is the point.
//
// A divergence that device-management cannot date — a row this service holds that device-
// management no longer has, i.e. a deletion — is instead confirmed across two consecutive sweeps
// (see absentSeen) before it is acted on.
const factSettle = 2 * time.Minute

// reconcileProjection names one projection the fact reconcile repairs, and is the label value of
// its two counters.
type reconcileProjection string

const (
	projectionTenants       reconcileProjection = "tenants"
	projectionRules         reconcileProjection = "rules"
	projectionProfileActive reconcileProjection = "profile_active"
	projectionRoster        reconcileProjection = "roster"
	projectionAttributes    reconcileProjection = "attributes"
)

// repairProjections are the label values of the repairs counter; failureProjections those of the
// failures counter (the active version is read in the same walk as the rules, so it fails with
// them, and the tenant listing can fail but repairs nothing).
var (
	repairProjections  = []reconcileProjection{projectionRules, projectionProfileActive, projectionRoster, projectionAttributes}
	failureProjections = []reconcileProjection{projectionTenants, projectionRules, projectionRoster, projectionAttributes}
)

// errReconcileShutdown reports that the term ended while the sweep was handing a repair to the
// loop. The repair itself is durable; the next term's startup reads the repaired projection.
var errReconcileShutdown = errors.New("fact reconcile interrupted by the end of the DETECT term")

// attributeKey identifies one threshold attribute.
type attributeKey struct {
	device, scope, key string
}

// absentSeen remembers, per projection and tenant, the rows this service held that device-
// management did NOT return on the previous sweep, exactly as they were observed. A row is
// tombstoned only when the next sweep finds it absent again AND unchanged: the deletion was then
// visible to two reads at least one interval apart, so it is not a fact merely in flight (device-
// management's own entity-deleted announcement is at-least-once and usually lands first).
//
// It is touched only by the sweep goroutine — one at a time, handed over by factReconciling — and
// by resetForTerm, after the previous term's sweep has been joined.
type absentSeen struct {
	roster     map[string]map[string]model.DeviceRoster
	attributes map[string]map[attributeKey]model.DeviceAttribute
	// A failed handoff stops this tenant's rule sweep, so at most one is
	// outstanding per tenant. Keep identities only, never stale definitions.
	ruleRetries map[string]pendingRuleRepair
}

type pendingRuleRepair struct {
	profile, version string
	// activeSince is when the version this retry installs became active in device-management.
	// It orders the retry against whatever the projection holds when it runs: only a version
	// that became active LATER supersedes it.
	activeSince time.Time
	tokens      []string
}

func newAbsentSeen() *absentSeen {
	return &absentSeen{
		roster:      make(map[string]map[string]model.DeviceRoster),
		attributes:  make(map[string]map[attributeKey]model.DeviceAttribute),
		ruleRetries: make(map[string]pendingRuleRepair),
	}
}

// keepOnly forgets the unconfirmed deletions of every tenant not in the listing, so a tenant that
// no longer exists does not hold its last sweep's rows until the term ends. Only a SUCCESSFUL
// listing prunes (a failed one reconciles nothing); a tenant that reappears starts its two-sweep
// confirmation again, which delays a tombstone and never hastens one.
func (a *absentSeen) keepOnly(tenants []string) {
	listed := make(map[string]bool, len(tenants))
	for _, t := range tenants {
		listed[t] = true
	}
	for t := range a.roster {
		if !listed[t] {
			delete(a.roster, t)
		}
	}
	for t := range a.attributes {
		if !listed[t] {
			delete(a.attributes, t)
		}
	}
	for t := range a.ruleRetries {
		if !listed[t] {
			delete(a.ruleRetries, t)
		}
	}
}

// startFactReconcile launches one fact sweep. It runs ON the single-writer loop (the ticker
// branch) and does no I/O itself.
//
// The split from runFactReconcile is the geofence sweep's, for the same reasons: device-
// management and user-management round trips must not stall every tenant's event processing, and
// the registry, the dead-man armer and the attribute view are loop-owned, so the sweep repairs the
// durable projections off the loop and hands each repair back through the doors a delivered fact
// uses (ruleUpdates, signalArmRecheck, signalAttrRecheck). One sweep at a time: a tick that finds
// one still running drops its own rather than stacking reads onto a peer that is evidently slow.
func (rp *ResolvedEventsProcessor) startFactReconcile() {
	if rp.DeviceManagement == nil {
		return
	}
	if !rp.factReconciling.CompareAndSwap(false, true) {
		return // a previous sweep is still running; let it finish rather than pile on
	}
	// Add from the loop goroutine, which itself holds a readerWG count until run() returns — so
	// this can never be the Add that races ExecuteStop's Wait up from zero.
	rp.readerWG.Add(1)
	go rp.runFactReconcile()
}

// runFactReconcile is the off-loop half of startFactReconcile.
func (rp *ResolvedEventsProcessor) runFactReconcile() {
	defer rp.readerWG.Done()
	defer rp.factReconciling.Store(false)
	// Group zero's loop can tick while a child is still restoring. The sweep
	// signals child channels and reads their armers, just like the shared fact
	// consumers, so it must wait for the same all-workers-built boundary.
	if rp.ruleRouting != nil && rp.ruleRouting.termReady != nil {
		select {
		case <-rp.ruleRouting.termReady:
		case <-rp.pctx().Done():
			return
		}
	}
	rp.reconcileFacts(rp.pctx())
}

// reconcileFacts compares every tenant's rule, active-version, roster and attribute projections
// with device-management and repairs what differs. It reports whether every tenant and projection
// completed.
//
// A failure is contained to the projection it happened in: logged with the tenant, counted, and
// the projection left exactly as it was — a failed or partial read never deletes anything, because
// only a COMPLETE answer from device-management can say a row is gone. A tenant being erased
// (rdb.ErrTenantPurged on a write) skips the rest of that tenant silently, as the fact consumers
// drop its facts. A failed tenant listing reconciles nothing at all.
func (rp *ResolvedEventsProcessor) reconcileFacts(ctx context.Context) bool {
	if rp.factAbsent == nil {
		rp.factAbsent = newAbsentSeen() // a processor assembled without its constructor
	}
	began := rp.clock.Now()
	settledBefore := began.Add(-factSettle)
	tenants, err := rp.DeviceManagement.Tenants(ctx)
	if err != nil {
		log.Error().Err(err).
			Msg("Unable to list tenants for the detection fact reconcile; nothing was compared with device-management this sweep.")
		rp.metrics.factReconcileFailed(projectionTenants)
		return false
	}
	rp.factAbsent.keepOnly(tenants)
	complete := true
	repaired := make(map[reconcileProjection]int)
	failed := make(map[reconcileProjection]int)
	steps := []struct {
		projection reconcileProjection
		run        func(context.Context, string, time.Time) (map[reconcileProjection]int, error)
	}{
		{projectionRules, rp.reconcileTenantRules},
		{projectionRoster, rp.reconcileTenantRoster},
		{projectionAttributes, rp.reconcileTenantAttributes},
	}
tenantLoop:
	for _, tenant := range tenants {
		for _, step := range steps {
			if ctx.Err() != nil {
				return false
			}
			counts, err := step.run(ctx, tenant, settledBefore)
			for p, n := range counts {
				repaired[p] += n
				rp.metrics.factRepaired(p, n)
			}
			switch {
			case err == nil:
			case errors.Is(err, errReconcileShutdown), ctx.Err() != nil:
				// The term ended mid-sweep: not a failure of the comparison, and the next
				// term's first tick sweeps again.
				return false
			case errors.Is(err, rdb.ErrTenantPurged):
				delete(rp.factAbsent.ruleRetries, tenant)
				log.Debug().Str("tenant", tenant).Msg("Skipping the fact reconcile for a tenant that is being erased.")
				continue tenantLoop
			default:
				log.Error().Err(err).Str("tenant", tenant).Str("projection", string(step.projection)).
					Msg("The detection fact reconcile could not compare a projection with device-management; it is left as it was and retried next sweep.")
				rp.metrics.factReconcileFailed(step.projection)
				failed[step.projection]++
				complete = false
			}
		}
	}
	ev := log.Debug()
	if len(repaired) > 0 || len(failed) > 0 {
		ev = log.Info()
	}
	ev.Int("tenants", len(tenants)).Interface("repaired", repaired).Interface("failed", failed).
		Dur("took", rp.clock.Now().Sub(began)).
		Msg("Compared the detection projections with device-management.")
	return complete
}

// reconcileTenantRules repairs one tenant's rule and active-version projections: for every
// published profile, the active version's rules and which version is active.
//
// Only a profile's ACTIVE version is reconciled. Superseded versions' rules are retained by design
// and a profile device-management no longer publishes is left as it is — the dead-man armer's
// documented residual — because neither changes what an event resolved now is evaluated against.
func (rp *ResolvedEventsProcessor) reconcileTenantRules(ctx context.Context, tenant string, settledBefore time.Time) (map[reconcileProjection]int, error) {
	counts := make(map[reconcileProjection]int)
	if rp.RuleStore == nil || rp.ProfileActiveStore == nil {
		return counts, nil
	}
	// This service's rows FIRST, device-management's second: every row read here was written from
	// a fact device-management sent after committing, so "held here, absent from a complete answer
	// read afterwards" means gone there.
	actives, err := rp.ProfileActiveStore.LoadTenant(ctx, tenant)
	if err != nil {
		return counts, err
	}
	heldRules, err := rp.RuleStore.LoadTenant(ctx, tenant)
	if err != nil {
		return counts, err
	}
	profiles, err := rp.DeviceManagement.ActiveProfiles(ctx, tenant)
	if err != nil {
		return counts, err
	}
	activeByProfile := make(map[string]model.ProfileActive, len(actives))
	for _, a := range actives {
		activeByProfile[a.ProfileToken] = a
	}
	rulesByVersion := make(map[string]map[string]model.DetectRule)
	for _, r := range heldRules {
		if rulesByVersion[r.ProfileVersionToken] == nil {
			rulesByVersion[r.ProfileVersionToken] = make(map[string]model.DetectRule)
		}
		rulesByVersion[r.ProfileVersionToken][r.RuleToken] = r
	}

	// A previous sweep may have committed the rows but failed to reload the
	// active version. The ordinary diff can no longer see those changes. Rebuild
	// just that handoff from this sweep's tenant-scoped rows, including removals.
	if retry, ok := rp.factAbsent.ruleRetries[tenant]; ok {
		if err := rp.RuleStore.CheckTenantFence(ctx, tenant); err != nil {
			return counts, err
		}
		// The rows above were read before the remote profile read, so a newer publication
		// may have been installed since. Decide from rows read NOW: if the profile's active
		// version has moved on, the live engine already holds what that fact installed and
		// this retry must not put an older version back over it.
		current, found, err := rp.ProfileActiveStore.Load(ctx, tenant, retry.profile)
		if err != nil {
			return counts, err
		}
		//
		// Only a LATER activation supersedes the retry. The version still active when the retry's
		// own activation failed — its predecessor — differs too, and dropping on that would lose
		// the rows the failed sweep committed: the ordinary diff below sees them as present and
		// skips them, so the version would go live without them. Installing the retry under the
		// predecessor's active version is harmless (superseded versions' rules are retained) and
		// the sweep below then activates the version itself.
		if found && current.ActiveVersionToken != retry.version && current.PublishedAt.After(retry.activeSince) {
			delete(rp.factAbsent.ruleRetries, tenant)
			goto sweep
		}
		fresh, err := rp.RuleStore.LoadTenant(ctx, tenant)
		if err != nil {
			return counts, err
		}
		retryRows := make(map[string]model.DetectRule)
		for _, r := range fresh {
			if r.ProfileVersionToken == retry.version {
				retryRows[r.RuleToken] = r
			}
		}
		var changed []dmcontract.PublishedDetectionRule
		var removed []string
		for _, token := range retry.tokens {
			if row, present := retryRows[token]; present {
				changed = append(changed, publishedRuleOf(row))
			} else {
				removed = append(removed, runtime.PublishedRuleID(tenant, retry.version, token))
			}
		}
		if err := rp.signalRuleRepair(ctx, tenant, retry.profile, retry.version, changed, removed); err != nil {
			return counts, err
		}
		delete(rp.factAbsent.ruleRetries, tenant)
	}

sweep:
	for _, p := range profiles {
		if p.ActiveSince.After(settledBefore) {
			continue // activated moments ago: its fact may be in flight (see factSettle)
		}
		// The rows and the active-version row are built by the SAME code a delivered fact is
		// persisted through, so a repair writes exactly what the lost fact would have.
		ev := &dmcontract.DetectionRulesPublishedEvent{ProfileVersionToken: p.VersionToken, Rules: p.Rules, PublishedAt: p.ActiveSince}
		wantActive, ok := profileActiveFromFact(tenant, ev)
		if !ok {
			log.Warn().Str("tenant", tenant).Str("version", p.VersionToken).
				Msg("Skipping a published profile whose version token is malformed.")
			continue
		}
		held := rulesByVersion[p.VersionToken]
		var changed []dmcontract.PublishedDetectionRule
		var removed []string
		retry := pendingRuleRepair{profile: wantActive.ProfileToken, version: p.VersionToken, activeSince: wantActive.PublishedAt}
		activeChanged := false
		// A write that committed before a later one failed is invisible to the next sweep's
		// ordinary diff, so any early return after one must leave the handoff to be retried.
		rememberRetry := func() {
			if len(retry.tokens) > 0 || activeChanged {
				rp.factAbsent.ruleRetries[tenant] = retry
			}
		}
		wanted := make(map[string]bool)
		for _, want := range factRuleRows(tenant, ev) {
			wanted[want.RuleToken] = true
			observed, present := held[want.RuleToken]
			if present && sameRuleRow(observed, want) {
				continue
			}
			var applied bool
			if present {
				applied, err = rp.RuleStore.ReplaceIf(ctx, &want, observed)
			} else {
				applied, err = rp.RuleStore.InsertIfAbsent(ctx, &want)
			}
			if err != nil {
				rememberRetry()
				return counts, err
			}
			if applied {
				changed = append(changed, publishedRuleOf(want))
				retry.tokens = append(retry.tokens, want.RuleToken)
			}
		}
		for token, observed := range held {
			if wanted[token] {
				continue
			}
			applied, err := rp.RuleStore.DeleteIf(ctx, observed)
			if err != nil {
				rememberRetry()
				return counts, err
			}
			if applied {
				removed = append(removed, observed.RuleId)
				retry.tokens = append(retry.tokens, token)
			}
		}
		counts[projectionRules] += len(changed) + len(removed)

		if observed, present := activeByProfile[wantActive.ProfileToken]; !present {
			activeChanged, err = rp.ProfileActiveStore.InsertIfAbsent(ctx, wantActive)
		} else if observed.ActiveVersionToken != wantActive.ActiveVersionToken {
			activeChanged, err = rp.ProfileActiveStore.ReplaceIf(ctx, wantActive, observed)
		}
		if err != nil {
			rememberRetry()
			return counts, err
		}
		if activeChanged {
			counts[projectionProfileActive]++
		}
		if len(changed) > 0 || len(removed) > 0 || activeChanged {
			if err := rp.signalRuleRepair(ctx, tenant, wantActive.ProfileToken, p.VersionToken, changed, removed); err != nil {
				rememberRetry()
				return counts, err
			}
		}
	}
	return counts, nil
}

// sameRuleRow reports whether a held rule row already says what device-management says: the same
// rule (dmcontract.SameRuleDefinition — never a byte comparison) under the same group scope.
func sameRuleRow(held, want model.DetectRule) bool {
	return dmcontract.SameRuleDefinition(held.Definition, want.Definition) &&
		held.EntityGroupToken == want.EntityGroupToken &&
		held.EntityGroupVersion == want.EntityGroupVersion
}

// publishedRuleOf turns a projection row back into the rule a fact carries.
func publishedRuleOf(row model.DetectRule) dmcontract.PublishedDetectionRule {
	return dmcontract.PublishedDetectionRule{
		Token:              row.RuleToken,
		Definition:         row.Definition,
		EntityGroupToken:   row.EntityGroupToken,
		EntityGroupVersion: row.EntityGroupVersion,
	}
}

// signalRuleRepair hands a repaired profile version to the loop exactly as handleRuleFact hands a
// delivered one: fences first, then the compiled rules and the authoritative active version in one
// ruleUpdate, so applyRuleUpdate installs the rules before it arms against them.
func (rp *ResolvedEventsProcessor) signalRuleRepair(ctx context.Context, tenant, profileToken, versionToken string,
	changed []dmcontract.PublishedDetectionRule, removed []string) error {
	owner, err := rp.ruleWorker(tenant)
	if err != nil {
		rp.refuseRulePlacement(err)
		return err
	}
	rp = owner
	// Taken BEFORE the fence check below: an eviction the worker applies after this point moves
	// the mark, and the worker then refuses the update (see installMark). One applied before it
	// was asked for behind a planted fence, which the check below reads.
	mark := rp.installMarkFor(tenant)
	compiled, _ := runtime.CompilePublishedRules(tenant, versionToken, changed)
	if !rp.seedFencesForPublishedRules(compiled) {
		return errReconcileShutdown
	}
	var active *runtime.ActiveEntry
	if rp.armer != nil {
		row, found, err := rp.ProfileActiveStore.Load(ctx, tenant, profileToken)
		if err != nil {
			return err
		}
		if found {
			active = &runtime.ActiveEntry{Tenant: row.Tenant, ProfileToken: row.ProfileToken,
				ActiveVersionToken: row.ActiveVersionToken, PublishedAt: row.PublishedAt}
		}
	}
	// The sweep's own fence check ran before the remote and database reads above. This one
	// covers a purge that began since; one that reaches the worker after it is caught there,
	// by the mark.
	if err := rp.RuleStore.CheckTenantFence(ctx, tenant); err != nil {
		return err
	}
	select {
	case rp.ruleUpdates <- ruleUpdate{upserts: compiled, removals: removed, active: active, mark: &mark}:
		return nil
	case <-rp.pctx().Done():
		return errReconcileShutdown
	}
}

// reconcileTenantRoster repairs one tenant's device roster: a device device-management has and
// this service does not (or holds under another profile, or holds as deleted) is re-rostered; a
// device this service holds live and device-management no longer has is tombstoned once two sweeps
// agree it is gone. Each repaired device is re-checked on the loop, which re-reads the projection —
// so the dead-man armer arms or disarms it exactly as a delivered fact would.
//
// Identity, not the instant, decides a divergence: a row on the right profile is left alone even
// if its membership instant differs, because the armer's deadline only moves forward and a
// same-profile difference re-arms nothing. That is also what keeps an upgrade quiet — rows written
// before device-management stored the instant differ from it only in the instant.
//
// One residual belongs to the rolling upgrade alone: a device-management replica still on the
// previous release re-types a device without writing expected_since, so an instant stored by an
// earlier re-type goes stale. A LOST roster fact repaired in that window carries the stale
// membership instant, and the dead-man can then fire without the fresh grace a re-type grants.
// Once every replica runs this release, every re-type and re-point stores the instant.
func (rp *ResolvedEventsProcessor) reconcileTenantRoster(ctx context.Context, tenant string, settledBefore time.Time) (map[reconcileProjection]int, error) {
	counts := make(map[reconcileProjection]int)
	if _, err := rp.ruleWorker(tenant); err != nil {
		rp.refuseRulePlacement(err)
		return counts, err
	}
	if rp.RosterStore == nil {
		return counts, nil
	}
	heldRows, err := rp.RosterStore.LoadTenant(ctx, tenant)
	if err != nil {
		return counts, err
	}
	entries, err := rp.DeviceManagement.Roster(ctx, tenant)
	if err != nil {
		return counts, err
	}
	held := make(map[string]model.DeviceRoster, len(heldRows))
	for _, r := range heldRows {
		held[r.DeviceToken] = r
	}
	seen := make(map[string]bool, len(entries))
	var changed []string
	tombstoned := make(map[string]bool)
	// Every committed row is handed to the loop, including when a later write fails: the next
	// sweep finds a committed row already current and would never signal it.
	signal := func() error {
		counts[projectionRoster] = len(changed)
		for _, token := range changed {
			// A tombstone also forgets the device's keyed detection state, as a delivered deletion
			// does (handleEntityDeletedFact): a device re-created under the token would otherwise
			// inherit the deleted one's raised latch. Signalled after the tombstone is persisted,
			// since the loop decides what to drop from the row.
			if tombstoned[token] && !rp.signalSeriesDrop(tenant, token) {
				return errReconcileShutdown
			}
			if !rp.signalArmRecheck(tenant, token) {
				return errReconcileShutdown
			}
		}
		return nil
	}
	failed := func(err error) (map[reconcileProjection]int, error) {
		if serr := signal(); serr != nil {
			return counts, serr
		}
		return counts, err
	}
	for _, e := range entries {
		seen[e.DeviceToken] = true
		// The roster consumer's own drop rule: what the live path refuses, the repair path does
		// not write.
		if reason, bad := rosterFactPoison(&dmcontract.DeviceRosterEvent{DeviceToken: e.DeviceToken,
			ProfileToken: e.ProfileToken, ExpectedSince: e.ExpectedSince}); bad {
			log.Warn().Str("tenant", tenant).Str("device", e.DeviceToken).Str("reason", reason).
				Msg("Skipping a device-management roster entry the roster consumer would drop.")
			continue
		}
		observed, present := held[e.DeviceToken]
		if present && !observed.Deleted && observed.ProfileToken == e.ProfileToken {
			continue
		}
		if e.ExpectedSince.After(settledBefore) {
			continue // a membership that began moments ago: its fact may be in flight
		}
		want := &model.DeviceRoster{Tenant: tenant, DeviceToken: e.DeviceToken, ProfileToken: e.ProfileToken, ExpectedSince: e.ExpectedSince}
		var applied bool
		if present {
			applied, err = rp.RosterStore.ReplaceIf(ctx, want, observed)
		} else {
			applied, err = rp.RosterStore.InsertIfAbsent(ctx, want)
		}
		if err != nil {
			return failed(err)
		}
		if applied {
			changed = append(changed, e.DeviceToken)
		}
	}
	previous := rp.factAbsent.roster[tenant]
	next := make(map[string]model.DeviceRoster)
	for token, observed := range held {
		if observed.Deleted || seen[token] {
			continue
		}
		if before, ok := previous[token]; !ok || !sameRosterRow(before, observed) {
			next[token] = observed // first sighting: confirm on the next sweep
			continue
		}
		applied, err := rp.RosterStore.TombstoneIf(ctx, observed)
		if err != nil {
			return failed(err)
		}
		if applied {
			changed = append(changed, token)
			tombstoned[token] = true
		}
	}
	rp.factAbsent.roster[tenant] = next
	return counts, signal()
}

// sameRosterRow reports whether two reads of a roster row saw the same row.
func sameRosterRow(a, b model.DeviceRoster) bool {
	return a.Deleted == b.Deleted && a.ProfileToken == b.ProfileToken &&
		a.ExpectedSince.Equal(b.ExpectedSince) && a.LastEventAt.Equal(b.LastEventAt)
}

// reconcileTenantAttributes repairs one tenant's threshold-attribute projection, by the same rules
// as the roster: a value device-management has and this service does not (or holds as another
// value, or as removed) is written; a value this service holds live and device-management no
// longer has is tombstoned once two sweeps agree. Identity is the value — a row holding the right
// number is left alone whatever its instant. Each repaired device's view entry is re-read on the
// loop, as after a delivered fact.
func (rp *ResolvedEventsProcessor) reconcileTenantAttributes(ctx context.Context, tenant string, settledBefore time.Time) (map[reconcileProjection]int, error) {
	if _, err := rp.ruleWorker(tenant); err != nil {
		rp.refuseRulePlacement(err)
		return nil, err
	}
	counts := make(map[reconcileProjection]int)
	if rp.AttributeStore == nil {
		return counts, nil
	}
	heldRows, err := rp.AttributeStore.LoadTenant(ctx, tenant)
	if err != nil {
		return counts, err
	}
	entries, err := rp.DeviceManagement.ThresholdAttributes(ctx, tenant)
	if err != nil {
		return counts, err
	}
	held := make(map[attributeKey]model.DeviceAttribute, len(heldRows))
	for _, r := range heldRows {
		held[attributeKey{r.DeviceToken, r.Scope, r.AttrKey}] = r
	}
	seen := make(map[attributeKey]bool, len(entries))
	changed := make(map[string]bool)
	// As for the roster: a committed value reaches the live view even when a later write fails.
	signal := func() error {
		for device := range changed {
			if !rp.signalAttrRecheck(tenant, device) {
				return errReconcileShutdown
			}
		}
		return nil
	}
	failed := func(err error) (map[reconcileProjection]int, error) {
		if serr := signal(); serr != nil {
			return counts, serr
		}
		return counts, err
	}
	for _, e := range entries {
		k := attributeKey{e.DeviceToken, e.Scope, e.AttrKey}
		seen[k] = true
		// The attribute consumer's own drop rule: what the live path refuses, the repair path
		// does not write.
		if reason, bad := attributeFactPoison(&dmcontract.DeviceAttributeEvent{DeviceToken: e.DeviceToken,
			AttrKey: e.AttrKey, Scope: e.Scope, Value: e.Value, UpdatedAt: e.UpdatedAt}); bad {
			log.Warn().Str("tenant", tenant).Str("device", e.DeviceToken).Str("key", e.AttrKey).Str("reason", reason).
				Msg("Skipping a device-management threshold attribute the attribute consumer would drop.")
			continue
		}
		observed, present := held[k]
		if present && !observed.Deleted && observed.Value == e.Value {
			continue
		}
		if e.UpdatedAt.After(settledBefore) {
			continue // written moments ago: its fact may be in flight
		}
		want := &model.DeviceAttribute{Tenant: tenant, DeviceToken: e.DeviceToken, Scope: e.Scope,
			AttrKey: e.AttrKey, Value: e.Value, LastEventAt: e.UpdatedAt}
		var applied bool
		if present {
			applied, err = rp.AttributeStore.ReplaceIf(ctx, want, observed)
		} else {
			applied, err = rp.AttributeStore.InsertIfAbsent(ctx, want)
		}
		if err != nil {
			return failed(err)
		}
		if applied {
			counts[projectionAttributes]++
			changed[e.DeviceToken] = true
		}
	}
	previous := rp.factAbsent.attributes[tenant]
	next := make(map[attributeKey]model.DeviceAttribute)
	for k, observed := range held {
		if observed.Deleted || seen[k] {
			continue
		}
		if before, ok := previous[k]; !ok || !sameAttributeRow(before, observed) {
			next[k] = observed // first sighting: confirm on the next sweep
			continue
		}
		applied, err := rp.AttributeStore.TombstoneIf(ctx, observed)
		if err != nil {
			return failed(err)
		}
		if applied {
			counts[projectionAttributes]++
			changed[k.device] = true
		}
	}
	rp.factAbsent.attributes[tenant] = next
	return counts, signal()
}

// sameAttributeRow reports whether two reads of an attribute row saw the same row.
func sameAttributeRow(a, b model.DeviceAttribute) bool {
	return a.Deleted == b.Deleted && a.Value == b.Value && a.LastEventAt.Equal(b.LastEventAt)
}
