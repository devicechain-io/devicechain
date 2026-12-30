// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

func (r *SchemaResolver) OutcomeIntents(ctx context.Context, args struct {
	Token, ReviewDigest, After *string
	Version                    *int32
	First                      int32
}) (*outcomePage, error) {
	api, _, err := r.outcomeCaller(ctx, readsOnly, auth.IntentRead)
	if err != nil {
		return nil, err
	}
	f := model.OutcomeFilter{Token: args.Token, Version: args.Version, ReviewDigest: args.ReviewDigest}
	page, err := api.OutcomeIntents(ctx, f, args.After, args.First)
	return &outcomePage{page}, err
}

type outcomePage struct{ page model.OutcomePage }

func (p *outcomePage) NextCursor() *string { return p.page.NextCursor }
func (p *outcomePage) Rows() []*outcomeRow {
	rows := make([]*outcomeRow, len(p.page.Rows))
	for i := range rows {
		rows[i] = &outcomeRow{p.page.Rows[i]}
	}
	return rows
}

type outcomeRow struct{ v model.OutcomeRow }

func (r *outcomeRow) Token() string           { return r.v.Token }
func (r *outcomeRow) Version() int32          { return r.v.Version }
func (r *outcomeRow) Spec() string            { return r.v.Spec }
func (r *outcomeRow) SpecDigest() string      { return r.v.SpecDigest }
func (r *outcomeRow) Publisher() string       { return r.v.PublishedBy }
func (r *outcomeRow) PublishedAt() string     { return rfc3339(r.v.PublishedAt) }
func (r *outcomeRow) Retired() bool           { return r.v.Trial == nil }
func (r *outcomeRow) EvidenceDigest() *string { return optional(r.v.EvidenceDigest) }
func (r *outcomeRow) Trial() *outcomeTrial    { return resolveTrial(r.v.Trial) }
func (r *outcomeRow) ReviewedEvidence() *outcomeTrial {
	return resolveTrial(r.v.ReviewedEvidence)
}
func (r *outcomeRow) Approval() *IntentApprovalResolver {
	if r.v.Approval == nil {
		return nil
	}
	return &IntentApprovalResolver{*r.v.Approval}
}

type outcomeTrial struct{ m *model.OutcomeEvidence }

func resolveTrial(m *model.OutcomeEvidence) *outcomeTrial {
	if m == nil {
		return nil
	}
	return &outcomeTrial{m}
}

func trialTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	return new(rfc3339(t))
}

func (r *outcomeTrial) Since() string                             { return rfc3339(r.m.Since) }
func (r *outcomeTrial) FirstAt() *string                          { return trialTime(r.m.First.At) }
func (r *outcomeTrial) LastAt() *string                           { return trialTime(r.m.Last.At) }
func (r *outcomeTrial) CoveredMinutes() int32                     { return int32(r.m.CoveredMinutes) }
func (r *outcomeTrial) LongestGapMinutes() int32                  { return int32(r.m.LongestGapMinutes) }
func (r *outcomeTrial) Counts() bool                              { return r.m.Counts }
func (r *outcomeTrial) Fresh() bool                               { return r.m.Fresh }
func (r *outcomeTrial) OwnerQualified() *bool                     { return r.m.OwnerQualified }
func (r *outcomeTrial) ResetReason() *string                      { return optional(r.m.ResetReason) }
func (r *outcomeTrial) Refusal() *string                          { return optional(r.m.Refusal) }
func (r *outcomeTrial) DecisionsDigest() string                   { return r.m.DecisionsDigest }
func (r *outcomeTrial) Baseline() string                          { return strconv.FormatInt(r.m.Baseline, 10) }
func (r *outcomeTrial) RequiredApprovals() int32                  { return r.m.RequiredApprovals }
func (r *outcomeTrial) Actions() []*IntentShadowCodeCountResolver { return trialCounts(r.m.Actions) }
func (r *outcomeTrial) Reasons() []*IntentShadowCodeCountResolver { return trialCounts(r.m.Reasons) }

func trialCounts(counts map[string]int) []*IntentShadowCodeCountResolver {
	var out []*IntentShadowCodeCountResolver
	for _, code := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, &IntentShadowCodeCountResolver{code, int32(counts[code])})
	}
	return out
}
