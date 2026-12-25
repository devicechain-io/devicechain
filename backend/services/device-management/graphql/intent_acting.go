// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
)

type IntentExecutionPolicyResolver struct {
	M         model.IntentExecutionPolicy
	available bool
}

func (r *IntentExecutionPolicyResolver) Available() bool    { return r.available }
func (r *IntentExecutionPolicyResolver) Enabled() bool      { return r.M.Enabled }
func (r *IntentExecutionPolicyResolver) ChangedAt() *string { return util.FormatTime(r.M.ChangedAt) }
func (r *IntentExecutionPolicyResolver) ChangedBy() *string { return optional(r.M.ChangedBy) }

type IntentExecutionResolver struct{ M model.IntentExecution }

func (r *IntentExecutionResolver) IntentToken() string    { return r.M.IntentToken }
func (r *IntentExecutionResolver) Version() int32         { return r.M.Version }
func (r *IntentExecutionResolver) State() string          { return r.M.State }
func (r *IntentExecutionResolver) StopCode() *string      { return optional(r.M.StopCode) }
func (r *IntentExecutionResolver) TermsDigest() string    { return r.M.TermsDigest }
func (r *IntentExecutionResolver) ApprovalDigest() string { return r.M.ApprovalDigest }
func (r *IntentExecutionResolver) ApprovalRound() int32   { return r.M.ApprovalRound }
func (r *IntentExecutionResolver) Spec() string           { return r.M.Spec }
func (r *IntentExecutionResolver) ExpiresAt() string {
	return r.M.ExpiresAt.UTC().Format(time.RFC3339Nano)
}
func (r *IntentExecutionResolver) OfferedAt() string {
	return r.M.OfferedAt.UTC().Format(time.RFC3339Nano)
}
func (r *IntentExecutionResolver) StartedBy() *string { return optional(r.M.StartedBy) }
func (r *IntentExecutionResolver) StartedAt() *string { return optionalTime(r.M.StartedAt) }
func (r *IntentExecutionResolver) StoppedBy() *string { return optional(r.M.StoppedBy) }
func (r *IntentExecutionResolver) StoppedAt() *string { return optionalTime(r.M.StoppedAt) }
func (r *IntentExecutionResolver) LastBulkChange() *string {
	return optional(r.M.LastWaveToken)
}
func (r *IntentExecutionResolver) LastBulkChangeAt() *string { return optionalTime(r.M.LastWaveAt) }
func (r *IntentExecutionResolver) WaitingCode() *string      { return optional(r.M.LastCode) }
func (r *IntentExecutionResolver) ReviewedDevices() (int32, error) {
	var reviewed []json.RawMessage
	err := json.Unmarshal([]byte(r.M.Reviewed), &reviewed)
	return int32(len(reviewed)), err
}

func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return util.FormatTime(*t)
}

func intentExecutionResult(row *model.IntentExecution, err error) (*IntentExecutionResolver, error) {
	if err != nil || row == nil {
		return nil, err
	}
	return &IntentExecutionResolver{M: *row}, nil
}

// IntentExecution answers a person with device:read, and the automation area, which reads which
// approval an acting intent runs under before it asks for a wave.
func (r *SchemaResolver) IntentExecution(ctx context.Context, args struct{ IntentToken string }) (*IntentExecutionResolver, error) {
	if intentSeamCaller(ctx) != nil {
		if _, err := fleetCaller(ctx, fleetReadAuthorities...); err != nil {
			return nil, err
		}
	}
	return intentExecutionResult(r.GetApi(ctx).IntentExecution(ctx, args.IntentToken))
}

func (r *SchemaResolver) IntentExecutionPolicy(ctx context.Context) (*IntentExecutionPolicyResolver, error) {
	if _, err := fleetCaller(ctx, fleetReadAuthorities...); err != nil {
		return nil, err
	}
	api := r.GetApi(ctx)
	policy, err := api.IntentExecutionPolicy(ctx)
	if err != nil {
		return nil, err
	}
	return &IntentExecutionPolicyResolver{M: policy, available: api.IntentActing}, nil
}

