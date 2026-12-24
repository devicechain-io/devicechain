// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
)

// OTA reads the authoritative policy without caching it. An enforcing build
// requires a positive answer even for a SHADOW tenant.
type updateControlReader func(context.Context, string, string, string) (updateAdmission, error)

type updateAdmission struct {
	active    control.Activation
	evidence  control.PolicyStamp
	decision  control.Decision
	quiesced  time.Time
	committed time.Time
}

type updateDeferred struct{}

func (updateDeferred) Error() string { return "update control admission is not verified" }
func (updateDeferred) Extensions() map[string]any {
	return map[string]any{"code": "UPDATE_CONTROL_DEFERRED"}
}

var errUpdateDeferred = updateDeferred{}

// SetControlPolicySource installs the service-authenticated user-management
// reader before serving. The policy endpoint can establish SHADOW. OTA's
// enforcing route remains excluded and requires independent activation proof.
func (api *Api) SetControlPolicySource(source controljournal.PolicySource) {
	api.controlPolicy = source
	api.updateControl = func(ctx context.Context, tenant, _, _ string) (updateAdmission, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		p, err := source(ctx, tenant)
		if err != nil || ctx.Err() != nil || p.TenantId != tenant || p.Revision < 0 || p.Requested == "" {
			return updateAdmission{}, errUpdateDeferred
		}
		mode, err := control.ResolveV112Mode(p.Requested, p.Effective)
		if err != nil {
			return updateAdmission{}, errUpdateDeferred
		}
		return updateAdmission{active: control.Activation{Mode: mode, Verified: true,
			PolicyStamp: control.PolicyStamp{Tenant: p.TenantId, Revision: p.Revision}}}, nil
	}
}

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
		if api.issuers().enabled {
			return errUpdateDeferred
		}
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || device == "" || target == "" || core.IsSystemContext(ctx) {
		return errUpdateDeferred
	}
	a, err := api.updateControl(ctx, tenant, device, target)
	if err != nil || !a.active.Verified || a.active.Tenant != tenant {
		return errUpdateDeferred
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
		// OTA is excluded. Even a current verdict after grant drain
		// cannot authorize an assignment, grant or download.
		return errUpdateDeferred
	case control.ActionRefuse:
		return refuse(string(a.decision.Reason), "a control claim covers this update")
	default:
		return errUpdateDeferred
	}
}
