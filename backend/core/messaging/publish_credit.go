// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/readingquota"

	nats "github.com/nats-io/nats.go"
)

var ErrLiveReadingCredit = errors.New("messaging: no live reading credits for this source")

// ErrLiveReadingOversize is a permanently oversized request.
var ErrLiveReadingOversize = readingquota.ErrOversize

// ErrLiveReadingPermission means this source lacks authority to spend credit.
var ErrLiveReadingPermission = readingquota.ErrPermission

// IsTerminalLiveReadingRefusal reports when retrying the same publish cannot fund it.
func IsTerminalLiveReadingRefusal(err error) bool {
	return errors.Is(err, ErrLiveReadingOversize) || errors.Is(err, ErrLiveReadingPermission)
}

// LiveReadingResult translates authority debit errors for the publish boundary.
func LiveReadingResult(err error) error {
	if err == nil || IsTerminalLiveReadingRefusal(err) || errors.Is(err, ErrLiveReadingCredit) {
		return err
	}
	return errors.Join(ErrLiveReadingCredit, err)
}

// ReadingAdmission carries a message's successful debit through settlement and retry.
// Its zero value is ready to use.
type ReadingAdmission struct {
	mu      sync.Mutex
	charged bool
}

func (a *ReadingAdmission) Debit(spend func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.charged {
		return nil
	}
	if err := spend(); err != nil {
		return err
	}
	a.charged = true
	return nil
}

// WithLiveReadingCredit attaches a local debit to a built message. The callback
// runs once, after local publish checks and before the first send. Retries of
// that send use the same debit.
func (m Message) WithLiveReadingCredit(spend func() bool) Message {
	if spend == nil {
		return m.WithLiveReadingDebit(nil)
	}
	return m.WithLiveReadingDebit(func() error {
		if spend() {
			return nil
		}
		return ErrLiveReadingCredit
	})
}

// WithLiveReadingDebit attaches a debit that can report a definitive error.
func (m Message) WithLiveReadingDebit(debit func() error) Message {
	m.liveReadingCredit = nil
	if debit != nil {
		admission := new(ReadingAdmission)
		m.liveReadingCredit = func() error { return admission.Debit(debit) }
	}
	return m
}

// WithSendCheck attaches a check that decides, once the message's turn has come and directly before the
// first send, whether it still goes out. When check fails nothing is sent and its error is returned.
// It uses the one hook a message has, so it excludes a live reading credit.
func (m Message) WithSendCheck(check func() error) Message { return m.WithLiveReadingDebit(check) }

// HoldForLiveReadingCredit lets an ordered adapter publisher briefly wait for credit.
func (m Message) HoldForLiveReadingCredit() Message {
	m.holdLiveReadingCredit = true
	return m
}

func (m Message) spendLiveReadingCredit(conn *nats.Conn, wire *nats.Msg) error {
	if m.liveReadingCredit == nil {
		return nil
	}
	if conn == nil || !conn.IsConnected() {
		return nats.ErrDisconnected
	}
	if int64(wire.Size()-len(wire.Subject)-len(wire.Reply)) > conn.MaxPayload() {
		return nats.ErrMaxPayload
	}
	return m.liveReadingCredit()
}

func waitForLiveReadingCredit(ctx context.Context, draining <-chan struct{}) error {
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-draining:
		return ErrAsyncWriterClosed
	case <-timer.C:
		return nil
	}
}
