// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type outcomeTarget struct{ row model.OutcomeOffer }

func (r *outcomeTarget) Token() string        { return r.row.Token }
func (r *outcomeTarget) Version() int32       { return r.row.Version }
func (r *outcomeTarget) ReviewDigest() string { return r.row.ReviewDigest }

type outcomeExecution struct {
	outcomeTarget
	m model.OutcomeExecution
}

func (r *outcomeExecution) TermsDigest() string     { return r.m.TermsDigest }
func (r *outcomeExecution) Spec() string            { return r.m.Spec }
func (r *outcomeExecution) State() string           { return r.m.State }
func (r *outcomeExecution) StartedBy() *string      { return r.m.StartedBy }
func (r *outcomeExecution) StartedAt() *string      { return optionalTime(r.m.StartedAt) }
func (r *outcomeExecution) ConfirmedUntil() *string { return optionalTime(r.m.LeaseUntil) }
func (r *outcomeExecution) StoppedAt() *string      { return optionalTime(r.m.ClosedAt) }
func (r *outcomeExecution) StopCode() *string       { return r.m.StopCode }
func (r *outcomeExecution) LastBulkChange() *string { return r.m.LastBulkChange }
func (r *outcomeExecution) PendingDelivery() bool   { return r.m.PendingDelivery }
func (r *outcomeExecution) DeliveryStatus() *string { return r.m.DeliveryStatus }
func (r *outcomeExecution) ExpiresAt() string {
	return r.m.ExpiresAt.UTC().Format(time.RFC3339Nano)
}

type outcomePage[T any] struct {
	rows []*T
	next *string
}

func (p *outcomePage[T]) Rows() []*T          { return p.rows }
func (p *outcomePage[T]) NextCursor() *string { return p.next }

func outcomeWindow(after *string, first int32) rdb.KeysetPage {
	page := rdb.KeysetPage{PageSize: min(first, 100)}
	if after != nil {
		page.After = *after
	}
	return page
}

func (r *SchemaResolver) OutcomeExecutions(ctx context.Context, args struct {
	Token, ReviewDigest, After *string
	First                      int32
}) (*outcomePage[outcomeExecution], error) {
	if _, err := fleetCaller(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	rows, next, err := r.GetApi(ctx).OutcomeExecutions(ctx, args.Token, args.ReviewDigest, outcomeWindow(args.After, args.First))
	page := &outcomePage[outcomeExecution]{next: next}
	for _, row := range rows {
		page.rows = append(page.rows, &outcomeExecution{outcomeTarget{row.OutcomeOffer}, row})
	}
	return page, err
}

func (r *SchemaResolver) OutcomeStopTargets(ctx context.Context, args struct {
	After *string
	First int32
}) (*outcomePage[outcomeTarget], error) {
	if _, err := fleetCaller(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	rows, next, err := r.GetApi(ctx).OutcomeStopTargets(ctx, outcomeWindow(args.After, args.First))
	page := &outcomePage[outcomeTarget]{next: next}
	for _, row := range rows {
		page.rows = append(page.rows, &outcomeTarget{row})
	}
	return page, err
}
