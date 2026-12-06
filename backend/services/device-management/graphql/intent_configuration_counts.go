// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/intent"
)

func (r *SchemaResolver) ConfigurationKeyStateCounts(ctx context.Context, args struct {
	Spec             string
	IntentVersion    int32
	ObservationBound int32
}) (*configurationKeyStateCountAnswerResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	spec, err := intent.Parse([]byte(args.Spec))
	if err != nil {
		return nil, err
	}
	out, err := r.GetApi(ctx).ConfigurationKeyStateCounts(ctx, spec, int64(args.IntentVersion), int(args.ObservationBound))
	if err != nil {
		return nil, err
	}
	return &configurationKeyStateCountAnswerResolver{out}, nil
}

type configurationKeyStateCountAnswerResolver struct{ answer *intentseam.CountAnswer }

func (r *configurationKeyStateCountAnswerResolver) Rejected() bool { return r.answer.Rejected }
func (r *configurationKeyStateCountAnswerResolver) Code() *string  { return optional(r.answer.Code) }
func (r *configurationKeyStateCountAnswerResolver) GroupToken() string {
	return r.answer.Target.GroupToken
}
func (r *configurationKeyStateCountAnswerResolver) GroupVersion() int32 {
	return r.answer.Target.Version
}
func (r *configurationKeyStateCountAnswerResolver) IntentVersion() int32 {
	return int32(r.answer.IntentVersion)
}
func (r *configurationKeyStateCountAnswerResolver) Snapshot() *configurationKeyStateSnapshotResolver {
	if r.answer.Snapshot == nil {
		return nil
	}
	return &configurationKeyStateSnapshotResolver{r.answer.Snapshot}
}

type configurationKeyStateSnapshotResolver struct{ snapshot *intentseam.CountSnapshot }

func (r *configurationKeyStateSnapshotResolver) ObservedAt() string {
	return r.snapshot.ObservedAt.UTC().Format(time.RFC3339Nano)
}
func (r *configurationKeyStateSnapshotResolver) Group() *configurationCohortResolver {
	return &configurationCohortResolver{r.snapshot.Group}
}
func (r *configurationKeyStateSnapshotResolver) ProfileUnavailable() bool {
	return r.snapshot.ProfileUnavailable
}
func (r *configurationKeyStateSnapshotResolver) Profiles() []*configurationProfileCountsResolver {
	profiles := make([]*configurationProfileCountsResolver, 0, len(r.snapshot.Profiles))
	for _, token := range slices.Sorted(maps.Keys(r.snapshot.Profiles)) {
		profiles = append(profiles, &configurationProfileCountsResolver{token, r.snapshot.Profiles[token]})
	}
	return profiles
}

type configurationProfileCountsResolver struct {
	token  string
	counts intentseam.CohortCounts
}

func (r *configurationProfileCountsResolver) Token() string { return r.token }
func (r *configurationProfileCountsResolver) Counts() *configurationCohortResolver {
	return &configurationCohortResolver{r.counts}
}

type configurationCohortResolver struct{ counts intentseam.CohortCounts }

func (r *configurationCohortResolver) MemberCount() int32 { return int32(r.counts.MemberCount) }
func (r *configurationCohortResolver) Quiet() int32       { return int32(r.counts.Quiet) }
func (r *configurationCohortResolver) DesiredRecord() *configurationDesiredCountsResolver {
	return &configurationDesiredCountsResolver{r.counts.DesiredRecord}
}
func (r *configurationCohortResolver) Reported() *configurationReportedCountsResolver {
	return &configurationReportedCountsResolver{r.counts.Reported}
}

type configurationDesiredCountsResolver struct{ counts intent.Counts }

func (r *configurationDesiredCountsResolver) InSync() int32 { return int32(r.counts.InSync) }
func (r *configurationDesiredCountsResolver) Drifted() int32 {
	return int32(r.counts.Drifted)
}
func (r *configurationDesiredCountsResolver) KeyUndeclared() int32 {
	return int32(r.counts.KeyUndeclared)
}
func (r *configurationDesiredCountsResolver) DeclaredTypeMismatch() int32 {
	return int32(r.counts.DeclaredTypeMismatch)
}

type configurationReportedCountsResolver struct{ counts intentseam.ReportedCounts }

func (r *configurationReportedCountsResolver) NeverReported() int32 {
	return int32(r.counts.NeverReported)
}
func (r *configurationReportedCountsResolver) Confirmed() int32  { return int32(r.counts.Confirmed) }
func (r *configurationReportedCountsResolver) Rejected() int32   { return int32(r.counts.Rejected) }
func (r *configurationReportedCountsResolver) Pending() int32    { return int32(r.counts.Pending) }
func (r *configurationReportedCountsResolver) Unverified() int32 { return int32(r.counts.Unverified) }
