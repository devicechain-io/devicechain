// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	emmodel "github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

// AnchorReconciliationSweep is the low-frequency backstop of ADR-044 decision 3: it
// periodically drops event_anchors rows whose referenced entity no longer resolves
// in device-management, catching any entity-deletion event missed during an outage
// or re-created inside the ingest cache window. The primary path is the
// entity.deleted consumer (EntityAnchorReconciler); this sweep only cleans what that
// missed.
//
// It fails SAFE: if device-management is unreachable it skips the tenant rather than
// treating every ref as absent (which would delete all its anchors) — an orphan
// lingers until the next run instead of a reachable-but-down owner nuking the set.
type AnchorReconciliationSweep struct {
	// The embedded task supplies the lifecycle octet and the pass schedule, and its
	// metrics are how an operator sees this backstop running at all — before it, a
	// sweep that skipped every tenant because device-management was down logged a
	// warning per tenant and was otherwise indistinguishable from a clean one.
	*core.PeriodicTask

	Microservice *core.Microservice
	Api          emmodel.EventManagementApi
	client       *svcclient.Client
	dmURL        string
	now          func() time.Time // nil uses time.Now; fixed for each tenant pass
}

// NewAnchorReconciliationSweep builds the sweep. client resolves entity existence
// against device-management at dmURL; interval is the tick period.
func NewAnchorReconciliationSweep(ms *core.Microservice, api emmodel.EventManagementApi,
	client *svcclient.Client, dmURL string, interval time.Duration, callbacks core.LifecycleCallbacks) *AnchorReconciliationSweep {
	s := &AnchorReconciliationSweep{Microservice: ms, Api: api, client: client, dmURL: dmURL}
	s.PeriodicTask = core.NewPeriodicTask(ms.FunctionalArea, "anchor-sweep", interval,
		s.runOnce, callbacks, ms.NewPeriodicTaskMetrics("anchor_sweep"))
	return s
}

// runOnce sweeps every tenant that currently has anchors.
//
// 🔑 IT REPORTS WHAT IT MANAGED, and the three answers are not decoration. A sweep that
// could not reach device-management skips every tenant — by design, because deleting on an
// unconfirmed absence would erase a live tenant's whole anchor set — and before this it said
// so only in a warning per tenant. The backstop being down for a week looked exactly like the
// backstop finding nothing, which is the state it is normally in.
//
// The same pass then repairs the device-token holders (repairHolders), within the same
// interval: the anchors first, because they are what this sweep has always been for.
func (s *AnchorReconciliationSweep) runOnce(ctx context.Context) error {
	tenants, err := s.Api.DistinctAnchorTenants(ctx)
	if err != nil {
		return fmt.Errorf("listing tenants with anchors: %w", err)
	}
	_, anchorErr := core.ForEachTenant(ctx, tenants, func(tctx context.Context, tenant string) error {
		return s.sweepTenant(tctx, tenant)
	})
	if ctx.Err() != nil {
		return errors.Join(anchorErr, ctx.Err())
	}
	return errors.Join(anchorErr, s.repairHolders(ctx))
}

// repairHolders is the backstop for the device-roster fact, which device-management publishes
// best-effort: for every deleted device token not yet known to be held again, it asks
// device-management whether the token resolves to a device now and, for each that does, records
// the token's held-since as EXACTLY the deletion it asked about. A device found existing after
// that deletion is a re-created one, which is all the bound needs to know.
//
// 🔴 IT RECORDS THE DELETION'S TIME, NEVER ITS OWN CLOCK. The re-created device may itself be
// being deleted while the question is in flight (its deletion stamped, not yet committed, or not
// yet consumed here). Recording "now" could then sit at or after that newer deletion, and the
// bound would stay on for a token that is only deleted again, cutting its history. Recording
// the old deletion's time means any newer deletion, whatever the clocks, moves past it.
//
// It pages and batches like the anchor walk (one existence query per page of tokens) and fails
// safe the same way: a page device-management could not answer ends the tenant and records
// nothing. Confirmed absences back off from one hour to seven days, durably per deletion.
// Roster facts still record holders immediately; a missed fact is caught on the next due
// pass (at most seven days plus the sweep interval, assuming successful passes).
// No token is permanently skipped. Old pods ignore this schedule during a rolling upgrade.
func (s *AnchorReconciliationSweep) repairHolders(ctx context.Context) error {
	tenants, err := s.Api.DeletedDeviceTokenTenants(ctx)
	if err != nil {
		return fmt.Errorf("listing tenants with deleted entities: %w", err)
	}
	_, err = core.ForEachTenant(ctx, tenants, func(tctx context.Context, tenant string) error {
		return s.repairTenantHolders(ctx, core.WithTenant(tctx, tenant), tenant)
	})
	return err
}

