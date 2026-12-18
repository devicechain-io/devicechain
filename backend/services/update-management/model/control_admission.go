// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// OTA has no local policy projection. Only isolated activation fixtures
// provide this reader. The v2.0 build switch covers config and commands only.
type updateControlReader func(context.Context, string, string, string) (updateAdmission, error)

type updateAdmission struct {
	active    control.Activation
	evidence  control.PolicyStamp
	decision  control.Decision
	quiesced  time.Time
	committed time.Time
}

var errUpdateDeferred = errors.New("update control admission is not verified")

// Grants are stateless and can have been issued by any replica, including
// one from the previous release. Count from verified quiescence of ALL
// issuers, using the maximum lifetime even if this pod has a shorter TTL.
// A premature commit never becomes safe just by waiting after the fact.
func (a updateAdmission) grantsDrained(now time.Time) bool {
	return !a.quiesced.IsZero() && !a.committed.After(now) &&
		!a.committed.Before(a.quiesced.Add(MaxCapabilityTTL))
}

func (api *Api) admitUpdate(ctx context.Context, device, target string) error {
	if api.updateControl == nil {
		// OTA remains in SHADOW until its own issuer fence is qualified.
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || device == "" || target == "" || core.IsSystemContext(ctx) {
		return errUpdateDeferred
	}
	a, err := api.updateControl(ctx, tenant, device, target)
	if err != nil || !a.active.Verified || a.active.Tenant != tenant {
		return errors.Join(errUpdateDeferred, err)
	}
	if a.active.Mode == control.ModeShadow && a.active.Epoch == 0 && a.active.Revision >= 0 {
		return nil
	}
	now := api.now()
	if a.active.Mode != control.ModeEnforce || a.active.Epoch <= 0 || a.active.Revision <= 0 ||
		a.evidence != a.active.PolicyStamp || !a.grantsDrained(now) || a.decision.ObservedAt == nil ||
		a.decision.ObservedAt.Before(a.committed) || a.decision.ValidUntil == nil ||
		a.decision.ObservedAt.After(now) || !now.Before(*a.decision.ValidUntil) {
		return errUpdateDeferred
	}
	switch control.ResolveActionAt(a.active, a.evidence, a.decision, now).Action {
	case control.ActionContinue:
		return nil
	case control.ActionRefuse:
		return refuse(string(a.decision.Reason), "a control claim covers this update")
	default:
		return errUpdateDeferred
	}
}
