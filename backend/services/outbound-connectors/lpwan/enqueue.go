// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/handoff"

	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
)

type enqueuePreparer interface {
	prepareEnqueue(context.Context, connectorspec.LoRaWANDownlinkTarget, string, Params, time.Time) (preparedEnqueue, error)
}

// preparedEnqueue fixes the request and any correlation ID before BeginSend.
type preparedEnqueue struct {
	request  *http.Request
	client   *http.Client
	queueID  string
	classify func(status int, body []byte, readErr error, queueID string) (string, error)
}

func (p *preparedEnqueue) prepareOneShot() (handoff.Digest, error) {
	transport, ok := p.client.Transport.(*http.Transport)
	if !ok {
		return handoff.Digest{}, errors.New("lpwan: guarded enqueue requires an HTTP transport")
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
	client := *p.client
	client.Transport = oneShot
	p.client = &client

	// Hash the prepared application request, including the absolute URL and
	// rendered body. The transport may add framing headers.
	request := p.request.Clone(p.request.Context())
	if request.GetBody != nil {
		body, err := request.GetBody()
		if err != nil {
			return handoff.Digest{}, err
		}
		request.Body = body
	}
	p.request.GetBody = nil
	hash := sha256.New()
	if err := request.WriteProxy(hash); err != nil {
		return handoff.Digest{}, err
	}
	return handoff.Digest(hash.Sum(nil)), nil
}

func (p preparedEnqueue) send(ctx context.Context, guarded bool) (string, error) {
	var mayHaveWritten atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteHeaders: func() { mayHaveWritten.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { mayHaveWritten.Store(true) },
	}
	if guarded {
		// A partial header write can fail before WroteHeaders fires.
		trace.GotConn = func(httptrace.GotConnInfo) { mayHaveWritten.Store(true) }
	}
	resp, err := p.client.Do(p.request.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		return "", classifyTransport(err, mayHaveWritten.Load())
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr == nil && len(data) > maxResponseBytes {
		readErr = errors.New("response too large")
	}
	return p.classify(resp.StatusCode, data, readErr, p.queueID)
}