func (r *SchemaResolver) SetIntentExecutionPolicy(ctx context.Context, args struct{ Enabled bool }) (*IntentExecutionPolicyResolver, error) {
	name, err := fleetCaller(ctx, auth.IntentActuationPolicy)
	if err != nil {
		return nil, err
	}
	api := r.GetApi(ctx)
	policy, err := api.SetIntentExecutionPolicy(ctx, args.Enabled, name)
	if err != nil {
		return nil, err
	}
	return &IntentExecutionPolicyResolver{M: policy, available: api.IntentActing}, nil
}

func (r *SchemaResolver) StartIntentExecution(ctx context.Context, args struct{ IntentToken, TermsDigest string }) (*IntentExecutionResolver, error) {
	name, err := fleetCaller(ctx, auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate)
	if err != nil {
		return nil, err
	}
	return intentExecutionResult(r.GetApi(ctx).StartIntentExecution(ctx, args.IntentToken, args.TermsDigest, fleetApprover(ctx, name)))
}

func (r *SchemaResolver) StopIntentExecution(ctx context.Context, args struct{ IntentToken string }) (*IntentExecutionResolver, error) {
	name, err := fleetCaller(ctx, auth.DeviceWrite)
	if err != nil {
		return nil, err
	}
	return intentExecutionResult(r.GetApi(ctx).StopIntentExecution(ctx, args.IntentToken, name))
}

type IntentExecutionOfferInput struct {
	IntentId, IntentToken                                  string
	Version                                                int32
	Epoch, CompilerBuild, Spec, SpecDigest, ApprovalDigest string
	ApprovalRound                                          int32
	ExpiresAt, Members                                     string
}

// OfferIntentExecution and RunIntentWave are the only writes the automation area may ask for. Neither
// lets it act: the first waits for a person, and the second is judged on what that person started.
func (r *SchemaResolver) OfferIntentExecution(ctx context.Context, args struct{ Input IntentExecutionOfferInput }) (*IntentExecutionResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	in := args.Input
	id, err := executionID(in.IntentId)
	if err != nil {
		return nil, err
	}
	epoch, err := executionID(in.Epoch)
	if err != nil {
		return nil, err
	}
	expires, err := time.Parse(time.RFC3339Nano, in.ExpiresAt)
	if err != nil {
		return nil, errors.New("expiresAt must be an RFC 3339 time")
	}
	encoded, err := base64.StdEncoding.DecodeString(in.Members)
	if err != nil {
		return nil, errors.New("members must be base64")
	}
	members, err := intent.DecodeMemberSet(encoded)
	if err != nil {
		return nil, err
	}
	return intentExecutionResult(r.GetApi(ctx).OfferIntentExecution(ctx, model.IntentExecutionOffer{IntentID: id, Epoch: epoch,
		IntentToken: in.IntentToken, Version: in.Version, ApprovalRound: in.ApprovalRound, CompilerBuild: in.CompilerBuild,
		Spec: in.Spec, SpecDigest: in.SpecDigest, ApprovalDigest: in.ApprovalDigest, Members: members, ExpiresAt: expires}))
}

type IntentWaveInput struct {
	IntentId, IntentToken      string
	Version                    int32
	Epoch                      string
	SpecDigest, ApprovalDigest string
	ApprovalRound              int32
	Standing                   bool
}

type IntentWaveResultResolver struct{ code string }

func (r *IntentWaveResultResolver) Code() *string { return optional(r.code) }

func (r *SchemaResolver) RunIntentWave(ctx context.Context, args struct{ Input IntentWaveInput }) (*IntentWaveResultResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	in := args.Input
	id, err := executionID(in.IntentId)
	if err != nil {
		return nil, err
	}
	epoch, err := executionID(in.Epoch)
	if err != nil {
		return nil, err
	}
	code, err := r.GetApi(ctx).RunIntentWave(ctx, model.IntentWaveRequest{IntentID: id, Epoch: epoch, IntentToken: in.IntentToken,
		Version: in.Version, ApprovalRound: in.ApprovalRound, SpecDigest: in.SpecDigest, ApprovalDigest: in.ApprovalDigest, Standing: in.Standing})
	if err != nil {
		return nil, err
	}
	return &IntentWaveResultResolver{code}, nil
}
