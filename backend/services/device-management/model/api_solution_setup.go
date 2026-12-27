// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"gorm.io/gorm"
)

// SolutionReceipt records which profile and device type one setup request created, so the same
// request sent again (its answer was lost) finds them instead of creating or colliding. It
// declares no scope rule: a member limited to part of the tenant cannot author a profile.
type SolutionReceipt struct {
	ID        uint      `gorm:"primarykey"`
	CreatedAt time.Time `gorm:"not null"`
	rdb.TenantScoped
	RequestId       string `gorm:"size:128;not null"`
	Digest          string `gorm:"size:80;not null"`
	ProfileToken    string `gorm:"size:128;not null"`
	DeviceTypeToken string `gorm:"size:128;not null"`
}

// AuditLabel names the receipt by the profile it created.
func (r SolutionReceipt) AuditLabel() string { return r.ProfileToken }

// ErrSolutionRequestChanged refuses a request id that already created something else.
var ErrSolutionRequestChanged = conflict.New("this setup request already created a solution with different content; start a new setup")

// ErrSolutionRemoved refuses to replay a setup when what it created is gone or was replaced.
var ErrSolutionRemoved = conflict.New("the profile, device type or alarms this setup created were renamed, changed or deleted; start a new setup")

const maxSolutionRequestID = 128

// StageSolutionDevices creates a draft profile with its metrics and rules, and the device type that
// adopts it, in one transaction together with the request's receipt: all of it exists or none does.
// The second result is true when an earlier send of the same request had already created it.
//
// Only new resources are created. A token already in use refuses the whole request, so a setup never
// changes what the tenant had. Nothing is published.
func (api *Api) StageSolutionDevices(ctx context.Context, requestID, bundleJSON string) (*SolutionReceipt, bool, error) {
	if strings.TrimSpace(requestID) == "" || len(requestID) > maxSolutionRequestID {
		return nil, false, fmt.Errorf("a request id of 1 to %d characters is required", maxSolutionRequestID)
	}
	bundle, err := solutionwire.Decode(bundleJSON)
	if err != nil {
		return nil, false, err
	}
	sum := sha256.Sum256([]byte(bundleJSON))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if found, err := api.replaySolution(ctx, requestID, digest, bundle); found != nil || err != nil {
		return found, found != nil, err
	}
	receipt := &SolutionReceipt{RequestId: requestID, Digest: digest,
		ProfileToken: bundle.Profile.Token, DeviceTypeToken: bundle.DeviceType.Token}
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error {
		// First, so a second send of the same request waits here and then finds this one.
		if err := tx.Create(receipt).Error; err != nil {
			return err
		}
		return NewApi(&rdb.RdbManager{Database: tx}).createSolutionDevices(ctx, bundle)
	}, readCommittedTx(db)...)
	if err != nil {
		// A racing send of the same request may have won.
		if found, replayErr := api.replaySolution(ctx, requestID, digest, bundle); found != nil || errors.Is(replayErr, ErrSolutionRequestChanged) {
			return found, found != nil, replayErr
		}
		return nil, false, err
	}
	return receipt, false, nil
}

// replaySolution returns the receipt of an earlier send, nil when there was none, and an error when
// that send had other content or what it created is no longer there: the device type must still adopt
// the staged profile, and every staged rule must still be on it.
func (api *Api) replaySolution(ctx context.Context, requestID, digest string, b *solutionwire.DeviceBundle) (*SolutionReceipt, error) {
	var receipt SolutionReceipt
	err := api.RDB.DB(ctx).Where("request_id = ?", requestID).First(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if receipt.Digest != digest {
		return nil, ErrSolutionRequestChanged
	}
	profiles, err := api.DeviceProfilesByToken(ctx, []string{receipt.ProfileToken})
	if err != nil {
		return nil, err
	}
	types, err := api.DeviceTypesByToken(ctx, []string{receipt.DeviceTypeToken})
	if err != nil {
		return nil, err
	}
	tokens := make([]string, 0, len(b.Rules))
	for _, r := range b.Rules {
		tokens = append(tokens, r.Token)
	}
	rules, err := api.DetectionRulesByToken(ctx, tokens)
	if err != nil {
		return nil, err
	}
	if len(profiles) == 0 || len(types) == 0 || types[0].ProfileId == nil || *types[0].ProfileId != profiles[0].ID ||
		len(rules) != len(tokens) || slices.ContainsFunc(rules, func(r *DetectionRule) bool { return r.DeviceProfileId != profiles[0].ID }) {
		return nil, ErrSolutionRemoved
	}
	return &receipt, nil
}

// createSolutionDevices writes the bundle through the ordinary create paths, so every check a
// person's own save meets applies here too. api is bound to the caller's transaction.
func (api *Api) createSolutionDevices(ctx context.Context, b *solutionwire.DeviceBundle) error {
	optional := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	if _, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: b.Profile.Token,
		Name: optional(b.Profile.Name), Description: optional(b.Profile.Description)}); err != nil {
		return fmt.Errorf("device profile %q: %w", b.Profile.Token, err)
	}
	for _, m := range b.Metrics {
		if _, err := api.CreateMetricDefinition(ctx, &MetricDefinitionCreateRequest{Token: m.Token,
			DeviceProfileToken: b.Profile.Token, MetricKey: m.Key, Name: optional(m.Name),
			DataType: m.DataType, Unit: optional(m.Unit)}); err != nil {
			return fmt.Errorf("metric %q: %w", m.Token, err)
		}
	}
	for _, r := range b.Rules {
		if _, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{Token: r.Token,
			DeviceProfileToken: b.Profile.Token, Name: optional(r.Name),
			Definition: string(r.Definition), Enabled: true}); err != nil {
			return fmt.Errorf("detection rule %q: %w", r.Token, err)
		}
	}
	if _, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: b.DeviceType.Token,
		Name: optional(b.DeviceType.Name), Description: optional(b.DeviceType.Description),
		ProfileToken: &b.Profile.Token}); err != nil {
		return fmt.Errorf("device type %q: %w", b.DeviceType.Token, err)
	}
	return nil
}
