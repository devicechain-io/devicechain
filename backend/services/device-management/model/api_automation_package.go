// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"gorm.io/gorm"
)

func AutomationPackagesEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_AUTOMATION_PACKAGES_PREVIEW")
}

// AutomationPackagesRefusal is the answer while packages are switched off: the refusal for the
// rights the operation asks for (auth.DeviceRead, or auth.DeviceWrite to apply), else ErrFeatureOff.
func AutomationPackagesRefusal(ctx context.Context, right auth.Authority) error {
	var err error
	if right == auth.DeviceWrite {
		_, err = authorizePackageAuthor(ctx)
	} else {
		_, err = authorizePackageReader(ctx, "automation packages")
	}
	if err != nil {
		return err
	}
	return ErrFeatureOff
}

// authorizePackageReader is who may export or plan: a person with device:read over the whole tenant.
func authorizePackageReader(ctx context.Context, operation string) (actiongate.Approver, error) {
	person, err := authorizeAutomationPerson(ctx, auth.DeviceRead, operation)
	if err != nil {
		return person, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || tenant != person.Claims.Tenant || core.IsSystemContext(ctx) {
		return person, auth.ErrForbidden
	}
	return person, nil
}

// AutomationPackageSource is what an export starts from: the rows as published, with
// their source identities. Only the package compiler's portable output may reach a user.
type AutomationPackageSource struct {
	Rules   []*DetectionRule
	Metrics []*MetricDefinition
}

// AutomationPackageSource selects rules in request order and the metric catalog
// from the same published version, even after a rollback or a draft edit.
func (api *Api) AutomationPackageSource(ctx context.Context, profileToken string, version int32, ruleTokens []string) (*AutomationPackageSource, error) {
	if _, err := authorizePackageReader(ctx, "automation package exports"); err != nil {
		return nil, err
	}
	if version < 1 || len(ruleTokens) > solutionwire.MaxRules {
		return nil, &InvalidArgumentError{Msg: fmt.Sprintf("select a published version and at most %d rules", solutionwire.MaxRules)}
	}
	for i, token := range ruleTokens {
		if core.ValidateToken(token) != nil || slices.Contains(ruleTokens[:i], token) {
			return nil, &InvalidArgumentError{Msg: "select distinct valid rule tokens"}
		}
	}

	// Resolve the token and version in one tenant-scoped statement. The ingest
	// helper treats a missing version as empty, but export requires a real row.
	db := api.RDB.DB(ctx)
	profileID := db.Model(&DeviceProfile{}).Select("id").Where("token = ?", profileToken)
	var published DeviceProfileVersion
	if err := db.Select("snapshot").Where("device_profile_id = (?) AND version = ?", profileID, version).Take(&published).Error; err != nil {
		return nil, err
	}
	snap, err := parseProfileSnapshot(published.Snapshot)
	if err != nil {
		return nil, err
	}
	selected := make([]*DetectionRule, len(ruleTokens))
	for _, rule := range snap.Rules {
		if rule == nil {
			return nil, fmt.Errorf("invalid published rule")
		}
		if len(ruleTokens) == 0 {
			selected = append(selected, rule)
		} else if i := slices.Index(ruleTokens, rule.Token); i >= 0 {
			if selected[i] != nil {
				return nil, fmt.Errorf("ambiguous published rule")
			}
			selected[i] = rule
		}
	}
	if slices.Contains(selected, nil) {
		return nil, gorm.ErrRecordNotFound
	}
	return &AutomationPackageSource{Rules: selected, Metrics: snap.Metrics}, nil
}
