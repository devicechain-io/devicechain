// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// PackageBaseline accompanies the reviewed rule, even when the same version
// is activated again. The policy revision is zero while staging is blocked.
type PackageBaseline struct {
	Tenant, Actor, Profile  string
	ProfileId, ActivationId uint
	Version, PolicyRevision int32
	UpdatedAt, DraftDigest  string
}

// PackageTarget supplies the planner's catalogs. Definition rows are draft
// rows, including disabled rules. Token occupancy spans the entire tenant.
type PackageTarget struct {
	Base                         PackageBaseline
	Clean, Protected, RaiseAlarm bool
	Metrics                      []*MetricDefinition
	Rules                        []*DetectionRule
	TakenTokens                  map[string]bool
}

func (api *Api) AutomationPackageTarget(ctx context.Context, token string) (*PackageTarget, error) {
	person, err := authorizeAutomationPerson(ctx, auth.DeviceRead, "automation package plans")
	if err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != person.Claims.Tenant || core.IsSystemContext(ctx) {
		return nil, auth.ErrForbidden
	}
	var target *PackageTarget
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		p, err := api.deviceProfileByToken(ctx, token)
		if err != nil {
			return err
		}
		target, err = api.packageTarget(ctx, tx, p)
		if err != nil {
			return err
		}
		target.Base.Actor = person.Principal
		var tokens []string
		if err := tx.Model(&DetectionRule{}).Pluck("token", &tokens).Error; err != nil {
			return err
		}
		target.TakenTokens = make(map[string]bool, len(tokens))
		for _, key := range tokens {
			target.TakenTokens[key] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return target, nil
}

func (api *Api) packageTarget(ctx context.Context, db *gorm.DB, p *DeviceProfile) (*PackageTarget, error) {
	raw, err := api.buildProfileSnapshotDB(db, p.ID)
	if err != nil {
		return nil, err
	}
	draft, err := parseProfileSnapshot(raw)
	if err != nil {
		return nil, err
	}
	digest, err := SnapshotDigest(raw)
	if err != nil {
		return nil, err
	}
	policy, pending, err := readReviewPolicy(api.RDB.DB(ctx), p.ID)
	if err != nil {
		return nil, err
	}
	t := &PackageTarget{Metrics: draft.Metrics, Rules: draft.Rules,
		Base: PackageBaseline{Tenant: p.TenantId, Profile: p.Token, ProfileId: p.ID, DraftDigest: digest,
			UpdatedAt: p.UpdatedAt.Format(time.RFC3339Nano)}}
	t.Protected = policy != nil && policy.Required
	if t.Protected && pending == nil {
		t.Base.PolicyRevision = policy.Revision
	}
	// Every profile supports raiseAlarm. Respect the ordinary draft rule ceiling.
	t.RaiseAlarm = len(t.Rules) < MaxChildrenPerProfile
	if !p.ActiveVersion.Valid {
		return t, nil
	}
	v, err := api.ActiveDeviceProfileVersion(ctx, p)
	if err != nil {
		return nil, err
	}
	a, err := api.latestReviewActivation(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if a == nil || a.Version != v.Version {
		return nil, fmt.Errorf("cannot confirm the profile activation")
	}
	t.Base.Version, t.Base.ActivationId = v.Version, a.ID
	published, err := SnapshotDigest(v.Snapshot)
	if err != nil {
		return nil, err
	}
	t.Clean = pending == nil && published == digest
	return t, nil
}
