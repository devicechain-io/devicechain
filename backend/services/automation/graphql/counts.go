// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

func (r *SchemaResolver) IntentConfigurationCounts(ctx context.Context, args struct {
	Token        string
	ProfileToken *string
}) (*configurationCountsResolver, error) {
	if _, err := r.intentCaller(ctx, auth.IntentRead, auth.DeviceRead); err != nil {
		return nil, err
	}
	api, err := r.api()
	if err != nil {
		return nil, err
	}
	out, err := api.ReadConfigurationCounts(ctx, args.Token, args.ProfileToken)
	if err != nil {
		return nil, err
	}
	return &configurationCountsResolver{out}, nil
}

type configurationCountsResolver struct{ counts model.ConfigurationCounts }

func (r *configurationCountsResolver) IntentToken() string   { return r.counts.IntentToken }
func (r *configurationCountsResolver) IntentVersion() *int32 { return r.counts.IntentVersion }
func (r *configurationCountsResolver) GroupToken() *string   { return r.counts.GroupToken }
func (r *configurationCountsResolver) GroupVersion() *int32  { return r.counts.GroupVersion }
func (r *configurationCountsResolver) ProfileToken() *string { return r.counts.ProfileToken }
func (r *configurationCountsResolver) Availability() string  { return r.counts.Availability }
func (r *configurationCountsResolver) Reason() *string {
	if r.counts.Reason == "" {
		return nil
	}
	return &r.counts.Reason
}
func (r *configurationCountsResolver) Snapshot() *countSnapshotResolver {
	return resolveCountSnapshot(r.counts.Snapshot)
}
func (r *configurationCountsResolver) LastGoodSnapshot() *countSnapshotResolver {
	return resolveCountSnapshot(r.counts.LastGoodSnapshot)
}

type countSnapshotResolver struct {
	snapshot *model.ConfigurationCountSnapshot
}

func resolveCountSnapshot(s *model.ConfigurationCountSnapshot) *countSnapshotResolver {
	if s == nil {
		return nil
	}
	return &countSnapshotResolver{s}
}

func (r *countSnapshotResolver) ObservedAt() string { return rfc3339(r.snapshot.ObservedAt) }
func (r *countSnapshotResolver) MemberCount() int32 { return r.snapshot.MemberCount }
func (r *countSnapshotResolver) Quiet() int32       { return r.snapshot.Quiet }
func (r *countSnapshotResolver) DesiredRecord() *desiredConfigurationCountsResolver {
	return &desiredConfigurationCountsResolver{r.snapshot.DesiredRecord}
}
func (r *countSnapshotResolver) Reported() *reportedConfigurationCountsResolver {
	return &reportedConfigurationCountsResolver{r.snapshot.Reported}
}

type desiredConfigurationCountsResolver struct {
	model.DesiredConfigurationCounts
}

func (r *desiredConfigurationCountsResolver) InSync() int32 {
	return r.DesiredConfigurationCounts.InSync
}
func (r *desiredConfigurationCountsResolver) Drifted() int32 {
	return r.DesiredConfigurationCounts.Drifted
}
func (r *desiredConfigurationCountsResolver) KeyUndeclared() int32 {
	return r.DesiredConfigurationCounts.KeyUndeclared
}
func (r *desiredConfigurationCountsResolver) DeclaredTypeMismatch() int32 {
	return r.DesiredConfigurationCounts.DeclaredTypeMismatch
}

type reportedConfigurationCountsResolver struct {
	model.ReportedConfigurationCounts
}

func (r *reportedConfigurationCountsResolver) NeverReported() int32 {
	return r.ReportedConfigurationCounts.NeverReported
}
func (r *reportedConfigurationCountsResolver) Confirmed() int32 {
	return r.ReportedConfigurationCounts.Confirmed
}
func (r *reportedConfigurationCountsResolver) Rejected() int32 {
	return r.ReportedConfigurationCounts.Rejected
}
func (r *reportedConfigurationCountsResolver) Pending() int32 {
	return r.ReportedConfigurationCounts.Pending
}
func (r *reportedConfigurationCountsResolver) Unverified() int32 {
	return r.ReportedConfigurationCounts.Unverified
}
