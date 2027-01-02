// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-notification-management/model"
)

// Board reports (Preview). Saving needs report:write. Everything else is asked with dashboard:read,
// and the model decides whose reports the caller sees and may change: their own, or any with both
// member:write and report:write.

// authorizeReport is auth.Authorize with the reason a member limited to a customer or group is
// refused: this area has no rule for what such a member may see, so they neither own nor receive a
// report.
func authorizeReport(ctx context.Context, required auth.Authority) error {
	err := auth.Authorize(ctx, required)
	if errors.Is(err, auth.ErrScopeUnsupported) {
		return fmt.Errorf("%w: board reports are only for members who can see the whole tenant", err)
	}
	return err
}

// BoardReport reads one report.
func (r *SchemaResolver) BoardReport(ctx context.Context, args struct{ Token string }) (*BoardReportResolver, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return nil, err
	}
	return r.boardReport(ctx)(r.GetApi(ctx).BoardReport(ctx, args.Token))
}

// BoardReports pages the reports the caller may see.
func (r *SchemaResolver) BoardReports(ctx context.Context, args struct {
	Criteria model.BoardReportSearchCriteria
}) (*BoardReportSearchResultsResolver, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).SearchBoardReports(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &BoardReportSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// BoardReportRuns pages what became of one report's firings.
func (r *SchemaResolver) BoardReportRuns(ctx context.Context, args struct {
	Criteria model.BoardReportRunSearchCriteria
}) (*BoardReportRunSearchResultsResolver, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).BoardReportRuns(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &BoardReportRunSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// SaveBoardReport creates a report or replaces its definition.
func (r *SchemaResolver) SaveBoardReport(ctx context.Context, args struct {
	Request model.BoardReportSaveRequest
}) (*BoardReportResolver, error) {
	if err := authorizeReport(ctx, auth.ReportWrite); err != nil {
		return nil, err
	}
	return r.boardReport(ctx)(r.GetApi(ctx).SaveBoardReport(ctx, &args.Request))
}

// PauseBoardReport stops a report for everybody.
func (r *SchemaResolver) PauseBoardReport(ctx context.Context, args struct{ Token string }) (*BoardReportResolver, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return nil, err
	}
	return r.boardReport(ctx)(r.GetApi(ctx).PauseBoardReport(ctx, args.Token))
}

// DeleteBoardReport removes a report.
func (r *SchemaResolver) DeleteBoardReport(ctx context.Context, args struct{ Token string }) (bool, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return false, err
	}
	return r.GetApi(ctx).DeleteBoardReport(ctx, args.Token)
}

// SetBoardReportDelivery stops or resumes a report for the caller alone.
func (r *SchemaResolver) SetBoardReportDelivery(ctx context.Context, args struct {
	Token   string
	Receive bool
}) (*BoardReportResolver, error) {
	if err := authorizeReport(ctx, auth.DashboardRead); err != nil {
		return nil, err
	}
	return r.boardReport(ctx)(r.GetApi(ctx).SetBoardReportDelivery(ctx, args.Token, args.Receive))
}

