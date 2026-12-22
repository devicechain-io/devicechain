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

	"github.com/devicechain-io/dc-microservice/cmddownlink"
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

func (p *preparedEnqueue) restrictToOneRequest() error {
	transport, ok := p.client.Transport.(*http.Transport)
	if !ok || transport == nil {
		return errors.New("lpwan: guarded enqueue requires an HTTP transport")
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
	p.request.GetBody = nil
	return nil
}

func (p *preparedEnqueue) prepareOneShot() (handoff.Digest, error) {
	request := p.request.Clone(p.request.Context())
	if err := p.restrictToOneRequest(); err != nil {
		return handoff.Digest{}, err
	}

	// Hash the prepared application request, including the absolute URL and
	// rendered body. The transport may add framing headers.
	if request.GetBody != nil {
		body, err := request.GetBody()
		if err != nil {
			return handoff.Digest{}, err
		}
		request.Body = body
	}
	hash := sha256.New()
	if err := request.WriteProxy(hash); err != nil {
		return handoff.Digest{}, err
	}
	return handoff.Digest(hash.Sum(nil)), nil
}

// errStartExpired cancels a guarded request whose start deadline passed before
// it had a connection to write on.
var errStartExpired = errors.New("lpwan: the send's start deadline passed before the request started")

// send issues the request. A guarded send passes the start deadline of its
// right (zero for none): the request must have its connection, the last point
// before bytes can leave, before that instant. Dialling and the TLS handshake
// count against it; once the connection is up the request owns its ordinary
// timeout from ctx.
func (p preparedEnqueue) send(ctx context.Context, guarded bool, startBy time.Time) (string, error) {
	var mayHaveWritten atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteHeaders: func() { mayHaveWritten.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { mayHaveWritten.Store(true) },
	}
	const pending, connected, expired = 0, 1, 2
	var phase atomic.Int32
	if guarded {
		// A partial header write can fail before WroteHeaders fires, so a
		// connection counts as written even when the deadline won the race.
		trace.GotConn = func(httptrace.GotConnInfo) {
			phase.CompareAndSwap(pending, connected)
			mayHaveWritten.Store(true)
		}
		if !startBy.IsZero() {
			if !time.Now().Before(startBy) {
				return "", &SendError{Reach: cmddownlink.ReachUnsent, Text: errStartExpired.Error()}
			}
			startCtx, cancel := context.WithCancelCause(ctx)
			defer cancel(nil)
			timer := time.AfterFunc(time.Until(startBy), func() {
				if phase.CompareAndSwap(pending, expired) {
					cancel(errStartExpired)
				}
			})
			defer timer.Stop()
			ctx = startCtx
		}
	}
	resp, err := p.client.Do(p.request.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		if !mayHaveWritten.Load() && errors.Is(context.Cause(ctx), errStartExpired) {
			return "", &SendError{Reach: cmddownlink.ReachUnsent, Text: errStartExpired.Error()}
		}
		return "", classifyTransport(err, mayHaveWritten.Load())
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr == nil && len(data) > maxResponseBytes {
		readErr = errors.New("response too large")
	}
	return p.classify(resp.StatusCode, data, readErr, p.queueID)
}
