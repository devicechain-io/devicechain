// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	// ErrControlClaimsChanged refuses a confirmation of claims that are no longer the current ones.
	ErrControlClaimsChanged = errors.New("the tenant's claims changed since they were read: read them again and confirm the new generation")
	errClaimsUnconfirmed    = errors.New("an operator must confirm that the tenant's claims stop holding commands back")

	claimsUnconfirmedBlocker = cj.ReadinessBlocker{Area: cj.UserManagement, Code: "CLAIMS_UNCONFIRMED"}
)

// returnConfirmation says that an operator saw the claims of one generation
// and accepts that this return ends their effect. Rows are only ever added.
type returnConfirmation struct {
	TenantId                string `gorm:"primaryKey"`
	Incarnation             uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID               string `gorm:"primaryKey"`
	ClaimGeneration         int64  `gorm:"primaryKey;autoIncrement:false"`
	Epoch                   int64
	Actor, Reason, Incident string
	CreatedAt               time.Time
}

func (returnConfirmation) TableName() string { return "iam_control_return_confirmations" }

// ControlConfirmation names the return, and the claim generation the operator read.
type ControlConfirmation struct {
	Tenant, RequestID, Actor, Reason, Incident string
	ExpectedEpoch, ClaimGeneration             int64
	ExpectedIncarnation                        uint
}

// ControlClaims is one page of the claims in force. Confirmed reports that the
// open return, named by RequestID and Epoch, may end this very generation.
type ControlClaims struct {
	cj.ClaimsSeen
	RequestID   string
	Epoch       int64
	Incarnation uint
	Confirmed   bool
}

// releasesClaims reports whether r is a return that will end an ENFORCE in force.
func (r journalRequest) releasesClaims(p ControlAdmissionPolicyRevision) bool {
	return r.Target == control.ModeShadow && r.beforeCommit() && r.FinishedAt == nil && p.Requested == control.ModeEnforce
}

func (r journalRequest) confirmations(db *gorm.DB) *gorm.DB {
	return r.key().byID(db).Model(&returnConfirmation{}).Where("epoch = ?", r.Epoch)
}

func (r journalRequest) confirmed(db *gorm.DB, generation int64) (bool, error) {
	var n int64
	err := r.confirmations(db).Where("claim_generation = ?", generation).Count(&n).Error
	return n != 0, err
}

// requireConfirmed reads the claim generation from device-management now.
func (c *Coordinator) requireConfirmed(ctx context.Context, row journalRequest, census cr.Census) error {
	if c.claims == nil {
		return errOwnersNeeded
	}
	seen, err := c.claims(ctx, census, cj.ClaimsLook{Tenant: row.TenantId})
	if err != nil {
		return err
	}
	ok, err := row.confirmed(c.store.sys(ctx), seen.Generation)
	if err == nil && !ok {
		err = fmt.Errorf("%w: %w", errActivationFenced, errClaimsUnconfirmed)
	}
	return err
}

func (c *Coordinator) lookAtClaims(ctx context.Context, look cj.ClaimsLook) (cj.ClaimsSeen, error) {
	if !c.armed() || c.claims == nil {
		return cj.ClaimsSeen{}, errOwnersNeeded
	}
	v := c.capable(ctx, look.Tenant, cj.DeviceManagement)
	if !v.Capable(look.Tenant, cj.DeviceManagement) {
		return cj.ClaimsSeen{}, errOwnersNeeded
	}
	return c.claims(ctx, v, look)
}

// Claims shows an operator what a return to SHADOW stops applying.
func (c *Coordinator) Claims(ctx context.Context, tenant string, after uint64) (*ControlClaims, error) {
	t, err := c.store.TenantByToken(ctx, tenant)
	if err != nil {
		return nil, err
	}
	if t.PurgeState.Deleted() {
		return nil, ErrTenantPurging
	}
	out := &ControlClaims{Incarnation: t.ID}
	if out.ClaimsSeen, err = c.lookAtClaims(ctx, cj.ClaimsLook{Tenant: tenant, After: after}); err != nil {
		return nil, err
	}
	db := c.store.sys(ctx)
	var row journalRequest
	if err := db.Where("tenant_id = ? AND incarnation = ? AND finished_at IS NULL", tenant, t.ID).
		Order("epoch DESC").Limit(1).Find(&row).Error; err != nil {
		return nil, err
	}
	if row.Target != control.ModeShadow || !row.beforeCommit() {
		return out, nil
	}
	out.RequestID, out.Epoch = row.RequestID, row.Epoch
	out.Confirmed, err = row.confirmed(db, out.Generation)
	return out, err
}

// ConfirmClaims records the decision only. Resume reads the claims again and
// carries the return on.
func (c *Coordinator) ConfirmClaims(ctx context.Context, in ControlConfirmation) (*ControlStatus, error) {
	reason, err := controlAuditReason(in.Actor, in.Reason)
	if err != nil {
		return nil, err
	}
	incident := strings.TrimSpace(in.Incident)
	if incident == "" || len(incident) > 256 {
		return nil, errors.New("a claims confirmation requires an incident of at most 256 bytes")
	}
	tenant, err := c.store.TenantByToken(ctx, in.Tenant)
	if err != nil {
		return nil, err
	}
	if tenant.PurgeState.Deleted() {
		return nil, ErrTenantPurging
	}
	key := journalKey{in.Tenant, in.ExpectedIncarnation, in.RequestID}
	if in.ExpectedIncarnation != tenant.ID || in.ExpectedEpoch <= 0 || in.ClaimGeneration < 0 {
		return nil, errActivationFenced
	}
	want := returnConfirmation{TenantId: in.Tenant, Incarnation: in.ExpectedIncarnation, RequestID: in.RequestID,
		ClaimGeneration: in.ClaimGeneration, Epoch: in.ExpectedEpoch, Actor: in.Actor, Reason: reason, Incident: incident}
	// A retry after a lost answer finds its row, whatever happened since.
	stored := func(db *gorm.DB) (bool, error) {
		var got returnConfirmation
		if err := key.byID(db).Where("claim_generation = ?", in.ClaimGeneration).Limit(1).Find(&got).Error; err != nil || got.Epoch == 0 {
			return false, err
		}
		got.CreatedAt = time.Time{}
		if got != want {
			return false, errActivationFenced
		}
		return true, nil
	}
	if ok, err := stored(c.store.sys(ctx)); err != nil {
		return nil, err
	} else if ok {
		return c.status(ctx, key)
	}
	seen, err := c.lookAtClaims(ctx, cj.ClaimsLook{Tenant: in.Tenant})
	if err != nil {
		return nil, err
	}
	if seen.Generation != in.ClaimGeneration {
		return nil, ErrControlClaimsChanged
	}
	err = c.store.advanceActivation(ctx, key, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ activationPlace) error {
		if ok, err := stored(tx); err != nil || ok {
			return err
		}
		var row journalRequest
		if err := key.request(tx).Where("epoch = ?", in.ExpectedEpoch).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
			return err
		}
		if !row.releasesClaims(p) || !row.onPolicy(p) {
			return errActivationFenced
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		write := want
		write.CreatedAt = now
		return tx.Create(&write).Error
	})
	if err != nil {
		return nil, err
	}
	return c.status(ctx, key)
}
