// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Favourite stores a page key or an immutable record ID. ID orders successful
// pins within the membership, including across clock changes.
type Favourite struct {
	ID           uint `gorm:"primarykey"`
	TenantId     string
	MembershipID uint
	Kind         string
	PageKey      string
	RecordID     int64
}

func (Favourite) TableName() string { return "iam_favourites" }

const MaxFavourites = 10

// Favourites returns the newest pins first. A nil target only reads the list.
// Lock the original membership even for an empty list. At READ COMMITTED the
// list query sees the preceding holder's commit after a wait for the lock.
func (s *Store) Favourites(ctx context.Context, owner *Membership, target *Favourite, pinned bool) ([]Favourite, error) {
	var rows []Favourite
	err := s.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *Store) error {
		db := tx.sys(ctx)
		strength := "SHARE"
		if target != nil {
			strength = "UPDATE"
		}
		member, err := rdb.LockPinned[Membership](db, owner.ID, strength)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return auth.ErrForbidden
		}
		if err != nil {
			return err
		}
		if !member.Enabled || member.TenantId != owner.TenantId || member.IdentityID != owner.IdentityID {
			return auth.ErrForbidden
		}
		list := db.Where("tenant_id = ?", member.TenantId).
			Where("membership_id = ?", member.ID).Session(&gorm.Session{})
		if err := list.Order("id DESC").Find(&rows).Error; err != nil || target == nil {
			return err
		}
		for i, row := range rows {
			if row.Kind == target.Kind && row.PageKey == target.PageKey && row.RecordID == target.RecordID {
				if pinned {
					return nil
				}
				if err := list.Delete(&row).Error; err != nil {
					return err
				}
				rows = append(rows[:i], rows[i+1:]...)
				return nil
			}
		}
		if !pinned {
			return nil
		}
		if len(rows) >= MaxFavourites {
			return limit.Exceeded("favourites", len(rows)+1, MaxFavourites)
		}
		row := Favourite{TenantId: member.TenantId, MembershipID: member.ID,
			Kind: target.Kind, PageKey: target.PageKey, RecordID: target.RecordID}
		if err := db.Create(&row).Error; err != nil {
			return err
		}
		rows = append([]Favourite{row}, rows...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}
