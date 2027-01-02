// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Pattern: bound HTTP responses from a tenant AWS destination
// Use: Guard.AWSClient
// Replaces: ad hoc proxy, redirect, compression and response size controls
// Example: backend/core/egress/awscfg/aws.go supplies the guarded HTTP client to the SDK
// Not for: callers needing transparent redirects or decompression
package egress

import (
	"errors"
	"io"
	"net/http"
)

var ErrAWSBodyCap = errors.New("egress: AWS response body exceeds the limit")

// AWSClient dials through the guard without a proxy, gzip inflation or
// forwarding signed redirects. Close idle connections on the transport when done.
func (g *Guard) AWSClient(maxBytes int64) (*http.Client, *http.Transport) {
	tr := g.Transport()
	tr.DisableCompression = true
	return &http.Client{
		Transport:     bodyCap{next: tr, limit: maxBytes},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, tr
}

// bodyCap limits every response body to the caller's byte budget, erroring past it.
type bodyCap struct {
	next  http.RoundTripper
	limit int64
}

func (b bodyCap) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := b.next.RoundTrip(r)
	if err != nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = &cappedBody{rc: resp.Body, left: b.limit}
	return resp, nil
}

type cappedBody struct {
	rc   io.ReadCloser
	left int64
}

func (c *cappedBody) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// One more byte decides it: exactly the cap is allowed, past it is not.
		var one [1]byte
		n, err := c.rc.Read(one[:])
		if n > 0 {
			return 0, ErrAWSBodyCap
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.rc.Read(p)
	c.left -= int64(n)
	return n, err
}

func (c *cappedBody) Close() error { return c.rc.Close() }
