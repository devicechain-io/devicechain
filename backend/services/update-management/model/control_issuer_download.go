// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"
)

// IssuerDownloadWindow caps a fenced download from before admission through
// the last response write. Devices can resume a larger transfer by range.
const IssuerDownloadWindow = 2 * time.Minute

// rand.Text produces only base32 characters. The prefix distinguishes bounded
// HTTP work in the existing ticket table from external effects of unknown duration.
const downloadWorkPrefix = "download:"

// DownloadAdmission binds a verified request to its initial tenant incarnation.
type DownloadAdmission struct {
	store issuerStore
	boot  issuerBoot
	scope issuerScope
}

// PrepareDownload returns nil on ordinary installs, before any database work.
func (api *Api) PrepareDownload(ctx context.Context) (*DownloadAdmission, error) {
	s := api.issuers()
	if !s.enabled {
		return nil, nil
	}
	scope, err := s.capture(ctx)
	if err != nil {
		return nil, err
	}
	return &DownloadAdmission{s, api.issuerBoot, scope}, nil
}

// Begin commits the ticket before the handler can write successful headers.
// The returned function must run after the last write, including on cancellation.
func (a *DownloadAdmission) Begin(ctx context.Context) (func(), error) {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > IssuerDownloadWindow {
		return nil, errUpdateDeferred
	}
	work, err := a.store.beginWork(ctx, a.boot, a.scope, downloadWorkPrefix)
	if err != nil {
		return nil, err
	}
	return func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		a.store.settle(cleanup, work)
	}, nil
}
