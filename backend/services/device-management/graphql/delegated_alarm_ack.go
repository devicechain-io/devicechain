// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
)

type delegatedAckInput struct {
	Customer    string
	AlarmTokens []string
	Rationale   *string
}

func (in delegatedAckInput) request() model.DelegatedAlarmACKRequest {
	req := model.DelegatedAlarmACKRequest{Customer: in.Customer, AlarmTokens: in.AlarmTokens}
	if in.Rationale != nil {
		req.Rationale = *in.Rationale
	}
	return req
}

type delegatedAckTarget struct {
	alarm, device, raised string
}

func (t *delegatedAckTarget) AlarmToken() string  { return t.alarm }
func (t *delegatedAckTarget) DeviceToken() string { return t.device }
func (t *delegatedAckTarget) RaisedAt() string    { return t.raised }

type delegatedAckPreview struct{ p *model.DelegatedAlarmPreview }

func (r *delegatedAckPreview) Customer() string  { return r.p.Terms.Customer }
func (r *delegatedAckPreview) Rationale() string { return r.p.Terms.Rationale }
func (r *delegatedAckPreview) Digest() string    { return r.p.Digest }
func (r *delegatedAckPreview) Targets() []*delegatedAckTarget {
	out := make([]*delegatedAckTarget, 0, len(r.p.Terms.Targets))
	for _, target := range r.p.Terms.Targets {
		out = append(out, &delegatedAckTarget{target.AlarmToken, target.DeviceToken, rfc3339(target.RaisedAt)})
	}
	return out
}

// Only model-filtered receipts reach the schema. Never resolve stored proposal JSON.
type delegatedAckReceipt struct{ row *model.DelegatedAlarmReceipt }

func (r *delegatedAckReceipt) Token() string         { return r.row.Token }
func (r *delegatedAckReceipt) Status() string        { return r.row.Status }
func (r *delegatedAckReceipt) Customer() string      { return r.row.Terms.Customer }
func (r *delegatedAckReceipt) Proposer() string      { return r.row.Terms.Principal }
func (r *delegatedAckReceipt) CreatedAt() string     { return rfc3339(r.row.CreatedAt) }
func (r *delegatedAckReceipt) ExpiresAt() string     { return rfc3339(r.row.ExpiresAt) }
func (r *delegatedAckReceipt) TargetsWithheld() bool { return r.row.TargetsWithheld }
func (r *delegatedAckReceipt) Targets() []*delegatedAckTarget {
	preview := delegatedAckPreview{&model.DelegatedAlarmPreview{Terms: r.row.Terms}}
	return preview.Targets()
}

func (r *delegatedAckReceipt) sensitive(value string) *string {
	if r.row.TargetsWithheld {
		return nil
	}
	return &value
}

func (r *delegatedAckReceipt) RequestId() *string { return r.sensitive(r.row.RequestId) }
func (r *delegatedAckReceipt) Rationale() *string { return r.sensitive(r.row.Terms.Rationale) }
func (r *delegatedAckReceipt) Digest() *string    { return r.sensitive(r.row.Digest) }

func delegatedReceipt(row *model.DelegatedAlarmReceipt, err error) (*delegatedAckReceipt, error) {
	if err != nil {
		return nil, err
	}
	return &delegatedAckReceipt{row}, nil
}

func (r *SchemaResolver) PreviewDelegatedAlarmAck(ctx context.Context, args struct{ Input delegatedAckInput }) (*delegatedAckPreview, error) {
	p, err := r.GetApi(ctx).PreviewDelegatedAlarmACK(ctx, args.Input.request())
	if err != nil {
		return nil, err
	}
	return &delegatedAckPreview{p}, nil
}

func (r *SchemaResolver) SubmitDelegatedAlarmAck(ctx context.Context, args struct {
	Input     delegatedAckInput
	RequestId string
	Digest    string
}) (*delegatedAckReceipt, error) {
	api := r.GetApi(ctx)
	row, err := api.SubmitDelegatedAlarmACK(ctx, args.Input.request(), args.RequestId, args.Digest)
	if err != nil {
		return nil, err
	}
	// Recheck visibility and read the current decision for fresh submissions and retries alike.
	return delegatedReceipt(api.DelegatedAlarmProposalByToken(ctx, args.Input.Customer, row.Token))
}

type delegatedAckLookup struct{ Customer, Token string }

func (r *SchemaResolver) DelegatedAlarmAckReceipt(ctx context.Context, args delegatedAckLookup) (*delegatedAckReceipt, error) {
	return delegatedReceipt(r.GetApi(ctx).DelegatedAlarmProposalByToken(ctx, args.Customer, args.Token))
}

type delegatedAckPage struct {
	rows []model.DelegatedAlarmReceipt
	page *SearchResultsPaginationResolver
}

func (r *delegatedAckPage) Results() []*delegatedAckReceipt {
	out := make([]*delegatedAckReceipt, len(r.rows))
	for i := range r.rows {
		out[i] = &delegatedAckReceipt{&r.rows[i]}
	}
	return out
}

func (r *delegatedAckPage) Pagination() *SearchResultsPaginationResolver { return r.page }

func (r *SchemaResolver) DelegatedAlarmAckReceipts(ctx context.Context, args struct {
	Customer   string
	Pagination PaginationInput
}) (*delegatedAckPage, error) {
	rows, page, err := r.GetApi(ctx).ListDelegatedAlarmProposals(ctx, args.Customer, rdbPagination(args.Pagination))
	if err != nil {
		return nil, err
	}
	return &delegatedAckPage{rows, &SearchResultsPaginationResolver{M: page, S: r, C: ctx}}, nil
}

func (r *SchemaResolver) DelegatedAlarmAckForReview(ctx context.Context, args delegatedAckLookup) (*delegatedAckReceipt, error) {
	return delegatedReceipt(r.GetApi(ctx).DelegatedAlarmACKForReview(ctx, args.Customer, args.Token))
}

type delegatedAckDecision struct{ Customer, Token, Digest string }

func (r *SchemaResolver) ApproveDelegatedAlarmAck(ctx context.Context, args delegatedAckDecision) (*delegatedAckReceipt, error) {
	return delegatedReceipt(r.GetApi(ctx).ApproveDelegatedAlarmACK(ctx, args.Customer, args.Token, args.Digest))
}

func (r *SchemaResolver) RejectDelegatedAlarmAck(ctx context.Context, args delegatedAckDecision) (*delegatedAckReceipt, error) {
	return delegatedReceipt(r.GetApi(ctx).RejectDelegatedAlarmACK(ctx, args.Customer, args.Token, args.Digest))
}