func (s *AnchorReconciliationSweep) repairTenantHolders(ctx, tctx context.Context, tenant string) error {
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now().UTC()
	}
	var cursor string
	var watch cursorWatch
	var recorded int
	for {
		if err := watch.advancing(cursor); err != nil {
			return err
		}
		page, err := s.Api.UnheldDeletedDeviceTokensAfter(tctx, cursor, now)
		if err != nil {
			return fmt.Errorf("reading deleted device tokens: %w", err)
		}
		if len(page) == 0 {
			break
		}
		cursor = page[len(page)-1].Token
		refs := make([]emmodel.AnchorRef, len(page))
		for i, d := range page {
			refs[i] = emmodel.AnchorRef{Type: string(entity.TypeDevice), Token: d.Token}
		}
		existing := make(map[string]bool, len(refs))
		if err := s.resolveChunk(ctx, tenant, refs, existing); err != nil {
			log.Warn().Err(err).Str("tenant", tenant).
				Msg("Device-token holder repair: device-management unreachable; skipping tenant")
			return fmt.Errorf("%w: %v", errUnresolved, err)
		}
		for _, d := range page {
			if !existing[refKey(string(entity.TypeDevice), d.Token)] {
				if err := s.Api.RecordDeviceTokenAbsent(tctx, d, now); err != nil {
					return fmt.Errorf("recording absent device token %q: %w", d.Token, err)
				}
				continue
			}
			if err := s.Api.RecordDeviceTokenHeld(tctx, d.Token, d.DeletedTime); err != nil {
				return fmt.Errorf("recording that device token %q is held again: %w", d.Token, err)
			}
			recorded++
		}
	}
	if recorded > 0 {
		log.Info().Str("tenant", tenant).Int("tokens", recorded).
			Msg("Device-token holder repair recorded re-created device tokens a roster fact had not")
	}
	return nil
}

