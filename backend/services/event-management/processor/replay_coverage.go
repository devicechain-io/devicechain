// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"

	"github.com/devicechain-io/dc-event-management/model"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
)

// NewReplayCoverageServer serves the coverage ledger to the route owners over the dedicated
// listener in core/replaycoverage. deleted reports a tenant that has been deleted.
func NewReplayCoverageServer(addr, instance string, tlsConfig *tls.Config, api *model.Api, deleted func(string) bool) (*http.Server, error) {
	if api == nil {
		return nil, errors.New("replay coverage requires the ledger")
	}
	return rc.NewServer(addr, instance, tlsConfig, coverageLedger{api: api}, deleted)
}

// coverageLedger adapts the model's ledger to the transport. The owner it is given is always the
// authenticated caller (rc.Handler); a malformed request the model refuses is reported as one, so
// the owner sees a refusal rather than an outage.
type coverageLedger struct{ api *model.Api }

func coverageError(err error) error {
	if errors.Is(err, model.ErrReplayCoverageInvalid) && !errors.Is(err, rc.ErrInvalidRoute) {
		return fmt.Errorf("%w: %w", rc.ErrInvalidRoute, err)
	}
	return err
}

func (l coverageLedger) InvalidateRoute(ctx context.Context, route rc.Route) (int64, error) {
	revision, err := l.api.InvalidateReplayCoverageRoute(ctx, route)
	return revision, coverageError(err)
}

func (l coverageLedger) RetireRoute(ctx context.Context, owner rc.Owner, key string) (int64, error) {
	revision, err := l.api.RetireReplayCoverageRoute(ctx, owner, key)
	return revision, coverageError(err)
}

func (l coverageLedger) InvalidateStream(ctx context.Context, owner rc.Owner, stream string) (int64, error) {
	revision, err := l.api.InvalidateReplayCoverageStream(ctx, owner, stream)
	return revision, coverageError(err)
}

func (l coverageLedger) Census(ctx context.Context, owner rc.Owner, replica rc.Replica, routes []rc.Route) (int64, error) {
	revision, err := l.api.CensusReplayCoverage(ctx, owner, replica, routes)
	return revision, coverageError(err)
}

func (l coverageLedger) Depart(ctx context.Context, owner rc.Owner, replica rc.Replica) (int64, error) {
	revision, err := l.api.DepartReplayCoverage(ctx, owner, replica)
	return revision, coverageError(err)
}
