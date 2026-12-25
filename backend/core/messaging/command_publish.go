// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package messaging provides the broker clients for DeviceChain services.
//
// Pattern: prove a failed device publish has left the NATS reconnect buffer
// Use: DevicePublishBarrier, PublishBarrier.Clear
// Replaces: treating a publish timeout or reconnect notification as proof of wire exit
// Example: backend/services/command-delivery/processor/CommandDeliveryProcessor.go capture the writer connection before the SHADOW send
// Not for: proving delivery, settlement, or the outcome of a reserved send
// Tags: NATS, reconnect, SHADOW, flush
package messaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

// CommandSendWriter prepares a per-device broker handoff before BeginSend.
// The returned callback is invoked inside the consumed authorization with the
// absolute time by which the request must start; it never starts one later.
type CommandSendWriter interface {
	PrepareDeviceSend(context.Context, string, Message) (handoff.Digest,
		func(startBy time.Time) (handoff.Outcome, handoff.Digest, error), error)
}

// PublishBarrier pins the connection used by a synchronous device writer, and which
// of its sockets can have carried the publish. A replacement manager's connection
// cannot speak for its predecessor, nor can a new socket speak for an old one.
type PublishBarrier struct {
	conn *nats.Conn
	// reconnects is the connection's reconnect count on the only socket whose PONG
	// proves anything about the publish.
	reconnects uint64
}

// DevicePublishBarrier captures the writer before WriteToDevice. A writer
// without a known connection yields a barrier that can never clear.
func DevicePublishBarrier(writer MessageWriter) PublishBarrier {
	w, ok := writer.(*natsWriter)
	if ok && w.device == nil && w.nmgr != nil && w.nmgr.nc != nil && streams.DeviceReconnectFor(w.suffix) == streams.BufferOnReconnect {
		b := PublishBarrier{conn: w.nmgr.nc, reconnects: w.nmgr.nc.Stats().Reconnects}
		if !b.conn.IsConnected() {
			b.reconnects++
		}
		return b
	}
	if !ok || w.device == nil || !w.device.connectedOnce() || w.device.nc == nil {
		return PublishBarrier{}
	}
	b := PublishBarrier{conn: w.device.nc, reconnects: w.device.nc.Stats().Reconnects}
	if !b.conn.IsConnected() {
		// Only the next socket could accept the send. A local refusal
		// leaves no barrier to clear.
		b.reconnects++
	}
	return b
}

// Clear requires a round trip after the failed publish, on the socket that carried it.
//
// The reconnect buffer is covered. In nats.go v1.56 doReconnect holds the connection lock
// through flushReconnectPendingItems and doneWithPending. FlushWithContext takes that lock
// to append its PING to the same writer, so the PONG cannot precede the buffered publication.
//
// An earlier socket is not. If the connection was replaced after the publish was written,
// the kernel can still be retransmitting those bytes to the old server, which may read them
// long after a new server has answered. That PONG proves nothing, so the barrier never
// clears, and only a fence outside this process can settle the publish. The count moves
// before the new socket is used and never goes back, so checking it after the PONG covers
// a replacement during the round trip too. A failed handshake also moves it, which can
// only keep a barrier closed.
//
// Avoid adding pings to an already disconnected client's reconnect buffer.
func (b PublishBarrier) Clear(ctx context.Context) bool {
	return b.conn != nil && b.conn.IsConnected() && b.sameSocket() && b.conn.FlushWithContext(ctx) == nil && b.sameSocket()
}

// Unprovable distinguishes a lost socket from a temporarily slow round
// trip or a buffered write still waiting for its first connection.
func (b PublishBarrier) Unprovable() bool {
	return b.conn == nil || b.conn.IsClosed() || b.conn.Stats().Reconnects > b.reconnects
}

func (b PublishBarrier) sameSocket() bool { return b.conn.Stats().Reconnects == b.reconnects }

