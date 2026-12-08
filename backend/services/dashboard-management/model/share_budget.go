// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

// errShareThrottled is a request over a link's or a tenant's budget.
var errShareThrottled = errors.New("share link request limit exceeded")

// Budgets after a link has been opened, per minute, shared by every replica. A link's holder
// can spread requests over replicas; these are what hold them to one budget.
const (
	shareLinkBudget   = 300
	shareTenantBudget = 1200
)

const shareOpenMaxKeys = 16384

type shareOpenWindow struct {
	digest string
	minute int64
	spent  int
}

// shareOpenBudget keeps one replica from running the grant check for a link whose budget is
// spent, with the same minute windows and weighted costs as the shared link budget. It never
// decides a grant: an admitted request still opens the link live, so revocation takes effect
// on the very next request.
//
// 🔴 ONLY A LINK THAT OPENED IS TRACKED. allow merely reads, and spend is called after the
// grant check succeeded, so a well-formed credential that names no live link never enters the
// table: a stranger cannot grow it, and cannot evict a real link's counter by presenting fresh
// credentials. Its bound (maxKeys, least recently used out) is reached only by that many live
// links on one replica, and an evicted link merely starts its window over here; the shared
// store's link budget still governs every read. Requests in flight when a link crosses its
// budget can each pass allow before any of them spends, so one replica may open a spent link
// at most publicConcurrency more times in a window.
type shareOpenBudget struct {
	maxKeys  int
	mu       sync.Mutex
	byDigest map[string]*list.Element
	recency  list.List
}

func newShareOpenBudget(maxKeys int) *shareOpenBudget {
	return &shareOpenBudget{maxKeys: maxKeys, byDigest: make(map[string]*list.Element)}
}

// allow reports whether a request of this cost fits the digest's current window. It changes
// nothing, so an unknown digest costs no memory.
func (b *shareOpenBudget) allow(digest string, cost int, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.byDigest[digest]
	if entry == nil {
		return true
	}
	window := entry.Value.(*shareOpenWindow)
	return window.minute != now.Unix()/60 || window.spent+cost <= shareLinkBudget
}

// spend charges an opened link's window, tracking the digest if it is not yet tracked.
func (b *shareOpenBudget) spend(digest string, cost int, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	minute := now.Unix() / 60
	entry := b.byDigest[digest]
	if entry == nil {
		if len(b.byDigest) >= b.maxKeys {
			oldest := b.recency.Back()
			delete(b.byDigest, oldest.Value.(*shareOpenWindow).digest)
			b.recency.Remove(oldest)
		}
		entry = b.recency.PushFront(&shareOpenWindow{digest: digest, minute: minute})
		b.byDigest[digest] = entry
	} else {
		b.recency.MoveToFront(entry)
	}
	window := entry.Value.(*shareOpenWindow)
	if minute > window.minute {
		window.minute, window.spent = minute, 0
	}
	window.spent += cost
}

// shareBudgetCharge charges one fixed-window bucket atomically, and returns a row only when the
// charge was admitted: a first charge inserts, a charge in a newer window starts the spend
// over, and a charge that fits the current window adds to it. A charge that does not fit
// matches the conflict's WHERE false, updates nothing and returns nothing. An older window (a
// replica whose clock is behind) never resets a newer one; its charge is weighed in the newer.
// One statement, so concurrent replicas serialize on the row.
const shareBudgetCharge = `INSERT INTO dashboard_share_budgets (bucket, window_minute, spent, admitted, throttled)
VALUES (?, ?, ?, 1, 0)
ON CONFLICT (bucket) DO UPDATE SET
	window_minute = CASE WHEN excluded.window_minute > dashboard_share_budgets.window_minute
		THEN excluded.window_minute ELSE dashboard_share_budgets.window_minute END,
	spent = CASE WHEN excluded.window_minute > dashboard_share_budgets.window_minute
		THEN excluded.spent ELSE dashboard_share_budgets.spent + excluded.spent END,
	admitted = dashboard_share_budgets.admitted + 1
WHERE excluded.window_minute > dashboard_share_budgets.window_minute
	OR dashboard_share_budgets.spent + excluded.spent <= ?
RETURNING spent`

// shareBudgetRefused counts a refused charge on its bucket.
const shareBudgetRefused = `UPDATE dashboard_share_budgets SET throttled = throttled + 1 WHERE bucket = ?`

// chargeShareBudget charges cost to bucket in now's minute against limit.
//
// dashboard_share_budgets has no tenant column (see DashboardShareBudget), so these statements
// read and write no tenant's rows.
func (api *Api) chargeShareBudget(ctx context.Context, bucket string, cost, limit int, now time.Time) error {
	if cost < 1 || cost > limit {
		return errShareThrottled
	}
	var admitted []struct{ Spent int }
	if err := api.RDB.DB(ctx).Raw(shareBudgetCharge, bucket, now.Unix()/60, cost, limit).Scan(&admitted).Error; err != nil {
		return err
	}
	if len(admitted) == 1 {
		return nil
	}
	_ = api.RDB.DB(ctx).Exec(shareBudgetRefused, bucket).Error
	return errShareThrottled
}
