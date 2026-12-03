// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// The intent history reads: an intent's recorded plans and its shadow report. Both are reads of
// what the reconciler recorded, guarded as every other intent read (intentReader), and neither
// asks device-management anything.

func (r *SchemaResolver) IntentPlans(ctx context.Context, args struct {
	Token    string
	Criteria struct {
		PageNumber int32
		PageSize   int32
	}
}) (*IntentPlanSearchResultsResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	found, err := api.IntentPlans(ctx, args.Token,
		rdb.Pagination{PageNumber: args.Criteria.PageNumber, PageSize: args.Criteria.PageSize})
	if err != nil {
		return nil, err
	}
	return &IntentPlanSearchResultsResolver{m: found}, nil
}

func (r *SchemaResolver) IntentShadowReport(ctx context.Context, args struct {
	Token string
	From  string
	To    *string
}) (*IntentShadowReportResolver, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	from, err := windowTime("from", args.From)
	if err != nil {
		return nil, err
	}
	var to *time.Time
	if args.To != nil {
		t, err := windowTime("to", *args.To)
		if err != nil {
			return nil, err
		}
		to = &t
	}
	rep, err := api.ShadowReport(ctx, args.Token, from, to)
	if err != nil {
		return nil, err
	}
	return &IntentShadowReportResolver{m: rep}, nil
}

// windowTime parses one end of a report's window, refusing INVALID_WINDOW rather than guessing.
func windowTime(which, s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, &model.Error{Code: model.CodeInvalidWindow,
			Message: "the window's " + which + " is not an RFC 3339 timestamp"}
	}
	return t.UTC(), nil
}

// IntentPlanSearchResultsResolver resolves IntentPlanSearchResults.
type IntentPlanSearchResultsResolver struct {
	m *model.IntentPlanSearchResults
}

func (r *IntentPlanSearchResultsResolver) Results() []*IntentPlanResolver {
	out := make([]*IntentPlanResolver, len(r.m.Results))
	for i := range r.m.Results {
		out[i] = &IntentPlanResolver{m: &r.m.Results[i]}
	}
	return out
}
func (r *IntentPlanSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{m: r.m.Pagination}
}

// IntentShadowReportResolver resolves IntentShadowReport.
type IntentShadowReportResolver struct{ m *model.ShadowReport }

func (r *IntentShadowReportResolver) From() string { return rfc3339(r.m.From) }
func (r *IntentShadowReportResolver) To() string   { return rfc3339(r.m.To) }
func (r *IntentShadowReportResolver) JournalRetainedFrom() string {
	return rfc3339(r.m.JournalRetainedFrom)
}
func (r *IntentShadowReportResolver) PlansRecorded() (int32, error) {
	return int32Of("plans recorded", r.m.PlansRecorded)
}
func (r *IntentShadowReportResolver) WouldBeBulkChanges() (int32, error) {
	return int32Of("would-be bulk changes", r.m.WouldBeBulkChanges)
}
func (r *IntentShadowReportResolver) WouldBeLines() (int32, error) {
	return int32Of("would-be lines", r.m.WouldBeLines)
}
func (r *IntentShadowReportResolver) Refusals() ([]*IntentShadowCodeCountResolver, error) {
	return codeCounts("refusals", r.m.Refusals)
}
func (r *IntentShadowReportResolver) OwnerStandingChanges() ([]*IntentShadowCodeCountResolver, error) {
	return codeCounts("owner-standing changes", r.m.OwnerStandingChanges)
}
func (r *IntentShadowReportResolver) StatusTimes() []*IntentShadowStatusTimeResolver {
	out := make([]*IntentShadowStatusTimeResolver, len(r.m.StatusTimes))
	for i := range r.m.StatusTimes {
		out[i] = &IntentShadowStatusTimeResolver{m: r.m.StatusTimes[i]}
	}
	return out
}
func (r *IntentShadowReportResolver) ShadowDwellSeconds() *float64 { return r.m.ShadowDwellSeconds }

func codeCounts(what string, in []model.CodeCount) ([]*IntentShadowCodeCountResolver, error) {
	out := make([]*IntentShadowCodeCountResolver, len(in))
	for i, c := range in {
		n, err := int32Of(what, c.Count)
		if err != nil {
			return nil, err
		}
		out[i] = &IntentShadowCodeCountResolver{code: c.Code, count: n}
	}
	return out, nil
}

// IntentShadowCodeCountResolver resolves IntentShadowCodeCount.
type IntentShadowCodeCountResolver struct {
	code  string
	count int32
}

func (r *IntentShadowCodeCountResolver) Code() string { return r.code }
func (r *IntentShadowCodeCountResolver) Count() int32 { return r.count }

// IntentShadowStatusTimeResolver resolves IntentShadowStatusTime.
type IntentShadowStatusTimeResolver struct{ m model.StatusTime }

// State is null for the time the intent had no status.
func (r *IntentShadowStatusTimeResolver) State() *string {
	if r.m.State == "" {
		return nil
	}
	s := string(r.m.State)
	return &s
}
func (r *IntentShadowStatusTimeResolver) Code() *string    { return optional(r.m.Code) }
func (r *IntentShadowStatusTimeResolver) Seconds() float64 { return r.m.Seconds }
