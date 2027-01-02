// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-update-management/model"
)

type findingsResolver struct{ *model.Findings }
type findingResolver struct{ model.Finding }

func (r *SchemaResolver) ArtifactFindings(ctx context.Context, args struct {
	Token    string
	Page     *int32
	Snapshot *string
}) (*findingsResolver, error) {
	if err := auth.Authorize(ctx, auth.ArtifactRead); err != nil {
		return nil, err
	}
	api, err := r.GetApi(ctx)
	if err != nil {
		return nil, err
	}
	var page int32
	var snapshot string
	if args.Page != nil {
		page = *args.Page
	}
	if args.Snapshot != nil {
		snapshot = *args.Snapshot
	}
	result, err := api.ArtifactFindings(ctx, args.Token, page, snapshot)
	if err == auth.ErrForbidden {
		return nil, &model.RefusalError{Code: "SBOM_DISABLED", Msg: "Parts list preview is disabled."}
	}
	if err != nil || result == nil {
		return nil, err
	}
	return &findingsResolver{result}, nil
}

func (r *findingsResolver) Status() string    { return r.Findings.Status }
func (r *findingsResolver) Snapshot() string  { return r.Findings.Snapshot }
func (r *findingsResolver) Revision() string  { return r.Current.Revision }
func (r *findingsResolver) History() []string { return r.Findings.History }
func (r *findingsResolver) MoreHistory() bool { return r.Findings.MoreHistory }
func (r *findingsResolver) Components() int32 { return int32(r.Current.ComponentCount) }
func (r *findingsResolver) Unidentified() int32 {
	return int32(r.Current.ComponentCount - r.Current.IdentifiedCount)
}
func (r *findingsResolver) Source() string { return r.Findings.Source }
func (r *findingsResolver) FeedTime() *string {
	if r.Findings.FeedTime == nil {
		return nil
	}
	return gqlcore.FormatTime(*r.Findings.FeedTime)
}
func (r *findingsResolver) LastRejection() string { return r.Findings.LastRejection }
func (r *findingsResolver) Exact() int32          { return r.Findings.Exact }
func (r *findingsResolver) Possible() int32       { return r.Findings.Possible }
func (r *findingsResolver) Items() []findingResolver {
	rows := make([]findingResolver, len(r.Findings.Items))
	for i, f := range r.Findings.Items {
		rows[i] = findingResolver{f}
	}
	return rows
}

func (r findingResolver) Advisory() string { return r.Finding.Advisory }
func (r findingResolver) Package() string  { return r.Finding.Package }
func (r findingResolver) Affected() string { return r.Finding.Affected }
func (r findingResolver) Severity() string { return r.Finding.Severity }
func (r findingResolver) Fix() *string     { return r.Finding.Fix }
func (r findingResolver) Match() string    { return r.Finding.Match }
