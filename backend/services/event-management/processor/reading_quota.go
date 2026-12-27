// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
)

// NewReadingQuotaServer builds a dedicated listener for the quota authority.
// Its issuer pool and versioned ceiling source come from deployment wiring.
func NewReadingQuotaServer(addr, instance string, tlsConfig *tls.Config,
	api *model.Api, ceiling ReplayCeilingSource, inactive func(string) bool,
) (*http.Server, error) {
	if addr == "" || instance == "" || tlsConfig == nil || api == nil || ceiling == nil || inactive == nil {
		return nil, errors.New("reading quota requires its own listener, ledger and tenant authorities")
	}
	// Each control request authenticates against the trust mounted for its
	// handshake, even when the publisher's process and transport stay alive.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	server := &http.Server{
		Addr: addr, TLSConfig: tlsConfig, Protocols: protocols,
		Handler:           readingquota.Handler(instance, quotaAuthority{api: api, ceiling: ceiling, inactive: inactive}, 16),
		ReadHeaderTimeout: time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 3 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 4096,
	}
	server.SetKeepAlivesEnabled(false)
	return server, nil
}

type quotaAuthority struct {
	api      *model.Api
	ceiling  ReplayCeilingSource
	inactive func(string) bool
}

func (a quotaAuthority) Register(ctx context.Context, source readingquota.Source) error {
	if a.inactive == nil || a.inactive(source.Tenant) {
		return readingquota.ErrPermission
	}
	return controlQuotaError(a.api.RegisterReplayQuotaSource(core.WithTenant(ctx, source.Tenant), source))
}

func (a quotaAuthority) currentCeiling(ctx context.Context, source readingquota.Source) (model.ReplayQuotaCeiling, error) {
	if a.inactive == nil || a.inactive(source.Tenant) {
		return model.ReplayQuotaCeiling{}, readingquota.ErrPermission
	}
	if a.ceiling == nil {
		return model.ReplayQuotaCeiling{}, readingquota.ErrUnavailable
	}
	resolve := func(ctx context.Context) model.ReplayQuotaCeiling { return a.ceiling(ctx, source.Tenant) }
	current := resolve(ctx)
	if current.Version <= 0 {
		return model.ReplayQuotaCeiling{}, readingquota.ErrUnavailable
	}
	return current.WithAuthority(resolve), nil
}

func (a quotaAuthority) Issue(ctx context.Context, source readingquota.Source, req readingquota.Issue) (readingquota.Grant, error) {
	ctx = core.WithTenant(ctx, source.Tenant)
	ceiling, err := a.currentCeiling(ctx, source)
	if err != nil {
		return readingquota.Grant{}, err
	}
	reservation, err := a.api.IssueReplayQuota(ctx, ceiling, model.ReplayQuotaIssue{
		RequestID: req.RequestID, Tokens: req.Tokens, MinTokens: req.MinTokens,
		Holder: source.ReservationHolder(), Scope: source.Scope, Registered: true,
	})
	if err != nil {
		return readingquota.Grant{}, controlQuotaError(err)
	}
	return readingquota.Grant{ID: reservation.ID, RequestID: reservation.RequestID, Generation: uint64(reservation.Generation),
		Tokens: reservation.Tokens, Burst: reservation.Burst, Open: reservation.State == model.ReplayQuotaOpen}, nil
}

func (a quotaAuthority) Close(ctx context.Context, source readingquota.Source, req readingquota.Close) error {
	ctx = core.WithTenant(ctx, source.Tenant)
	return controlQuotaError(a.api.CloseSourceReplayQuota(ctx, source, req))
}

func (a quotaAuthority) Probe(ctx context.Context, source readingquota.Source) (readingquota.Policy, error) {
	ctx = core.WithTenant(ctx, source.Tenant)
	ceiling, err := a.currentCeiling(ctx, source)
	if err != nil {
		return readingquota.Policy{}, err
	}
	policy, err := a.api.ProbeReplayQuotaSource(ctx, source, ceiling)
	return policy, controlQuotaError(err)
}

func controlQuotaError(err error) error {
	switch {
	case errors.Is(err, model.ErrReplayQuotaGeneration):
		return readingquota.ErrStale
	case errors.Is(err, model.ErrReplayQuotaExhausted):
		return readingquota.ErrExhausted
	case errors.Is(err, model.ErrReplayQuotaOversize):
		return readingquota.ErrOversize
	case errors.Is(err, model.ErrReplayQuotaNotOwner), errors.Is(err, model.ErrReplayQuotaNotFound),
		errors.Is(err, model.ErrReplayQuotaHolderFenced), errors.Is(err, model.ErrReplayQuotaRequestConflict):
		return readingquota.ErrPermission
	default:
		return err
	}
}

// ReplayCeilingSource reads the tenant's current reading ceiling directly from the
// tier authority. A zero ceiling leaves admission closed while the authority is unavailable.
type ReplayCeilingSource func(ctx context.Context, tenant string) model.ReplayQuotaCeiling