func (w *natsWriter) PrepareDeviceSend(ctx context.Context, deviceToken string, msg Message) (handoff.Digest,
	func(startBy time.Time) (handoff.Outcome, handoff.Digest, error), error) {
	if w.suffix != streams.DeviceCommands {
		return handoff.Digest{}, nil, errors.New("messaging: guarded send requires the device commands writer")
	}
	if err := core.ValidateToken(deviceToken); err != nil {
		return handoff.Digest{}, nil, err
	}
	if w.device != nil && !w.device.connectedOnce() {
		return handoff.Digest{}, nil, ErrDevicePublishUnavailable
	}
	if w.device == nil || w.device.nc == nil || w.device.nc.Opts.ReconnectBufSize >= 0 {
		return handoff.Digest{}, nil, errors.New("messaging: guarded send requires a connection without a reconnect buffer")
	}
	conn := w.device.nc
	subject, err := w.nmgr.tenantSubject(ctx, w.suffix, deviceToken)
	if err != nil {
		return handoff.Digest{}, nil, err
	}
	if err := w.nmgr.publishBackpressure(ctx, w.suffix); err != nil && !bypassesBackpressure([]Message{msg}) {
		w.nmgr.countRoutedRefused(ctx, w.suffix, 1)
		return handoff.Digest{}, nil, err
	}
	stream := StreamName(w.nmgr.Microservice.InstanceId, w.suffix)
	nm := natsMsg(subject, msg)
	nm.Data = bytes.Clone(nm.Data)
	nm.Header.Set("Nats-Expected-Stream", stream)
	// Hash the immutable application message. NATS supplies the request-reply
	// inbox and framing when sending this exact subject, headers and data.
	encoded, err := json.Marshal(nm)
	if err != nil {
		return handoff.Digest{}, nil, err
	}

	var used atomic.Bool
	send := func(startBy time.Time) (handoff.Outcome, handoff.Digest, error) {
		if !used.CompareAndSwap(false, true) {
			return handoff.Indeterminate, handoff.Digest{}, errors.New("messaging: guarded publish already used")
		}
		if !conn.IsConnected() {
			return handoff.DefinitiveNoSend, sha256.Sum256([]byte("broker request not started")), ErrDevicePublishUnavailable
		}
		if !time.Now().Before(startBy) {
			return handoff.DefinitiveNoSend, sha256.Sum256([]byte("broker request not started")),
				errors.New("messaging: guarded publish could not start")
		}
		// Start permission and the PubAck wait are separate. startBy bounds the
		// start of the request only: it is checked at the request boundary, and
		// the PubAck then has the normal ACK budget of its own.
		pctx, _, cancel := publishContext(ctx)
		defer cancel()
		if pctx.Err() != nil || !time.Now().Before(startBy) {
			return handoff.DefinitiveNoSend, sha256.Sum256([]byte("broker request not started")), context.DeadlineExceeded
		}
		start := time.Now()
		ack, err := conn.RequestMsgWithContext(pctx, nm)
		w.nmgr.metrics.observePublish(w.nmgr.publishMetricSuffix(subject, w.suffix), publishModeSync, time.Since(start))
		if errors.Is(err, nats.ErrReconnectBufExceeded) {
			return handoff.DefinitiveNoSend, sha256.Sum256([]byte("broker request not started")), ErrDevicePublishUnavailable
		}
		if err != nil {
			return handoff.Indeterminate, handoff.Digest{}, err
		}
		var pubAck struct {
			nats.PubAck
			Error *nats.APIError `json:"error"`
		}
		if err := json.Unmarshal(ack.Data, &pubAck); err != nil {
			return handoff.Indeterminate, handoff.Digest{}, fmt.Errorf("messaging: invalid broker PubAck: %w", err)
		}
		if pubAck.Error != nil {
			return handoff.Indeterminate, handoff.Digest{}, pubAck.Error
		}
		if pubAck.Stream != stream || pubAck.Sequence == 0 || pubAck.Duplicate {
			return handoff.Indeterminate, handoff.Digest{}, errors.New("messaging: broker PubAck does not confirm this publication")
		}
		w.nmgr.noteRoutedPublish(ctx, w.suffix, wireSize(nm))
		return handoff.ConfirmedHandoff, sha256.Sum256(ack.Data), nil
	}
	return sha256.Sum256(encoded), send, nil
}
