// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"sync"

	nats "github.com/nats-io/nats.go"
)

var ErrLiveReadingCredit = errors.New("messaging: no live reading credits for this source")

// WithLiveReadingCredit attaches a local debit to a built message. The callback
// runs once, after local publish checks and before the first send. Retries of
// that send use the same debit.
func (m Message) WithLiveReadingCredit(spend func() bool) Message {
	if spend == nil {
		m.liveReadingCredit = nil
		return m
	}
	var mu sync.Mutex
	var charged bool
	m.liveReadingCredit = func() bool {
		mu.Lock()
		defer mu.Unlock()
		if !charged {
			charged = spend()
		}
		return charged
	}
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
	if !m.liveReadingCredit() {
		return ErrLiveReadingCredit
	}
	return nil
}
