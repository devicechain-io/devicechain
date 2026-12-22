// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/intent"
)

type IntentExecutionIdentityInput struct {
	DeviceId, Token string
}

type IntentExecutionInput struct {
	IntentId, Epoch, CompilerBuild                                                     string
	Version                                                                            int32
	Target                                                                             IntentSeamTargetInput
	Class, Key, ValueType, Value                                                       string
	MaxDevices, MinIntervalSeconds, MaxLinesPerReconcile, MaxActuationsPerDevicePerDay int32
	ManualDwellSeconds                                                                 *int32
	Reviewed                                                                           []IntentExecutionIdentityInput
}

func executionID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		return 0, errors.New("execution ids and epochs must be positive decimal integers")
	}
	return id, nil
}

func (in IntentExecutionInput) request() (model.IntentExecutionRequest, error) {
	var r model.IntentExecutionRequest
	var err error
	if r.IntentID, err = executionID(in.IntentId); err != nil {
		return r, err
	}
	if r.Epoch, err = executionID(in.Epoch); err != nil {
		return r, err
	}
	r.Version, r.CompilerBuild = int64(in.Version), in.CompilerBuild
	dwell := int64(intent.DefaultManualDwellSeconds)
	if in.ManualDwellSeconds != nil {
		dwell = int64(*in.ManualDwellSeconds)
	}
	r.Spec = intent.Spec{
		Target: intent.Target{GroupToken: in.Target.GroupToken, GroupVersion: int64(in.Target.Version)},
		Class:  intent.Class(in.Class), Point: intent.Point{ConfigKey: in.Key},
		Value:   intent.Value{ValueType: in.ValueType, Value: &in.Value},
		Ceiling: intent.Ceiling{MaxDevices: int64(in.MaxDevices)},
		Reconcile: intent.Reconcile{MinIntervalSeconds: int64(in.MinIntervalSeconds),
			MaxLinesPerReconcile: int64(in.MaxLinesPerReconcile), MaxActuationsPerDevicePerDay: int64(in.MaxActuationsPerDevicePerDay),
			ManualDwellSeconds: dwell},
	}
	if len(in.Reviewed) > intent.MaxDevicesPerIntent {
		return r, errors.New("reviewed cohort exceeds the platform ceiling")
	}
	for _, m := range in.Reviewed {
		id, err := executionID(m.DeviceId)
		if err != nil {
			return r, err
		}
		r.Reviewed = append(r.Reviewed, model.ExecutionIdentity{DeviceID: id, Token: m.Token})
	}
	return r, nil
}

type executionArgs struct {
	Input          IntentExecutionInput
	ExpectedDigest *string
	Offset         *int32
}

func (r *SchemaResolver) PreviewIntentExecution(ctx context.Context, args executionArgs) (*executionPreviewResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	req, err := args.Input.request()
	if err != nil {
		return nil, err
	}
	var expected string
	if args.ExpectedDigest != nil {
		expected = *args.ExpectedDigest
		if expected == "" {
			return nil, errors.New("expectedDigest cannot be empty")
		}
	}
	offset := 0
	if args.Offset != nil {
		offset = int(*args.Offset)
	}
	if offset < 0 || (offset > 0 && expected == "") {
		return nil, errors.New("a continuation requires a positive offset and expectedDigest")
	}
	out, err := r.GetApi(ctx).PreviewIntentExecution(ctx, req, expected)
	if err != nil {
		return nil, err
	}
	if out.Code == "" && offset > len(out.Members) {
		return nil, errors.New("member offset exceeds the cohort size")
	}
	return &executionPreviewResolver{out, offset}, nil
}

type executionPreviewResolver struct {
	m      *model.IntentExecutionPreview
	offset int
}

func (r *executionPreviewResolver) Rejected() bool { return r.m.Code != "" }
func (r *executionPreviewResolver) Code() *string  { return optional(r.m.Code) }
func (r *executionPreviewResolver) Snapshot() *executionSnapshotResolver {
	if r.Rejected() {
		return nil
	}
	return &executionSnapshotResolver{r.m, r.offset, min(r.offset+500, len(r.m.Members))}
}

type executionSnapshotResolver struct {
	m          *model.IntentExecutionPreview
	start, end int
}

func (r *executionSnapshotResolver) DigestVersion() int32     { return r.m.DigestVersion }
func (r *executionSnapshotResolver) Digest() string           { return r.m.Digest }
func (r *executionSnapshotResolver) MemberCount() int32       { return int32(len(r.m.Members)) }
func (r *executionSnapshotResolver) MaxDevicesPerWave() int32 { return r.m.MaxDevicesPerWave }
func (r *executionSnapshotResolver) MaxWavesPerHour() int32   { return r.m.MaxWavesPerHour }
func (r *executionSnapshotResolver) MaxOpenWaves() int32      { return r.m.MaxOpenWaves }
func (r *executionSnapshotResolver) ClaimGeneration() string {
	return strconv.FormatInt(r.m.ClaimGeneration, 10)
}
func (r *executionSnapshotResolver) ClaimsEnforced() bool { return r.m.ClaimsEnforced }
func (r *executionSnapshotResolver) MaxPostsPerSecond() int32 {
	return int32(*r.m.Safety.MaxPostsPerSecond)
}
func (r *executionSnapshotResolver) FailureThreshold() int32 {
	return int32(*r.m.Safety.FailureThreshold)
}
func (r *executionSnapshotResolver) AmbiguityThreshold() int32 {
	return int32(*r.m.Safety.AmbiguityThreshold)
}
func (r *executionSnapshotResolver) Interlock() string { return r.m.Interlock }
func (r *executionSnapshotResolver) Members() []*executionMemberResolver {
	return executionMembers(r.m.Members[r.start:r.end])
}
func (r *executionSnapshotResolver) Wave() []*executionMemberResolver {
	return executionMembers(r.m.Wave)
}
func (r *executionSnapshotResolver) NextOffset() *int32 {
	if r.end == len(r.m.Members) {
		return nil
	}
	end := int32(r.end)
	return &end
}

type executionMemberResolver struct{ m model.ExecutionMember }

func executionMembers(rows []model.ExecutionMember) []*executionMemberResolver {
	out := make([]*executionMemberResolver, len(rows))
	for i, m := range rows {
		out[i] = &executionMemberResolver{m}
	}
	return out
}
func (r *executionMemberResolver) DeviceId() string   { return strconv.FormatInt(r.m.DeviceID, 10) }
func (r *executionMemberResolver) Token() string      { return r.m.Token }
func (r *executionMemberResolver) Generation() string { return strconv.FormatInt(r.m.Generation, 10) }
func (r *executionMemberResolver) Revision() string   { return strconv.FormatInt(r.m.Revision, 10) }
func (r *executionMemberResolver) Claim() string      { return r.m.Claim }
func (r *executionMemberResolver) Code() string       { return r.m.Code }
