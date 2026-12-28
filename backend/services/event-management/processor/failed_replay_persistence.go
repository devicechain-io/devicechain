// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (ep *EventPersistenceWorker) claimLiveTrackedSource(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (bool, error) {
	if !ep.replayEnabled {
		return true, nil
	}
	if claimsLive(event.RecoverySource) {
		return claimTrackedSource(ctx, tx, event)
	}
	receipt, err := trackedReceipt(&event, time.Now().UTC())
	if err != nil || receipt == nil {
		return err == nil, err
	}
	held, err := model.ReplayedSources(ctx, tx, []*model.ReplayReceipt{receipt})
	return !held[receipt.Key()], err
}

// claimsLive reports whether a live event claims a receipt for its source, so that a replay can
// tell it is stored. Only a payload decoder's output needs one: an edited decoder can give the
// same message another time, type and names. Every other message is found in the store by its
// own receipt time (Api.ReplayStored), so an ordinary reading costs no row; it only asks
// whether a replay has written its source first (model.ReplayedSources).
func claimsLive(source string) bool {
	route, _ := messaging.ReplaySourceRoute(source)
	return route == streams.IntegrationUplinks
}

func claimTrackedSource(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (bool, error) {
	receipt, err := trackedReceipt(&event, time.Now().UTC())
	if err != nil || receipt == nil {
		return err == nil, err
	}
	won, err := model.ClaimReplayReceipts(ctx, tx, []*model.ReplayReceipt{receipt})
	return won == 1, err
}

// trackedReceipt is the receipt event's source must claim before the event is stored, or nil
// when the source has none to claim.
func trackedReceipt(event *resolvedevent.ResolvedEvent, at time.Time) (*model.ReplayReceipt, error) {
	if event.RecoverySource == "" || event.DeviceIncarnation == 0 || event.SenderPrincipalKind == nil ||
		!event.SenderPrincipalKind.SelfAuthored() {
		return nil, nil
	}
	if _, ok := messaging.ReplaySourceRoute(event.RecoverySource); !ok || event.DeviceIncarnation > math.MaxInt64 {
		return nil, fmt.Errorf("%w: invalid recovery source", ErrDeterministic)
	}
	if replayReadingCount(event) == 0 {
		// Ordinary persistence can acknowledge an empty envelope without an
		// event row. That acknowledgement is not evidence of recovered history.
		return nil, nil
	}
	return &model.ReplayReceipt{Incarnation: event.DeviceIncarnation, Source: event.RecoverySource, CreatedAt: at}, nil
}

// receiptGroup is one tenant's receipts in a batch, claimed with one statement.
type receiptGroup struct {
	tenantGroup       // ctx and first only: what a fence read and blame need
	idx         []int // the batch index of each receipt
	receipts    []*model.ReplayReceipt
}

// batchReceipts files the receipts of a batch by tenant, without any SQL: those it must claim,
// and those it only looks up (claimsLive). Tenants and sources are in one order for every
// writer, so two batches that share sources (a redelivery) wait for each other rather than
// deadlock.
func (ep *EventPersistenceWorker) batchReceipts(batch []pendingEvent) (claims, lookups []*receiptGroup, failedAt int, err error) {
	if !ep.replayEnabled {
		return nil, nil, -1, nil
	}
	now := time.Now().UTC()
	claimed, lookedUp := make(map[string]*receiptGroup), make(map[string]*receiptGroup)
	for i, p := range batch {
		receipt, err := trackedReceipt(p.event, now)
		if err != nil {
			return nil, nil, i, err
		}
		if receipt == nil {
			continue
		}
		tenant, ok := core.TenantFromContext(p.ctx)
		if !ok {
			return nil, nil, i, core.ErrNoTenant
		}
		byTenant := lookedUp
		if claimsLive(receipt.Source) {
			byTenant = claimed
		}
		g := byTenant[tenant]
		if g == nil {
			g = &receiptGroup{tenantGroup: tenantGroup{ctx: p.ctx, first: i}}
			byTenant[tenant] = g
		}
		g.idx = append(g.idx, i)
		g.receipts = append(g.receipts, receipt)
	}
	return sortedReceipts(claimed), sortedReceipts(lookedUp), -1, nil
}

func sortedReceipts(byTenant map[string]*receiptGroup) []*receiptGroup {
	groups := make([]*receiptGroup, 0, len(byTenant))
	for _, tenant := range slices.Sorted(maps.Keys(byTenant)) {
		g := byTenant[tenant]
		sort.Stable(g)
		groups = append(groups, g)
	}
	return groups
}

// replayedMessages returns the messages of a batch whose source a replay has already written.
func replayedMessages(tx *gorm.DB, lookups []*receiptGroup) (map[int]bool, int, error) {
	replayed := make(map[int]bool)
	for _, g := range lookups {
		held, err := model.ReplayedSources(g.ctx, tx, g.receipts)
		if err != nil {
			failedAt, err := blame(&g.tenantGroup, g.idx, err)
			return nil, failedAt, err
		}
		for i, r := range g.receipts {
			if held[r.Key()] {
				replayed[g.idx[i]] = true
			}
		}
	}
	return replayed, -1, nil
}

func (g *receiptGroup) Len() int           { return len(g.receipts) }
func (g *receiptGroup) Less(i, j int) bool { return g.receipts[i].Source < g.receipts[j].Source }
func (g *receiptGroup) Swap(i, j int) {
	g.receipts[i], g.receipts[j] = g.receipts[j], g.receipts[i]
	g.idx[i], g.idx[j] = g.idx[j], g.idx[i]
}

// claimReceipts claims every group's receipts with one plain INSERT per tenant. A source that
// is already claimed is a unique violation, which sends the batch to claimFreeReceipts.
func claimReceipts(tx *gorm.DB, groups []*receiptGroup) (int, error) {
	for _, g := range groups {
		if _, err := model.ClaimReplayReceipts(rdb.WithPlainInsert(g.ctx), tx, g.receipts); err != nil {
			return blame(&g.tenantGroup, g.idx, err)
		}
	}
	return -1, nil
}

// claimFreeReceipts claims the receipts nobody holds and returns the messages to skip: those
// whose source is already claimed, and every later message of the batch with the same source.
// A receipt another transaction claims between the read and the insert cannot be named, so
// that batch is written again one message at a time.
func claimFreeReceipts(tx *gorm.DB, groups []*receiptGroup, skipped map[int]bool) (map[int]bool, int, error) {
	skipped = maps.Clone(skipped)
	if skipped == nil {
		skipped = make(map[int]bool)
	}
	for _, g := range groups {
		held, err := model.ReplayReceiptsHeld(g.ctx, tx, g.receipts)
		if err != nil {
			failedAt, err := blame(&g.tenantGroup, g.idx, err)
			return nil, failedAt, err
		}
		var free []*model.ReplayReceipt
		for i, r := range g.receipts {
			if held[r.Key()] {
				skipped[g.idx[i]] = true
				continue
			}
			held[r.Key()] = true
			free = append(free, r)
		}
		won, err := model.ClaimReplayReceipts(g.ctx, tx, free)
		if err == nil && won != int64(len(free)) {
			err = errors.New("a recovery source was claimed by another writer")
			return nil, -1, fmt.Errorf("%w: %w", errGroupUnattributed, err)
		}
		if err != nil {
			failedAt, err := blame(&g.tenantGroup, g.idx, err)
			return nil, failedAt, err
		}
	}
	return skipped, -1, nil
}

// replayWrite first arbitrates the parent on the same SQL keys as ordinary persistence.
// Only the winner writes children and anchors. PostgreSQL waits out a concurrent insert
// before returning a conflict, so a duplicate can always be verified under the tenant.
func (ep *EventPersistenceWorker) replayWrite(ctx context.Context, tx *gorm.DB, event resolvedevent.ResolvedEvent) (string, error) {
	base, err := ep.baseEvent(ctx, event)
	if err != nil {
		return "", fmt.Errorf("%w: invalid event identity: %v", ErrDeterministic, err)
	}
	var rows model.EventRows
	if groupedType(event.EventType) {
		if err := buildRows(base, event, &rows); err != nil {
			return "", err
		}
		if len(rows.Parents) == 0 {
			return "", errReplayIgnored
		}
	}
	// From here to the commit no live batch of this tenant is between its look at the receipts
	// and its own commit, so neither writer can miss the other (model.ReplayedSources).
	if err := model.LockReplayWrites(ctx, tx); err != nil {
		if rdb.IsLockNotAvailable(err) {
			// A live batch stayed open. That says nothing about the event: try it again later.
			return "", fmt.Errorf("%w: %w", errReplayWait, err)
		}
		return "", err
	}
	// Claim the source's receipt even when an exact or alternate event key won first. A
	// later decoder or profile change must hit the same receipt.
	won, err := claimTrackedSource(ctx, tx, event)
	if err != nil {
		return "", err
	}
	if !won {
		return model.ReplayDuplicate, nil
	}
	if tenant, ok := core.TenantFromContext(ctx); ok {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return "", err
		}
	}
	api := ep.Api.(*model.Api)
	// The outcome when the store already holds some of the event, or "" when it holds none.
	held := func() (string, error) {
		stored, err := api.ReplayStored(ctx, tx, &base, &rows)
		switch {
		case err != nil:
			return "", err
		case stored == model.ReplayStoredAll:
			return model.ReplayDuplicate, nil
		case stored == model.ReplayStoredPart:
			return "", errReplayPartlyStored // rolls the receipt back too
		}
		return "", nil
	}
	if outcome, err := held(); err != nil || outcome != "" {
		return outcome, err
	}
	result := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&base)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected == 0 {
		if outcome, err := held(); err != nil || outcome != "" {
			return outcome, err
		}
		return "", fmt.Errorf("event identity conflict could not be verified")
	}
	if _, err := ep.writeEventWithParent(ctx, tx, base, event, true); err != nil {
		return "", err
	}
	return model.ReplayReplayed, nil
}
