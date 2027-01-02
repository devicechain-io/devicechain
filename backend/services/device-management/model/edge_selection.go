// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// EdgeProfiles reads one tenant snapshot for an eligibility preview. Pass the
// original pairs to the decision even when a child is absent from the result.
// Deployment must recheck the bindings under its own locks.
func (api *Api) EdgeProfiles(ctx context.Context, pairs []contract.EdgePair) (map[string]contract.EdgeProfile, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return nil, core.ErrNoTenant
	}
	if len(pairs) > contract.MaxEdgePairs {
		return nil, limit.Exceeded("child and rule pairs", len(pairs), contract.MaxEdgePairs)
	}
	tokens := make([]string, len(pairs))
	for i, pair := range pairs {
		tokens[i] = pair.Child
	}
	out := make(map[string]contract.EdgeProfile)
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, tx *gorm.DB) error {
		var children []*Device
		if err := rdb.FindByKeys(tx.Preload("DeviceType.Profile"), &children, "token", tokens); err != nil {
			return err
		}
		return loadEdgeProfiles(tx, tenant, children, out)
	})
	return out, err
}

func loadEdgeProfiles(tx *gorm.DB, tenant string, children []*Device, out map[string]contract.EdgeProfile) error {
	loaded := make(map[uint]contract.EdgeProfile)
	for _, child := range children {
		out[child.Token] = contract.EdgeProfile{Tenant: tenant, Disabled: child.IsDisabled()}
		if child.IsDisabled() || child.DeviceType == nil || child.DeviceType.Profile == nil {
			continue
		}
		p := child.DeviceType.Profile
		if !p.ActiveVersion.Valid {
			continue
		}
		if _, found := loaded[p.ID]; !found {
			v, err := activeProfileVersionOnDB(tx, p)
			if err != nil {
				return err
			}
			profile, err := edgeProfile(tenant, p.Token, v)
			if err != nil {
				return err
			}
			loaded[p.ID] = profile
		}
		out[child.Token] = loaded[p.ID]
	}
	return nil
}

func edgeProfile(tenant, token string, v *DeviceProfileVersion) (contract.EdgeProfile, error) {
	snap, err := parseProfileSnapshot(v.Snapshot)
	if err != nil {
		return contract.EdgeProfile{}, err
	}
	p := contract.EdgeProfile{
		Tenant:              tenant,
		ProfileVersionToken: fmt.Sprintf("%s@%d", token, v.Version),
		Rules:               make(map[string]contract.EdgeRule),
		Metrics:             make(map[string]contract.EdgeMetric),
	}
	for _, r := range snap.Rules {
		if r == nil {
			return contract.EdgeProfile{}, errors.New("missing frozen rule")
		}
		if _, exists := p.Rules[r.Token]; exists {
			return contract.EdgeProfile{}, errors.New("duplicate frozen rule")
		}
		p.Rules[r.Token] = contract.EdgeRule{
			Enabled:    r.Enabled,
			Scoped:     r.EntityGroupToken != nil || r.EntityGroupVersion != nil,
			Definition: string(r.Definition),
		}
	}
	for _, m := range snap.Metrics {
		if m == nil {
			return contract.EdgeProfile{}, errors.New("missing frozen metric")
		}
		if _, exists := p.Metrics[m.MetricKey]; exists {
			return contract.EdgeProfile{}, errors.New("duplicate frozen metric")
		}
		resolved := m.Resolved()
		p.Metrics[m.MetricKey] = contract.EdgeMetric{
			Double:     m.DataType == string(MetricDouble),
			Calculated: m.Calculated(),
			Validated:  m.MinValue.Valid || m.MaxValue.Valid || resolved.AllowedValueCount() > 0,
		}
	}
	return p, nil
}