// TestBoardReport sends the report now, to its owner alone.
func (r *SchemaResolver) TestBoardReport(ctx context.Context, args struct{ Token string }) (*BoardReportTestResolver, error) {
	if err := authorizeReport(ctx, auth.ReportWrite); err != nil {
		return nil, err
	}
	done, err := r.GetApi(ctx).TestBoardReport(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	return &BoardReportTestResolver{M: *done}, nil
}

// BoardReportTestResolver resolves what a test did.
type BoardReportTestResolver struct{ M model.BoardReportTest }

func (r *BoardReportTestResolver) SentTo() string { return r.M.SentTo }

func (r *BoardReportTestResolver) Withheld() *[]string {
	if r.M.Withheld == nil {
		return nil
	}
	return &r.M.Withheld
}

func (r *SchemaResolver) boardReport(ctx context.Context) func(*model.BoardReport, error) (*BoardReportResolver, error) {
	return func(m *model.BoardReport, err error) (*BoardReportResolver, error) {
		if err != nil || m == nil {
			return nil, err
		}
		return &BoardReportResolver{M: *m, manages: model.ManagesBoardReport(ctx, m), enabled: r.GetApi(ctx).BoardReportsEnabled(ctx)}, nil
	}
}

// BoardReportResolver resolves a report. The permission record behind it is never served.
type BoardReportResolver struct {
	M       model.BoardReport
	manages bool
	enabled bool // for the tenant
}

func (r *BoardReportResolver) Token() string          { return r.M.Token }
func (r *BoardReportResolver) Name() string           { return r.M.Name }
func (r *BoardReportResolver) CreatedAt() *string     { return util.FormatTime(r.M.CreatedAt) }
func (r *BoardReportResolver) UpdatedAt() *string     { return util.FormatTime(r.M.UpdatedAt) }
func (r *BoardReportResolver) DashboardToken() string { return r.M.DashboardToken }
func (r *BoardReportResolver) Owner() string          { return r.M.Owner }
func (r *BoardReportResolver) PermissionExpiresAt() string {
	return *util.FormatTime(r.M.PermissionExpiresAt)
}
func (r *BoardReportResolver) Cron() string         { return r.M.Cron }
func (r *BoardReportResolver) TimeZone() string     { return r.M.TimeZone }
func (r *BoardReportResolver) WindowDays() int32    { return int32(r.M.WindowDays) }
func (r *BoardReportResolver) AttachCSV() bool      { return r.M.AttachCSV() }
func (r *BoardReportResolver) PauseReason() *string { return r.M.PauseReason }
func (r *BoardReportResolver) CanManage() bool      { return r.manages }

// ChannelToken is for those who may change the report; a recipient does not learn it.
func (r *BoardReportResolver) ChannelToken() *string {
	if !r.manages || r.M.Channel == nil {
		return nil
	}
	return &r.M.Channel.Token
}

// NextSendAt is null while the report is paused, and in a tenant reports are switched off for.
func (r *BoardReportResolver) NextSendAt() *string {
	next := model.NextBoardReport(&r.M)
	if next == nil || !r.enabled {
		return nil
	}
	return util.FormatTime(*next)
}

func (r *BoardReportResolver) PausedAt() *string {
	if r.M.PausedAt == nil {
		return nil
	}
	return util.FormatTime(*r.M.PausedAt)
}

func (r *BoardReportResolver) Recipients() []*BoardReportRecipientResolver {
	out := make([]*BoardReportRecipientResolver, 0, len(r.M.Recipients))
	for _, recipient := range r.M.Recipients {
		out = append(out, &BoardReportRecipientResolver{M: recipient})
	}
	return out
}

// BoardReportRecipientResolver resolves one person a report is sent to.
type BoardReportRecipientResolver struct{ M model.BoardReportRecipient }

func (r *BoardReportRecipientResolver) Email() string { return r.M.Email }
func (r *BoardReportRecipientResolver) Stopped() bool { return r.M.StoppedAt != nil }

// BoardReportSearchResultsResolver resolves a page of reports.
type BoardReportSearchResultsResolver struct {
	M model.BoardReportSearchResults
	S *SchemaResolver
	C context.Context
}

func (r *BoardReportSearchResultsResolver) Results() []*BoardReportResolver {
	out := make([]*BoardReportResolver, 0, len(r.M.Results))
	enabled := r.S.GetApi(r.C).BoardReportsEnabled(r.C)
	for i := range r.M.Results {
		m := &r.M.Results[i]
		out = append(out, &BoardReportResolver{M: *m, manages: model.ManagesBoardReport(r.C, m), enabled: enabled})
	}
	return out
}

// Enabled reports whether reports can be saved and are sent in the caller's tenant.
func (r *BoardReportSearchResultsResolver) Enabled() bool {
	return r.S.GetApi(r.C).BoardReportsEnabled(r.C)
}

func (r *BoardReportSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

// BoardReportRunSearchResultsResolver resolves a page of runs.
type BoardReportRunSearchResultsResolver struct {
	M model.BoardReportRunSearchResults
	S *SchemaResolver
	C context.Context
}

func (r *BoardReportRunSearchResultsResolver) Results() []*BoardReportRunResolver {
	out := make([]*BoardReportRunResolver, 0, len(r.M.Results))
	for _, run := range r.M.Results {
		out = append(out, &BoardReportRunResolver{M: run})
	}
	return out
}

func (r *BoardReportRunSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

// BoardReportRunResolver resolves one firing of a report.
type BoardReportRunResolver struct{ M model.BoardReportRun }

func (r *BoardReportRunResolver) ScheduledFor() string   { return *util.FormatTime(r.M.ScheduledFor) }
func (r *BoardReportRunResolver) Status() string         { return r.M.Status }
func (r *BoardReportRunResolver) Reason() *string        { return r.M.Reason }
func (r *BoardReportRunResolver) Attempts() int32        { return int32(r.M.Attempts) }
func (r *BoardReportRunResolver) NextAttemptAt() *string { return optionalTime(r.M.NextAttemptAt) }
func (r *BoardReportRunResolver) FinishedAt() *string    { return optionalTime(r.M.FinishedAt) }

func (r *BoardReportRunResolver) Deliveries() []*BoardReportDeliveryResolver {
	out := make([]*BoardReportDeliveryResolver, 0, len(r.M.Deliveries))
	for _, mail := range r.M.Deliveries {
		out = append(out, &BoardReportDeliveryResolver{M: mail})
	}
	return out
}

// BoardReportDeliveryResolver resolves one person's mail of a run.
type BoardReportDeliveryResolver struct{ M model.BoardReportDelivery }

func (r *BoardReportDeliveryResolver) Email() string        { return r.M.Email }
func (r *BoardReportDeliveryResolver) Status() string       { return r.M.Status }
func (r *BoardReportDeliveryResolver) Reason() *string      { return r.M.Reason }
func (r *BoardReportDeliveryResolver) AttemptedAt() *string { return optionalTime(r.M.AttemptedAt) }

func optionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return util.FormatTime(*t)
}
