// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/httpsink"
)

const attemptTimeout = 5 * time.Second

// Only these fixed classes may leave the sender. Even a transport error can
// contain the receiver path or text supplied by the peer.
var (
	ErrDestination = errors.New("invalid audit destination")
	ErrBatch       = errors.New("invalid audit batch")
	ErrSigning     = errors.New("audit signing refused")
	ErrBlocked     = errors.New("audit destination blocked")
	ErrRefused     = errors.New("audit receiver refused batch")
	ErrTimeout     = errors.New("audit attempt timed out")
	ErrCanceled    = errors.New("audit attempt canceled")
	ErrUnconfirmed = errors.New("audit delivery unconfirmed")
)

func failureClass(err error) string {
	for _, class := range []error{ErrDestination, ErrBatch, ErrSigning, ErrBlocked, ErrRefused, ErrTimeout, ErrCanceled} {
		if errors.Is(err, class) {
			return class.Error()
		}
	}
	return ErrUnconfirmed.Error()
}

// ValidateDestinationURL checks the receiver at approval and again at send.
func ValidateDestinationURL(raw string) error {
	_, err := destinationHost(raw)
	return err
}

func destinationHost(raw string) (string, error) {
	u, err := httpsink.ValidateURL(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.ContainsAny(raw, "?#") {
		return "", ErrDestination
	}
	return u.Hostname(), nil
}

// Sender binds attempts to one operator address list. Construct a new sender
// when the approved list changes.
type Sender struct {
	transport *http.Transport
}

func NewSender(guard *egress.Guard) *Sender {
	if guard == nil {
		guard = egress.NewGuard(nil)
	}
	transport := guard.ListedTransport("audit receiver")
	// Each attempt must dial under its own approval, even after a DNS change.
	transport.DisableKeepAlives = true
	transport.DisableCompression = true
	return &Sender{transport: transport}
}

// SendAttempt posts fresh JSON once with the stable batch ID and resolved
// instance signing keys. A receiver must durably accept the entire batch
// before returning 2xx. Keep the batch pending on every error, including a
// lost reply after acceptance.
func (s *Sender) SendAttempt(ctx context.Context, destination string, keys []string, batchID string, body []byte) error {
	if s == nil || s.transport == nil || ValidateDestinationURL(destination) != nil {
		return ErrDestination
	}
	if len(body) == 0 || batchID == "" || strings.TrimSpace(batchID) != batchID {
		return ErrBatch
	}
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	client := &http.Client{Transport: s.transport}
	err := httpsink.Send(ctx, client, httpsink.Request{
		URL:          destination,
		Auth:         httpsink.Auth{Mode: httpsink.AuthNone},
		Body:         body,
		Signing:      &httpsink.Signing{ID: batchID, Secrets: keys},
		SuppressBody: true,
	})
	// Send reads a diagnostic snippet after receiving the status. Its read
	// can time out even when the receiver already sent 2xx headers.
	var status *httpsink.StatusError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return ErrTimeout
	case ctx.Err() != nil:
		return ErrCanceled
	case err == nil:
		return nil
	case errors.Is(err, httpsink.ErrSigningRefused):
		return ErrSigning
	case errors.Is(err, egress.ErrBlocked):
		return ErrBlocked
	case errors.As(err, &status):
		return ErrRefused
	default:
		return ErrUnconfirmed
	}
}
