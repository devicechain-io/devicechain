// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PackageChange is server-produced from one successful preview. Measurement.Key
// is the bound local key. Never accept a caller-supplied definition.
type PackageChange struct {
	Base          PackageBaseline
	PackageDigest string
	Measurement   solutionwire.Metric
	Rule          solutionwire.Rule
	Reviewed      string `json:"-"`
}

// Digest binds the exact compiled selection to its preview. The server
// recomputes it after compilation and compares it with the person's review.
func (plan PackageChange) Digest() (string, error) {
	raw, err := actiongate.Canonical(plan)
	if err != nil {
		return "", err
	}
	return reviewHash(raw), nil
}

type PackageReceipt struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	rdb.TenantScoped
	RequestId     string
	Actor         string
	PackageDigest string
	PlanDigest    string
	ProfileId     uint
	ActivationId  uint
	RuleId        uint
	EntityToken   string // Original rule token, even if the rule is deleted.
	DraftDigest   string
}

type PackageResult struct {
	PackageReceipt
	Replayed, Drifted bool
}

var ErrPackageRequestChanged = conflict.New("this package request already staged different content")

// ApplyPackageRule saves one disabled, profile-wide draft. The tenant's
// unique receipt decides a race, including a retry after an unknown commit.
func (api *Api) ApplyPackageRule(ctx context.Context, requestID string, plan PackageChange) (*PackageResult, error) {
	person, err := AuthorizeReviewPerson(ctx, auth.DeviceWrite)
	if err != nil {
		return nil, err
	}
	base := plan.Base
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || tenant != person.Claims.Tenant ||
		tenant != base.Tenant || person.Principal != base.Actor || auth.Authorize(ctx, auth.DeviceRead) != nil {
		return nil, auth.ErrForbidden
	}
	if err := actiongate.CheckRequest(requestID, nil); err != nil {
		return nil, err
	}
	if base.ProfileId == 0 || base.ActivationId == 0 || base.Version < 1 || plan.PackageDigest == "" {
		return nil, errors.New("a reviewed package and published target are required")
	}
	digest, err := plan.Digest()
	if err != nil {
		return nil, err
	}
	if !actiongate.DigestEqual(digest, plan.Reviewed) {
		return nil, ErrPackageRequestChanged
	}
	receipt := PackageReceipt{RequestId: requestID, Actor: base.Actor, ProfileId: base.ProfileId,
		ActivationId: base.ActivationId, PackageDigest: plan.PackageDigest, PlanDigest: digest}
	if found, err := api.replayPackage(ctx, receipt, base); found != nil || err != nil {
		return found, err
	}
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error {
		// Profile first, as for policy and activation. Child inserts must
		// acquire SHARE on it before committing. Hold existing definitions
		// through commit too: an in-place edit needn't touch the parent.
		p, err := lockProfileForDelete(tx, base.ProfileId, base.Profile)
		if err != nil {
			return err
		}
		stale := rdb.NewStaleWriteError("automation package target")
		if err := rdb.RefuseIfMoved(p.UpdatedAt, &base.UpdatedAt, stale); err != nil {
			return err
		}
		writer := NewApi(&rdb.RdbManager{Database: tx})
		locked := tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
		target, err := writer.packageTarget(ctx, locked, p)
		if err != nil {
			return err
		}
		target.Base.Actor = person.Principal
		if !target.Clean || !target.RaiseAlarm || target.Base != base || base.PolicyRevision < 1 {
			return stale
		}
		if err := plan.checkInput(target.Metrics); err != nil {
			return err
		}
		var taken int64
		if err := tx.Model(&DetectionRule{}).Where("token = ?", plan.Rule.Token).Count(&taken).Error; err != nil {
			return err
		}
		if taken != 0 {
			return conflict.New("choose an unused detection rule token")
		}
		rule, err := writer.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{DeviceProfileToken: p.Token,
			Token: plan.Rule.Token, Name: &plan.Rule.Name, Definition: string(plan.Rule.Definition), Enabled: false})
		if err != nil {
			return err
		}
		receipt.RuleId, receipt.EntityToken = rule.ID, rule.Token
		receipt.DraftDigest, err = writer.CurrentDraftDigest(ctx, p.ID)
		if err != nil {
			return err
		}
		return tx.Create(&receipt).Error
	}, readCommittedTx(db)...)
	if err != nil {
		if prior, replayErr := api.replayPackage(ctx, receipt, base); prior != nil || replayErr != nil {
			return prior, replayErr
		}
		return nil, err
	}
	return &PackageResult{PackageReceipt: receipt}, nil
}

func (plan PackageChange) checkInput(metrics []*MetricDefinition) error {
	var rule struct {
		When struct{ Metric string }
	}
	if err := json.Unmarshal(plan.Rule.Definition, &rule); err != nil {
		return err
	}
	m := plan.Measurement
	var found *MetricDefinition
	for _, row := range metrics {
		if row.MetricKey == rule.When.Metric {
			if found != nil {
				return errors.New("ambiguous package measurement")
			}
			found = row
		}
	}
	if found == nil || m.Key == "" || m.Key != rule.When.Metric || found.Calculated() ||
		found.DataType != m.DataType || found.Unit.String != m.Unit {
		return errors.New("the measured input must match the reviewed key, type and unit")
	}
	return nil
}

func (api *Api) replayPackage(ctx context.Context, want PackageReceipt, base PackageBaseline) (*PackageResult, error) {
	var row PackageReceipt
	err := api.RDB.DB(ctx).Where("request_id = ?", want.RequestId).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !actiongate.DigestEqual(row.PlanDigest, want.PlanDigest) {
		return nil, ErrPackageRequestChanged
	}
	result := &PackageResult{PackageReceipt: row, Replayed: true, Drifted: true}
	target, err := api.AutomationPackageTarget(ctx, base.Profile)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	result.Drifted = target.Base.ProfileId != row.ProfileId || target.Base.ActivationId != row.ActivationId ||
		target.Base.PolicyRevision != base.PolicyRevision || target.Base.DraftDigest != row.DraftDigest
	return result, nil
}
