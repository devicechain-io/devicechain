// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A committed row is either a session or a logout tombstone. Its primary key
// arbitrates both outcomes across replicas, including callbacks in flight.
// Keep it through both expiries even if the session ends early.
type providerBrowserState struct {
	FlowID     string `gorm:"primaryKey"`
	IssuerKind IdentityIssuerMode
	Subject    *string
	ExpiresAt  time.Time
	RetainTill time.Time
	EndedAt    *time.Time
}

const browserTable = "provider_browser_states"

var errStandingUnavailable = errors.New("session standing unavailable")

func browserDigest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (b *BrowserLogin) live(ctx context.Context, id string, mode IdentityIssuerMode) *gorm.DB {
	return b.db.WithContext(ctx).Model(&providerBrowserState{}).Where("flow_id = ? AND issuer_kind = ? AND ended_at IS NULL AND expires_at > ?", id, mode, rdb.WallNowExpr(b.db, time.Now))
}

// Insert only after exchange and standing checks. Sample the database clock
// after the unique-key wait so an expired flow cannot be resurrected by cleanup.
func (b *BrowserLogin) promote(ctx context.Context, f loginFlow, s browserSession) error {
	return b.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := providerBrowserState{
			FlowID: f.FlowID, IssuerKind: f.Mode, Subject: &s.Subject,
			ExpiresAt:  time.Unix(s.Expires, 0).UTC(),
			RetainTill: time.Unix(max(f.Expires, s.Expires), 0).UTC(),
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if result.Error != nil {
			return errStandingUnavailable
		}
		if result.RowsAffected != 1 {
			return errSession
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil || now.Unix() >= min(f.Expires, s.Expires) {
			return errSession
		}
		return tx.Where("retain_till <= ?", now).Delete(&providerBrowserState{}).Error
	})
}

func (b *BrowserLogin) end(ctx context.Context, s browserSession, f loginFlow) error {
	return b.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if f.FlowID != "" && f.Expires > now.Unix() {
			expiry := time.Unix(f.Expires, 0).UTC()
			cancelled := providerBrowserState{FlowID: f.FlowID, IssuerKind: f.Mode, ExpiresAt: expiry, RetainTill: expiry, EndedAt: &now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&cancelled).Error; err != nil {
				return err
			}
		}
		if s.FlowID != "" {
			if err := tx.Model(&providerBrowserState{}).Where("flow_id = ? AND ended_at IS NULL", s.FlowID).Update("ended_at", now).Error; err != nil {
				return err
			}
		}
		return tx.Where("retain_till <= ?", now).Delete(&providerBrowserState{}).Error
	})
}

// CheckStore exercises all four runtime privileges without publishing a row.
func (b *BrowserLogin) CheckStore(ctx context.Context) error {
	rollback := errors.New("probe complete")
	err := b.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		id := rand.Text()
		if err := tx.Create(&providerBrowserState{FlowID: id, RetainTill: time.Now(), IssuerKind: IdentityIssuerBuiltin, ExpiresAt: time.Now()}).Error; err != nil {
			return err
		}
		if err := tx.Model(&providerBrowserState{}).Where("flow_id = ? AND subject IS NULL", id).Update("ended_at", time.Now()).Error; err != nil {
			return err
		}
		if err := tx.Model(&providerBrowserState{}).Where("flow_id = ?", id).Delete(&providerBrowserState{}).Error; err != nil {
			return err
		}
		return rollback
	})
	if err == rollback {
		return nil
	}
	return err
}