// sweepTenant reconciles one tenant's anchors against device-management, ONE PAGE AT A
// TIME.
//
// 🔴 IT USED TO LOAD THE WHOLE TENANT FIRST, and that is the defect this shape exists to
// close. It read every distinct target, then every distinct source device, deduped them
// into a map, then built a second map of everything that still existed — three
// structures all proportional to how much the tenant has anchored, all live at once,
// before a single orphan had been deleted. Nothing bounds that number. It chunked the
// OUTBOUND query at 500 and left the read that filled it unbounded, so the cap sat on
// the one part that was never going to be the problem.
//
// Resolve each ref page first. Only absent refs need row reads, and each key page
// is rechecked before deleting its pinned identities.
//
// 🔴 ON FAILING SAFE, WHICH NOW MEANS SOMETHING SLIGHTLY DIFFERENT. An unreachable
// device-management still aborts the tenant rather than treating every ref as absent —
// that has not changed, and it is the whole reason this backstop cannot be written the
// obvious way. What has changed is that pages already reconciled STAY reconciled. That
// is not a weakening: every deletion it made was justified by a successful existence
// check on that ref, so no deletion rests on the answer that never came. The alternative
// — discarding a tenant's completed work because its last page failed — would make a
// large tenant unsweepable by a single flaky call.
func (s *AnchorReconciliationSweep) sweepTenant(ctx context.Context, tenant string) error {
	tctx := core.WithTenant(ctx, tenant)

	// Each walk is a closure over its own cursor, so the loop below does not have to
	// know that one is keyed by a pair and the other by a single token.
	//
	// 🔑 A REF IN BOTH SOURCES IS EXAMINED TWICE, ON PURPOSE. A device is an anchor
	// source, and for a tracked device→device relationship it is a target as well, so
	// the two pages overlap. Collapsing that overlap is exactly what the old in-memory
	// map bought, and it is not worth buying back: it keeps each walk independently bounded.
	var lastType, lastToken, lastDevice string
	var targets, devices cursorWatch
	walks := []struct {
		what string
		next func() ([]emmodel.AnchorRef, error)
	}{
		{"anchor targets", func() ([]emmodel.AnchorRef, error) {
			if err := targets.advancing(lastType, lastToken); err != nil {
				return nil, err
			}
			page, err := s.Api.DistinctAnchorTargetsAfter(tctx, lastType, lastToken)
			if err != nil || len(page) == 0 {
				return page, err
			}
			last := page[len(page)-1]
			lastType, lastToken = last.Type, last.Token
			return page, nil
		}},
		{"source devices", func() ([]emmodel.AnchorRef, error) {
			if err := devices.advancing(lastDevice); err != nil {
				return nil, err
			}
			page, err := s.Api.DistinctAnchorDeviceTokensAfter(tctx, lastDevice)
			if err != nil || len(page) == 0 {
				return page, err
			}
			lastDevice = page[len(page)-1].Token
			return page, nil
		}},
	}

	var removed int64
	var deleteErr error
	for _, walk := range walks {
		for {
			// An EMPTY page ends a source, not a SHORT one. A short page is the common
			// way to spell this, and it would make the processor depend on the page size
			// the model package chose — two constants that must agree, in different
			// modules, with a silently truncated sweep if they ever stop agreeing. One
			// extra query per source is the whole price of not having that.
			page, err := walk.next()
			if err != nil {
				log.Error().Err(err).Str("tenant", tenant).Str("walk", walk.what).
					Msg("Anchor sweep: failed to read a page of refs")
				return err
			}
			if len(page) == 0 {
				break
			}
			n, err := s.reconcilePage(ctx, tctx, tenant, page)
			removed += n
			if err != nil {
				// Two of the three outcomes END the tenant, and only one is accumulated.
				// An unresolved page means the next one cannot be trusted either; a
				// cancelled context means the pass is over. Anchor read and delete errors
				// still surface, but do not stop the next independent ref page.
				if errors.Is(err, errUnresolved) || ctx.Err() != nil {
					return err
				}
				deleteErr = err
			}
		}
	}

	if removed > 0 {
		log.Info().Str("tenant", tenant).Int64("anchorsRemoved", removed).
			Msg("Anchor sweep reconciled orphaned anchors")
	}
	return deleteErr
}

// errUnresolved marks the one failure that must abort the tenant rather than be
// accumulated: device-management could not say which of these refs still exist, and
// deleting on an unconfirmed absence would erase a live tenant's anchors wholesale.
var errUnresolved = errors.New("entity existence could not be resolved")

// cursorWatch refuses to make the same request twice, which is this walk's termination
// argument written down and checked.
//
// 🔴 IT WATCHES THE REQUESTS, NOT THE RESPONSES, AND THE FIRST VERSION GOT THAT WRONG.
// The obvious guard compares the page that came back against the cursor that asked for
// it, and it cannot see the defect it exists for: when the cursor variable is never
// updated, every response looks like progress against a cursor frozen at the start, so
// the check passes on every iteration while the loop spins forever. Verified — the
// mutant that deleted the cursor assignment sailed through that guard and hung the test
// run. What has to be strictly increasing is the sequence of cursors actually SENT, so
// that is what this remembers.
//
// 🔴 IT COMPARES THE KEY'S PARTS, NOT A JOINED STRING. refKey's "type|token" spelling is
// built for a map, where any injective encoding will do; as an ORDER it is wrong, because
// '|' is 0x7C and sorts after every letter — so "customer|cust-003" does not compare
// greater than the initial cursor "|", and an earlier draft refused a correctly advancing
// read on its very first page. Compare the parts in order, the way the database was asked
// to sort them.
//
// The failure it prevents is not a wrong answer. It is a pass that never returns,
// re-reading page one forever against the database, inside a periodic task with no other
// bound on how long a pass may take — and a test cannot report that either, it hangs
// instead of failing.
type cursorWatch struct {
	used  []string
	begun bool
}

func (c *cursorWatch) advancing(key ...string) error {
	if c.begun && !strictlyAfter(c.used, key) {
		return fmt.Errorf("the anchor walk is about to ask for cursor %q again, having "+
			"already asked for %q — the read's ordering and its keyset filter disagree, and "+
			"sweeping on would re-read the same page forever",
			strings.Join(key, "/"), strings.Join(c.used, "/"))
	}
	c.used = append(c.used[:0:0], key...)
	c.begun = true
	return nil
}

