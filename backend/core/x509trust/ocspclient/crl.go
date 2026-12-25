// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ocspclient

import (
	"context"
	"io"
	"net/http"
)

// ReasonTooLarge is a revocation list over the caller's size bound.
const ReasonTooLarge Reason = "too_large"

// CRLFetcher downloads revocation lists. It establishes nothing about what it returns: the caller
// verifies the list as if a person had uploaded it. Safe for concurrent use.
type CRLFetcher struct {
	doer  HTTPDoer
	slots chan struct{}
}

// NewCRLFetcher builds a fetcher over a guarded client (NewHTTPClient). At most concurrent lists
// are in memory at once.
func NewCRLFetcher(doer HTTPDoer, concurrent int) *CRLFetcher {
	return &CRLFetcher{doer: doer, slots: make(chan struct{}, max(concurrent, 1))}
}

// FetchCRL GETs one list of at most maxBytes, or says why there is none. The reason is a code:
// nothing the server sent, and no address, is in it, so a tenant cannot read a host's answer
// through it. The deadline is the context's.
func (f *CRLFetcher) FetchCRL(ctx context.Context, target string, maxBytes int) ([]byte, Reason) {
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return nil, ReasonTimeout
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, ReasonUnreachable
	}
	req.Header.Set("Accept", "application/pkix-crl, application/x-pem-file, */*;q=0.5")
	resp, err := f.doer.Do(req)
	if err != nil {
		return nil, classify(ctx, err)
	}
	defer resp.Body.Close()
	// A redirect is not followed (NewHTTPClient), so it ends here too.
	if resp.StatusCode != http.StatusOK {
		return nil, ReasonBadResponse
	}
	// Counted after any decompression, so a small compressed answer cannot expand past the bound.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	switch {
	case err != nil:
		return nil, classify(ctx, err)
	case len(raw) > maxBytes:
		return nil, ReasonTooLarge
	case len(raw) == 0:
		return nil, ReasonBadResponse
	}
	return raw, ReasonNone
}
