// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package httpsink

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
)

// OneShotClient clones a client with an already guarded transport for one
// attempt. It disables redirects and clears req.GetBody to prevent replay.
func OneShotClient(client *http.Client, req *http.Request) (*http.Client, error) {
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport == nil {
		return nil, errors.New("httpsink: one request requires an HTTP transport")
	}
	// A fresh HTTP/1 connection cannot replay on a stale pooled connection or
	// resubmit a stream. Cloning preserves the egress-guarded dialer.
	oneShot := transport.Clone()
	oneShot.DisableKeepAlives = true
	oneShot.Protocols = new(http.Protocols)
	oneShot.Protocols.SetHTTP1(true)
	// Clone also copies the shared transport's HTTP/2 negotiation. Offering h2
	// and then speaking HTTP/1 fails every send to a server that accepts it.
	oneShot.TLSNextProto = nil
	if oneShot.TLSClientConfig == nil {
		oneShot.TLSClientConfig = &tls.Config{}
	}
	oneShot.TLSClientConfig.NextProtos = []string{"http/1.1"}
	clone := *client
	clone.Transport = oneShot
	clone.CheckRedirect = noRedirect
	req.GetBody = nil
	return &clone, nil
}

const maxReplyBytes = 64 << 10

type ExchangeOptions struct {
	MaxBytes    int64 // Zero selects 64 KiB. A positive value can lower the limit.
	RequireJSON bool  // Require application/json and one complete JSON value.
}

// Reply distinguishes no request bytes possible (MayHaveSent false), an
// uncertain send (MayHaveSent true and StatusCode zero), and an HTTP answer
// (StatusCode set, even on a body error). The caller interprets the status.
type Reply struct {
	MayHaveSent bool
	StatusCode  int
	RetryAfter  string
	Body        []byte
}

// Exchange makes one HTTPS attempt through guard (nil uses the default guard).
// The earlier of ctx's deadline and ten seconds covers the entire exchange.
// All HTTP statuses are answers. Only a complete, accepted body is returned.
// Treat the body and RetryAfter as untrusted, potentially sensitive data.
func Exchange(ctx context.Context, guard *egress.Guard, req Request, opts ExchangeOptions) (Reply, error) {
	if guard == nil {
		guard = egress.NewGuard(nil)
	}
	return exchange(ctx, guard.Transport(), req, opts)
}

func exchange(ctx context.Context, transport *http.Transport, req Request, opts ExchangeOptions) (Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	limit := opts.MaxBytes
	if limit == 0 {
		limit = maxReplyBytes
	}
	if limit < 0 || limit > maxReplyBytes {
		return Reply{}, errors.New("httpsink: invalid reply limit")
	}
	// A partial header write can fail before WroteHeaders. On a fresh
	// connection GotConn precedes the first possible request byte.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	r, err := buildRequest(ctx, req)
	if err != nil || r.URL.Scheme != "https" {
		return Reply{}, errors.New("httpsink: invalid HTTPS request")
	}
	client, err := OneShotClient(&http.Client{Transport: transport}, r)
	if err != nil {
		return Reply{}, err
	}
	resp, err := client.Do(r)
	if err != nil {
		reply := Reply{MayHaveSent: connected.Load()}
		if errors.Is(err, egress.ErrBlocked) {
			return reply, egress.ErrBlocked
		}
		if ctx.Err() != nil {
			return reply, ctx.Err()
		}
		return reply, errors.New("httpsink: transport failed")
	}
	defer resp.Body.Close()
	reply := Reply{MayHaveSent: true, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return reply, ctx.Err()
	}
	if err != nil {
		return reply, errors.New("httpsink: incomplete reply")
	}
	if int64(len(body)) > limit {
		return reply, errors.New("httpsink: reply too large")
	}
	if opts.RequireJSON {
		media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(resp.Header.Values("Content-Type")) != 1 || !json.Valid(body) {
			return reply, errors.New("httpsink: expected a JSON reply")
		}
	}
	reply.Body = body
	return reply, nil
}