// strictlyAfter reports whether key sorts after prev, comparing part by part.
func strictlyAfter(prev, key []string) bool {
	for i := range key {
		if key[i] != prev[i] {
			return key[i] > prev[i]
		}
	}
	return false
}

// reconcilePage resolves one ref page and deletes bounded pages of confirmed orphan keys.
func (s *AnchorReconciliationSweep) reconcilePage(ctx, tctx context.Context,
	tenant string, refs []emmodel.AnchorRef) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	absent, err := s.absentAnchorRefs(ctx, tenant, refs)
	if err != nil {
		return 0, err
	}

	var after *emmodel.EventAnchor
	var removed int64
	var deleteErr error
	for len(absent) > 0 {
		rows, err := s.Api.AnchorKeysForSweep(tctx, absent, after)
		if err != nil {
			return removed, fmt.Errorf("pinning anchors: %w", err)
		}
		if len(rows) == 0 {
			break
		}
		last := rows[len(rows)-1]
		after = &last
		full := len(rows) == emmodel.AnchorKeyPageSize

		absent, err = s.absentAnchorRefs(ctx, tenant, absent)
		if err != nil {
			return removed, err
		}
		confirmed := make(map[emmodel.AnchorRef]bool, len(absent))
		for _, ref := range absent {
			confirmed[ref] = true
		}
		orphans := slices.DeleteFunc(rows, func(row emmodel.EventAnchor) bool {
			target := emmodel.AnchorRef{Type: row.AnchorType, Token: row.AnchorToken}
			source := emmodel.AnchorRef{Type: string(entity.TypeDevice), Token: row.DeviceToken}
			return !confirmed[target] && !confirmed[source]
		})
		if len(orphans) > 0 {
			n, err := s.Api.DeleteObservedAnchors(tctx, orphans)
			if err != nil {
				log.Error().Err(err).Str("tenant", tenant).Msg("Anchor sweep: delete failed")
				deleteErr = err
			} else {
				removed += n
			}
		}
		if !full {
			break
		}
	}
	return removed, deleteErr
}

func (s *AnchorReconciliationSweep) absentAnchorRefs(ctx context.Context, tenant string, refs []emmodel.AnchorRef) ([]emmodel.AnchorRef, error) {
	existing := make(map[string]bool, len(refs))
	if err := s.resolveChunk(ctx, tenant, refs, existing); err != nil {
		log.Warn().Err(err).Str("tenant", tenant).
			Msg("Anchor sweep: device-management unreachable; skipping tenant")
		return nil, fmt.Errorf("%w: %v", errUnresolved, err)
	}
	absent := make([]emmodel.AnchorRef, 0, len(refs))
	for _, ref := range refs {
		if !existing[refKey(ref.Type, ref.Token)] {
			absent = append(absent, ref)
		}
	}
	return absent, nil
}

func refKey(t string, token string) string { return t + "|" + token }

// resolveChunk queries one batch and records the existing refs into `existing`. The
// refs are addressed by (type, token) (ADR-044): device-management echoes back the
// subset that still resolves, and anything it omits is treated as deleted (its
// anchors get swept), so the call fails safe by returning any transport error to the
// caller (which then skips the tenant rather than deleting on an unconfirmed set).
func (s *AnchorReconciliationSweep) resolveChunk(ctx context.Context, tenant string, refs []emmodel.AnchorRef, existing map[string]bool) error {
	inputs := make([]map[string]any, len(refs))
	for i, r := range refs {
		inputs[i] = map[string]any{"type": r.Type, "token": r.Token}
	}
	var out struct {
		ExistingEntityRefs []struct {
			Type  string `json:"type"`
			Token string `json:"token"`
		} `json:"existingEntityRefs"`
	}
	const q = `query($refs: [EntityRefInput!]!) { existingEntityRefs(refs: $refs) { type token } }`
	if err := s.client.Query(ctx, s.dmURL, tenant, q, map[string]any{"refs": inputs}, &out); err != nil {
		return err
	}
	for _, r := range out.ExistingEntityRefs {
		existing[refKey(r.Type, r.Token)] = true
	}
	return nil
}
