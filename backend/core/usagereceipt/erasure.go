// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// ErasureSkew is how far after an erasure's completion a receipt must have been admitted to be
// written for the token. The completion is stamped on user-management's clock and the admission
// on this service's, so an admission inside this window cannot be told apart from one that
// happened before the erasure finished; it is refused, and counted as LostTenantPurged. A token
// is released only after a hold far longer than this, so a successor tenant cannot lose more
// than its first moments of receipts to it.
const ErasureSkew = 30 * time.Second

type admittedAtKey struct{}

// WithAdmittedAt binds a receipt write to the instant its receipts were admitted. The Batcher
// sets it on every write it makes; a Store checks it with RefuseErasedSinceAdmission.
func WithAdmittedAt(ctx context.Context, at time.Time) context.Context {
	return context.WithValue(ctx, admittedAtKey{}, at)
}

// ErrNoAdmission is returned by RefuseErasedSinceAdmission for a write that does not say when
// its receipts were admitted. Without that instant the write cannot be placed on either side of
// an erasure, so it is refused rather than assumed to be current.
var ErrNoAdmission = errors.New("usage receipt write carries no admission instant, so it cannot " +
	"be checked against the tenant's erasure; refused")

// RefuseErasedSinceAdmission refuses a receipt write, inside its own transaction tx, when the
// context's tenant was erased at any point after the receipts were admitted.
//
// 🔴 THE ORDINARY ERASURE FENCE IS NOT ENOUGH HERE, because a receipt is not written when its
// action happens. The Batcher queues it by tenant TOKEN and rebuilds the tenant context when it
// writes, and the fence refuses only while an erasure is UNFINISHED. A receipt that waited out
// a whole erasure (a slow store, a stalled batch, a long queue) would pass the fence after it
// was lifted: recreating usage the erasure removed, or, once the token is reused, billing the
// predecessor's action to the successor. So the write reads the token's newest erasure and
// refuses unless the receipts were admitted after it completed (with ErasureSkew to spare). It
// returns rdb.ErrTenantPurged (wrapped), which the Batcher counts as LostTenantPurged.
func RefuseErasedSinceAdmission(tx *gorm.DB) error {
	ctx := tx.Statement.Context
	if ctx == nil {
		return ErrNoAdmission
	}
	at, ok := ctx.Value(admittedAtKey{}).(time.Time)
	if !ok || at.IsZero() {
		return ErrNoAdmission
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return core.ErrNoTenant
	}
	var latest rdb.PurgedTenant
	res := tx.Session(&gorm.Session{NewDB: true}).Model(&rdb.PurgedTenant{}).
		Where("token = ?", tenant).Order("(completed_at IS NULL) DESC").Order("epoch DESC").
		Limit(1).Find(&latest)
	switch {
	case res.Error != nil:
		// Fail closed, as the fence does: a write whose erasure history cannot be read cannot
		// be shown to belong to the current incarnation.
		return fmt.Errorf("reading the erasure fence for usage receipts: %w", res.Error)
	case res.RowsAffected == 0:
		return nil
	case latest.CompletedAt == nil:
		return fmt.Errorf("%w (tenant %q)", rdb.ErrTenantPurged, tenant)
	case !at.After(latest.CompletedAt.Add(ErasureSkew)):
		return fmt.Errorf("%w (tenant %q: receipts admitted %s, before its erasure completed at %s)",
			rdb.ErrTenantPurged, tenant, at.UTC().Format(time.RFC3339Nano),
			latest.CompletedAt.UTC().Format(time.RFC3339Nano))
	default:
		return nil
	}
}
