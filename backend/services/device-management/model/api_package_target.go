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
	w "github.com/devicechain-io/dc-microservice/solutionwire"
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
	Base                        PackageBaseline
	Clean, Protected, RuleLimit bool
	Metrics                     []*MetricDefinition
	Rules                       []*DetectionRule
	TakenTokens                 map[string]bool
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
	if token == "" { // An incomplete plan still needs the same reader.
		return nil, nil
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
	t.RuleLimit = len(t.Rules) >= MaxChildrenPerProfile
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

// Snapshot sends only the token occupancy the planner can ask about.
func (t *PackageTarget) Snapshot(tokens map[string]string) *w.PackageTarget {
	if t == nil {
		return nil
	}
	b := t.Base
	out := &w.PackageTarget{Tenant: b.Tenant, Profile: b.Profile, ProfileID: b.ProfileId, Version: b.Version,
		Protected: t.Protected, Clean: t.Clean, RaiseAlarm: true, TakenTokens: map[string]bool{}}
	for _, token := range tokens {
		out.TakenTokens[token] = t.TakenTokens[token]
	}
	for _, m := range t.Metrics {
		out.Metrics = append(out.Metrics, &w.TargetMetric{Tenant: m.TenantId, ProfileID: m.DeviceProfileId, Measured: !m.Calculated(),
			Metric: w.Reading{Key: m.MetricKey, Name: m.Name.String, DataType: m.DataType, Unit: m.Unit.String}})
	}
	for _, r := range t.Rules {
		out.Rules = append(out.Rules, &w.TargetRule{Tenant: r.TenantId, ProfileID: r.DeviceProfileId, Token: r.Token,
			Name: r.Name.String, Definition: r.Definition, Enabled: r.Enabled, ProfileWide: !r.GroupScoped()})
	}
	return out
}

func (t *PackageTarget) Change(file string, alarm w.RulePlan) (*PackageChange, error) {
	for _, m := range t.Metrics {
		if m.MetricKey == alarm.Measurement {
			change := &PackageChange{Base: t.Base, PackageDigest: reviewHash([]byte(file)), Rule: *alarm.Create,
				Measurement: w.Metric{Token: m.Token, Key: m.MetricKey, Name: m.Name.String, DataType: m.DataType, Unit: m.Unit.String}}
			var err error
			change.Reviewed, err = change.Digest()
			return change, err
		}
	}
	return nil, ErrPackageRequestChanged
}
