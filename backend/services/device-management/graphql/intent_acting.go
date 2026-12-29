// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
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
func (r *IntentExecutionResolver) ReviewedDevices() int32 { return r.M.DeviceCount }
func (r *IntentExecutionResolver) StopCode() *string      { return optional(r.M.Permit.StopCode) }
func (r *IntentExecutionResolver) StartedBy() *string     { return optional(r.M.Permit.StartedBy) }
func (r *IntentExecutionResolver) StartedAt() *string     { return util.FormatTime(r.M.Permit.StartedAt) }
func (r *IntentExecutionResolver) StoppedBy() *string     { return optional(r.M.Permit.ClosedBy) }
func (r *IntentExecutionResolver) StoppedAt() *string     { return optionalTime(r.M.Permit.ClosedAt) }
func (r *IntentExecutionResolver) ConfirmedUntil() *string {
	return optionalTime(r.M.Permit.LeaseUntil)
}
func (r *IntentExecutionResolver) LastBulkChange() *string {
	return optional(r.M.Permit.LastWaveToken)
}
func (r *IntentExecutionResolver) LastBulkChangeAt() *string {
	return optionalTime(r.M.Permit.LastWaveAt)
}
func (r *IntentExecutionResolver) WaitingCode() *string {
	if r.M.State != model.IntentExecutionActive {
		return nil
	}
	return optional(r.M.Permit.LastCode)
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

func (r *SchemaResolver) IntentExecution(ctx context.Context, args struct{ IntentToken string }) (*IntentExecutionResolver, error) {
	if _, err := fleetCaller(ctx, fleetReadAuthorities...); err != nil {
		return nil, err
	}
	return intentExecutionResult(r.GetApi(ctx).IntentExecution(ctx, args.IntentToken))
}

type IntentPermitResolver struct{ m model.IntentPermit }

func (r *IntentPermitResolver) PermitId() string       { return strconv.FormatUint(uint64(r.m.ID), 10) }
func (r *IntentPermitResolver) IntentToken() string    { return r.m.IntentToken }
func (r *IntentPermitResolver) ApprovalDigest() string { return r.m.ApprovalDigest }
func (r *IntentPermitResolver) ApprovalRound() int32   { return r.m.ApprovalRound }

// IntentPermits tells the automation area which approvals to confirm.
func (r *SchemaResolver) IntentPermits(ctx context.Context) ([]*IntentPermitResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	rows, err := r.GetApi(ctx).IntentPermits(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*IntentPermitResolver, len(rows))
	for i := range rows {
		out[i] = &IntentPermitResolver{rows[i]}
	}
	return out, nil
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
	Reviewers                                              []IntentReviewerInput
}

type IntentReviewerInput struct{ Principal, Incarnation string }

// OfferIntentExecution, RunIntentWave and WithdrawIntentPermits are the only writes the automation area may
// ask for. None lets it act: the first waits for a person, the second is judged on what that person
// started, and the third only takes permission away.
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
	reviewers := make([]model.PrincipalIncarnation, len(in.Reviewers))
	for i, p := range in.Reviewers {
		reviewers[i] = model.PrincipalIncarnation(p)
	}
	return intentExecutionResult(r.GetApi(ctx).OfferIntentExecution(ctx, model.IntentExecutionOffer{Reviewers: reviewers, IntentID: id, Epoch: epoch,
		IntentToken: in.IntentToken, Version: in.Version, ApprovalRound: in.ApprovalRound, CompilerBuild: in.CompilerBuild,
		Spec: in.Spec, SpecDigest: in.SpecDigest, ApprovalDigest: in.ApprovalDigest, Members: members, ExpiresAt: expires}))
}

type IntentWaveResultResolver struct{ code string }

func (r *IntentWaveResultResolver) Code() *string { return optional(r.code) }

func (r *SchemaResolver) RunIntentWave(ctx context.Context, args struct {
	PermitId string
	StopCode *string
}) (*IntentWaveResultResolver, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return nil, err
	}
	id, err := executionID(args.PermitId)
	if err != nil {
		return nil, err
	}
	stop := ""
	if args.StopCode != nil {
		if stop = *args.StopCode; !intentStopCode.MatchString(stop) {
			return nil, errors.New("stopCode must be an upper-case code")
		}
	}
	code, err := r.GetApi(ctx).RunIntentWave(ctx, uint(id), stop)
	if err != nil {
		return nil, err
	}
	return &IntentWaveResultResolver{code}, nil
}

func (r *SchemaResolver) WithdrawIntentPermits(ctx context.Context, args struct{ PermitIds []string }) (bool, error) {
	if err := intentSeamCaller(ctx); err != nil {
		return false, err
	}
	if len(args.PermitIds) > rdb.MaxLookupKeys {
		return false, fmt.Errorf("at most %d permits can be withdrawn at once", rdb.MaxLookupKeys)
	}
	ids := make([]uint, len(args.PermitIds))
	for i, raw := range args.PermitIds {
		id, err := executionID(raw)
		if err != nil {
			return false, err
		}
		ids[i] = uint(id)
	}
	err := r.GetApi(ctx).WithdrawIntentPermits(ctx, ids)
	return err == nil, err
}

var intentStopCode = regexp.MustCompile(`^[A-Z][A-Z_]{0,63}$`)
