// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func breakGlass(ctx context.Context, tx *gorm.DB, profile *DeviceProfile, action, target string, reason *string) error {
	text := ""
	if reason != nil {
		text = strings.TrimSpace(*reason)
	}
	if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 512 {
		return reviewRefusal("BREAK_GLASS_REASON_REQUIRED", "a break-glass reason of at most 512 characters is required")
	}
	person, err := policyPerson(ctx)
	if err != nil {
		return err
	}
	view, err := reviewPolicyView(tx, profile.ID, reviewNow())
	if err != nil {
		return err
	}
	if err = actiongate.CheckStepUp(person, auth.StepUp{MaxAge: time.Duration(view.Effective.StepUpMaxAgeSeconds) * time.Second}, reviewNow()); err != nil {
		return err
	}
	amr, err := json.Marshal(person.Amr)
	if err != nil {
		return err
	}
	row := &AutomationReviewBreakGlass{DeviceProfileId: profile.ID, Action: action, Target: target, Reason: text, Actor: person.Principal, Amr: datatypes.JSON(amr)}
	if person.MfaTime != nil {
		row.MfaTime = sql.NullTime{Time: *person.MfaTime, Valid: true}
	}
	if tx.Dialector.Name() == "postgres" {
		if err = tx.Raw("SELECT txid_current()").Scan(&row.Txid).Error; err != nil {
			return err
		}
	}
	return tx.Create(row).Error
}

func (api *Api) guardProfileBreakGlass(ctx context.Context, tx *gorm.DB, ids []uint, action, target string, reason *string) error {
	return api.guardProfileBreakGlassFrom(ctx, tx, ids, 0, action, target, reason)
}

// guardProfileBreakGlassFrom is guardProfileBreakGlass for a change away from the profile gone,
// which may no longer be a live profile of this tenant: a reference left dangling by an earlier
// release, the one thing the repair of such a reference has to move away from. Such a profile has
// no say in the change, so it is passed over rather than refused (holdDeadProfile). Every live
// profile is locked and guarded as before.
func (api *Api) guardProfileBreakGlassFrom(ctx context.Context, tx *gorm.DB, ids []uint, gone uint, action, target string, reason *string) error {
	if api.skipReviewGuardForOldPodTest {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	profiles := make([]*DeviceProfile, 0, len(ids))
	var dead []uint
	// Acquire every profile lock before any policy or journal write.
	for i, id := range ids {
		if id == 0 || i > 0 && ids[i-1] == id {
			continue
		}
		p, err := lockProfile(tx, id)
		if err != nil {
			if gone != 0 && id == gone && errors.Is(err, gorm.ErrRecordNotFound) {
				protected, err := holdDeadProfile(ctx, tx, id)
				if err != nil {
					return err
				}
				if protected {
					dead = append(dead, id)
				}
				continue
			}
			return err
		}
		profiles = append(profiles, p)
	}
	for _, id := range dead {
		if err := passDeadProfile(ctx, tx, id, action, target); err != nil {
			return err
		}
	}
	for _, p := range profiles {
		id := p.ID
		if err := applyMaturedPolicyChange(tx, id, reviewNow()); err != nil {
			return err
		}
		view, err := reviewPolicyView(tx, id, reviewNow())
		if err != nil {
			return err
		}
		if view.Effective.Required {
			if err = breakGlass(ctx, tx, p, action, target, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// deadProfileReason is the break-glass reason recorded for a change away from a profile that is
// not a live profile of the tenant.
const deadProfileReason = "The previous profile was deleted or does not belong to this tenant."

// holdDeadProfile takes the row of a profile this tenant cannot see, if one is still stored: a
// soft-deleted profile, or another tenant's. The review trigger looks the old profile up by id
// alone, so it locks that row FOR SHARE once the type or device is held; taking it here, in
// ascending id order with the live profiles, is what keeps two such repairs from each waiting for
// the other's. It reports whether that row carries a protection policy the trigger would apply;
// the lock keeps the policy from changing.
//
// The two reads run outside tenant isolation because the row may be another tenant's, which is
// the case being repaired. They are by the one id this tenant's own type already names, they
// return nothing to the caller but whether to journal, and they write nothing: the journal row
// is written under the caller's own tenant (passDeadProfile).
func holdDeadProfile(ctx context.Context, tx *gorm.DB, id uint) (bool, error) {
	anyTenant := tx.WithContext(core.WithSystemContext(ctx))
	var held []DeviceProfile
	if err := anyTenant.Unscoped().Clauses(clause.Locking{Strength: "SHARE"}).
		Select("id", "tenant_id", "deleted_at").Where("id = ?", id).Find(&held).Error; err != nil {
		return false, err
	}
	if len(held) == 0 {
		return false, nil // gone for good, and its policy with it
	}
	tenant, _ := core.TenantFromContext(ctx)
	if held[0].TenantId == tenant && !held[0].DeletedAt.Valid {
		// It came back since lockProfile missed it (a pod of the previous release can write a
		// deleted profile back), so it is not dead and its own protection applies.
		return false, ErrDeviceTypeProfileMoved
	}
	var required int64
	err := anyTenant.Model(&AutomationReviewPolicy{}).Where("device_profile_id = ? AND required", id).Count(&required).Error
	return required > 0, err
}

// passDeadProfile satisfies the review trigger for a dead profile that still carries a
// protection policy. The trigger applies that policy by profile id, but nobody in this tenant can
// meet or remove it, and it protects nothing here. The change is journalled like any other made
// outside review, under a fixed reason.
func passDeadProfile(ctx context.Context, tx *gorm.DB, id uint, action, target string) error {
	if tx.Dialector.Name() != "postgres" {
		return nil // the trigger is PostgreSQL's
	}
	row := &AutomationReviewBreakGlass{DeviceProfileId: id, Action: action, Target: target, Reason: deadProfileReason,
		Actor: configurationActor(ctx), Amr: datatypes.JSON("[]")}
	if row.Actor == "" {
		row.Actor = "system" // an internal caller, as the audit journal names it
	}
	if err := tx.Raw("SELECT txid_current()").Scan(&row.Txid).Error; err != nil {
		return err
	}
	return tx.Create(row).Error
}

// AutomationReviewBreakGlassFor returns at most 200 tenant-scoped history rows,
// newest first. Resolve the profile first so unknown profiles remain NOT_FOUND.
func (api *Api) AutomationReviewBreakGlassFor(ctx context.Context, token string) ([]AutomationReviewBreakGlass, error) {
	profile, err := api.deviceProfileByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	rows := make([]AutomationReviewBreakGlass, 0)
	err = api.RDB.DB(ctx).Where("device_profile_id = ?", profile.ID).
		Order("created_at DESC, id DESC").Limit(200).Find(&rows).Error
	return rows, err
}
