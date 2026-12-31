// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
)

func authorizeParquet(ctx context.Context) error {
	if err := auth.Authorize(ctx, auth.EventExport); err != nil {
		return err
	}
	c, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	if c.TokenType != auth.TokenTypeAccess || c.Subject == "" || tenant == "" || c.Tenant != tenant || auth.IsAgentOrigin(c) {
		return auth.ErrForbidden
	}
	return nil
}

type parquetExport struct {
	api *model.Api
	s   *model.ParquetStatus
}

func (r *SchemaResolver) ParquetExport(ctx context.Context) (*parquetExport, error) {
	if err := authorizeParquet(ctx); err != nil {
		return nil, err
	}
	api := r.GetApi(ctx)
	s, err := api.ParquetStatus(ctx)
	if err != nil {
		return nil, parquetError(err)
	}
	return &parquetExport{api, s}, nil
}

func (p *parquetExport) Available() bool { return p.api.ParquetExportEnabled }
func (p *parquetExport) State() string {
	if p.s.Export.Delivery == "" {
		return "NONE"
	}
	return p.s.Export.Delivery
}

func (p *parquetExport) Expected() (string, error) { return p.s.Expected.Encode() }
func (p *parquetExport) CoverageStart() *string {
	if p.s.Export.Token == "" {
		return nil
	}
	return stampPtr(&p.s.Export.CoverageStart)
}

func (p *parquetExport) Schedule() *string {
	if p.s.Job.ExportID == "" {
		return nil
	}
	return &p.s.Job.Schedule
}

func (p *parquetExport) NextCycle() *string {
	if p.s.Job.ExportID == "" {
		return nil
	}
	return stampPtr(&p.s.Job.NextCycle)
}

func (p *parquetExport) PendingReadings() float64     { return float64(p.s.Pending) }
func (p *parquetExport) PendingReadingsAtLeast() bool { return p.s.AtLeast }
func (p *parquetExport) LastPublishedAt() *string     { return stampPtr(p.s.Last.FinishedAt) }
func (p *parquetExport) RootKey() *string             { return p.s.Last.RootKey }
func (p *parquetExport) MissingReadings() float64     { return float64(p.s.Missing) }
func (p *parquetExport) HoldReason() *string          { return p.s.Hold }

func (p *parquetExport) RootSHA256() *string {
	if len(p.s.Last.RootSHA256) == 0 {
		return nil
	}
	sum := hex.EncodeToString(p.s.Last.RootSHA256)
	return &sum
}

type parquetTarget struct{ s *model.ParquetStatus }

func (p *parquetExport) Target() *parquetTarget {
	if p.s.Expected.Generation == 0 {
		return nil
	}
	return &parquetTarget{p.s}
}

func (d *parquetTarget) Endpoint() string           { return d.s.Target.Endpoint }
func (d *parquetTarget) Region() string             { return d.s.Target.Region }
func (d *parquetTarget) Bucket() string             { return d.s.Target.Bucket }
func (d *parquetTarget) Prefix() string             { return d.s.Prefix }
func (d *parquetTarget) CredentialConfigured() bool { return d.s.Ready }
func (d *parquetTarget) Tested() bool               { return d.s.Tested }

type parquetArgs struct {
	First int32
	After *string
}

func (a parquetArgs) page(ctx context.Context) (rdb.KeysetPage, error) {
	if a.First < 1 || a.First > 50 || (a.After != nil && *a.After == "") {
		return rdb.KeysetPage{}, integrity.NewRefusal(integrity.ClassInvalid, "expected first from 1 to 50 and a nonempty continuation")
	}
	if !gqlcore.TakeRequestBudget(ctx, "Parquet history", 500, int(a.First)) {
		return rdb.KeysetPage{}, errors.New("Parquet history exceeds 500 requested rows")
	}
	page := rdb.KeysetPage{PageSize: a.First}
	if a.After != nil {
		page.After = *a.After
	}
	return page, nil
}

type parquetRuns struct {
	nodes  []*parquetRun
	cursor *string
}

func (p *parquetExport) Runs(ctx context.Context, args parquetArgs) (*parquetRuns, error) {
	page, err := args.page(ctx)
	if err != nil {
		return nil, err
	}
	rows, cursor, err := p.api.ParquetRuns(ctx, p.s.Export, page)
	if err != nil {
		return nil, parquetError(err)
	}
	out := &parquetRuns{cursor: cursor}
	for i := range rows {
		out.nodes = append(out.nodes, &parquetRun{p, &rows[i]})
	}
	return out, nil
}

func (p *parquetRuns) Nodes() []*parquetRun { return p.nodes }
func (p *parquetRuns) NextCursor() *string  { return p.cursor }

type parquetRun struct {
	parent *parquetExport
	r      *model.ParquetHistory
}

func (n *parquetRun) Cycle() string       { return stamp(n.r.Cycle) }
func (n *parquetRun) State() string       { return n.r.State }
func (n *parquetRun) Readings() float64   { return float64(n.r.NewRows + n.r.AlreadyPublished) }
func (n *parquetRun) Missing() float64    { return float64(n.r.Missing) }
func (n *parquetRun) FinishedAt() *string { return stampPtr(n.r.FinishedAt) }

func (n *parquetRun) Published() float64 {
	if n.r.State == model.ParquetRunPublished {
		return float64(n.r.NewRows)
	}
	return 0
}

func (n *parquetRun) RootKey() *string {
	if n.r.State == model.ParquetRunPublished {
		return n.parent.s.Export.ManifestKey(n.r.DestinationID, n.r.RootKey)
	}
	return nil
}

type parquetGaps struct {
	nodes  []*parquetGap
	cursor *string
}

func (n *parquetRun) Gaps(ctx context.Context, args parquetArgs) (*parquetGaps, error) {
	page, err := args.page(ctx)
	if err != nil {
		return nil, err
	}
	rows, cursor, err := n.parent.api.ParquetGaps(ctx, n.parent.s.Export, n.r.RunID, page)
	if err != nil {
		return nil, parquetError(err)
	}
	out := &parquetGaps{cursor: cursor}
	for i := range rows {
		out.nodes = append(out.nodes, &parquetGap{&rows[i]})
	}
	return out, nil
}

func (p *parquetGaps) Nodes() []*parquetGap { return p.nodes }
func (p *parquetGaps) NextCursor() *string  { return p.cursor }

type parquetGap struct{ g *model.ParquetGap }

func (n *parquetGap) Earliest() string  { return stamp(n.g.Earliest) }
func (n *parquetGap) Latest() string    { return stamp(n.g.Latest) }
func (n *parquetGap) Expected() float64 { return float64(n.g.Expected) }
func (n *parquetGap) Missing() float64  { return float64(n.g.Missing) }
