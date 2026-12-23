// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"math"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// AnchorRef is an entity reference held by event_anchors: a type + stable per-tenant
// token (ADR-044). The reconciliation sweep (ADR-044 decision 3) resolves these
// against device-management to find anchors whose referenced entity was deleted.
type AnchorRef struct {
	Type  string
	Token string
}

// DistinctAnchorTenants returns every tenant that currently has event_anchors. It is
// a cross-tenant read, so the caller MUST pass a system context (the sweep runs
// outside any one tenant); a normal tenant context would fail closed.
//
// 🔴 THIS ONE IS NOT PAGED, AND THE ASYMMETRY IS DELIBERATE. Its result set is one row
// per TENANT, which an instance's own control plane already bounds — a deployment with
// more tenants than fit in memory here has run out of somewhere to put them long
// before. The two reads below are bounded by how much a tenant has ANCHORED, which
// nothing bounds, and that is the difference that decides which needs a cursor.
func (api *Api) DistinctAnchorTenants(ctx context.Context) ([]string, error) {
	return api.RDB.TenantsWith(ctx, &EventAnchor{})
}

// anchorRefPageSize is how many distinct refs one page of either read below returns.
//
// It is also the fan-out of a single existence query, because a page IS the unit that
// gets resolved: the sweep asks device-management about exactly the refs it just read
// and then forgets them. That replaced a chunking loop that sliced an already-loaded
// slice — which bounded the REQUEST while leaving the read that produced it unbounded,
// so the value was right and the thing it was protecting was not.
//
// The ceiling it has to respect is the smaller of svcclient's response cap and the
// target's SQL IN-list limit. A page too large errors, and the sweep fails safe by
// skipping the tenant — so the backstop would stop working for exactly the tenants
// large enough to need it.
const anchorRefPageSize = 500

// DistinctAnchorTargetsAfter returns one page of the current tenant's distinct anchor
// TARGETS — the (anchor_type, anchor_token) pairs — ordered by that pair, starting
// strictly after the cursor. An empty cursor starts at the beginning; a short page
// means the end. Tenant-scoped via the context.
//
// The keyset is the ordered pair itself rather than an offset. DISTINCT makes it
// unique, so there are no ties to break and no row can be skipped or repeated by
// concurrent writes — which OFFSET, over a table the ingest path is appending to
// throughout the sweep, cannot promise.
func (api *Api) DistinctAnchorTargetsAfter(ctx context.Context, afterType, afterToken string) ([]AnchorRef, error) {
	refs := make([]AnchorRef, 0, anchorRefPageSize)
	q := api.RDB.DB(ctx).Model(&EventAnchor{}).
		Select("DISTINCT event_anchors.anchor_type AS type, event_anchors.anchor_token AS token").
		Order("event_anchors.anchor_type, event_anchors.anchor_token").
		Limit(anchorRefPageSize)
	if afterType != "" || afterToken != "" {
		// A row-value comparison, not `type > ? OR (type = ? AND token > ?)`. Both are
		// correct; this one is one expression, so there is no second clause to get
		// wrong when someone adds a column to the key.
		q = q.Where("(event_anchors.anchor_type, event_anchors.anchor_token) > (?, ?)", afterType, afterToken)
	}
	if err := q.Scan(&refs).Error; err != nil {
		return nil, err
	}
	return refs, nil
}

// DistinctAnchorDeviceTokensAfter returns one page of the current tenant's distinct
// anchor SOURCE device tokens, ordered ascending, starting strictly after the cursor.
// An empty cursor starts at the beginning; a short page means the end. Tenant-scoped
// via the context.
func (api *Api) DistinctAnchorDeviceTokensAfter(ctx context.Context, after string) ([]AnchorRef, error) {
	tokens := make([]string, 0, anchorRefPageSize)
	q := api.RDB.DB(ctx).Model(&EventAnchor{}).
		Distinct().
		Order("event_anchors.device_token").
		Limit(anchorRefPageSize)
	if after != "" {
		q = q.Where("event_anchors.device_token > ?", after)
	}
	if err := q.Pluck("event_anchors.device_token", &tokens).Error; err != nil {
		return nil, err
	}
	refs := make([]AnchorRef, 0, len(tokens))
	for _, token := range tokens {
		refs = append(refs, AnchorRef{Type: string(entity.TypeDevice), Token: token})
	}
	return refs, nil
}

const anchorSweepKey = "occurred_time, event_id, anchor_type, anchor_token"

// AnchorKeyPageSize bounds the row read and its four-bind-per-key delete.
const AnchorKeyPageSize = rdb.KeyBatchSize

// AnchorKeysForSweep pins one page of tenant-local row identities in key order.
// A device ref matches both source and target, as in anchorCleanupQuery.
func (api *Api) AnchorKeysForSweep(ctx context.Context, refs []AnchorRef, after *EventAnchor) ([]EventAnchor, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > anchorRefPageSize {
		return nil, fmt.Errorf("anchor sweep page has %d refs, limit %d", len(refs), anchorRefPageSize)
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("anchor sweep key page needs a tenant context")
	}
	targets := make([][]any, len(refs))
	devices := make([]string, len(refs))
	var deviceCount int
	for i, ref := range refs {
		targets[i] = []any{ref.Type, ref.Token}
		if ref.Type == string(entity.TypeDevice) {
			devices[deviceCount] = ref.Token
			deviceCount++
		}
	}
	// Match the rows first, as a subquery with a LIMIT so the planner cannot fold the ordering into it.
	// No index leads with device_token, and with the ORDER BY folded in, the planner walks the tenant's
	// whole unique index in key order, reading every live row to find a few (about 80 times the reads
	// of a plain scan on 400,000 rows over 18 chunks). Matching first costs one pass over the tenant's
	// rows, as the entity-deleted delete does; the ordered page is cut from the matches.
	match := api.RDB.DB(ctx).Session(&gorm.Session{NewDB: true}).Model(&EventAnchor{}).
		Select("tenant_id, "+anchorSweepKey+", device_token").Where("tenant_id = ?", tenant)
	if deviceCount == 0 {
		match = match.Where("(anchor_type, anchor_token) IN ?", targets)
	} else {
		match = match.Where("((anchor_type, anchor_token) IN ? OR device_token IN ?)", targets, devices[:deviceCount])
	}
	if after != nil {
		// The plain time bound also lets TimescaleDB exclude earlier chunks.
		match = match.Where("occurred_time >= ? AND ("+anchorSweepKey+") > (?, ?, ?, ?)",
			after.OccurredTime, after.OccurredTime, after.EventId, after.AnchorType, after.AnchorToken)
	}
	var rows []EventAnchor
	err := api.RDB.DB(ctx).Model(&EventAnchor{}).Table("(?) AS matched", match.Limit(math.MaxInt32)).
		Select(anchorSweepKey + ", device_token").Order(anchorSweepKey).Limit(AnchorKeyPageSize).Find(&rows).Error
	return rows, err
}

// DeleteObservedAnchors removes only the given page of identities within the tenant.
func (api *Api) DeleteObservedAnchors(ctx context.Context, rows []EventAnchor) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	if len(rows) > AnchorKeyPageSize {
		return 0, fmt.Errorf("anchor delete page has %d rows, limit %d", len(rows), AnchorKeyPageSize)
	}
	keys := make([][]any, len(rows))
	for i, row := range rows {
		keys[i] = []any{row.OccurredTime, row.EventId, row.AnchorType, row.AnchorToken}
	}
	result := api.RDB.DB(ctx).Where("("+anchorSweepKey+") IN ?", keys).Delete(&EventAnchor{})
	return result.RowsAffected, result.Error
}
