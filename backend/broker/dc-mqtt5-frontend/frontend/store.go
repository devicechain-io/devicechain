// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/rand"
	"strconv"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

const receiptHeader = "Devicechain-Mqtt5-Receipt"
const publishOverhead = 256

type storeReceipt struct {
	token   string
	subject string
	before  *messaging.MQTT5Store
	stored  chan uint64
	bytes   int64
}

type storeBudget struct {
	bytes, messages int64
}

type storeSample struct {
	issued, inFlight storeBudget
}

func (s *Server) beginStoreSample() storeSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	return storeSample{issued: s.storeIssued, inFlight: s.storeInFlight}
}

func (s *Server) setStore(store *messaging.MQTT5Store, sample storeSample) {
	s.mu.Lock()
	// Charge everything that could have been absent from the broker sample,
	// including appends that settled while its durable checks were in progress.
	s.storeUsed = storeBudget{
		bytes:    s.storeIssued.bytes - sample.issued.bytes + sample.inFlight.bytes,
		messages: s.storeIssued.messages - sample.issued.messages + sample.inFlight.messages,
	}
	s.store.Store(store)
	s.mu.Unlock()
}

func (s *Server) reserveStore(before *messaging.MQTT5Store, bytes int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.Load() != before || !s.canReserveStoreLocked(before, bytes) {
		return false
	}
	s.storeUsed.bytes += bytes
	s.storeUsed.messages++
	s.storeIssued.bytes += bytes
	s.storeIssued.messages++
	s.storeInFlight.bytes += bytes
	s.storeInFlight.messages++
	return true
}

func (s *Server) canReserveStoreLocked(store *messaging.MQTT5Store, bytes int64) bool {
	return s.storeUsed.bytes+bytes <= store.PreviewBytes &&
		(store.PreviewMessages < 0 || s.storeUsed.messages < store.PreviewMessages)
}

func (s *Server) awaitStoreReceipt(msg *nats.Msg, before *messaging.MQTT5Store, bytes int64) *storeReceipt {
	r := &storeReceipt{token: rand.Text(), subject: msg.Subject, before: before, stored: make(chan uint64, 1), bytes: bytes}
	msg.Header.Set(receiptHeader, r.token)
	s.receipts.Store(r.token, r)
	return r
}

func (s *Server) finishStoreReceipt(r *storeReceipt) {
	s.receipts.Delete(r.token)
	if r.bytes == 0 {
		return
	}
	s.mu.Lock()
	s.storeInFlight.bytes -= r.bytes
	s.storeInFlight.messages--
	s.mu.Unlock()
}

func (s *Server) answerStoreReceipt(msg *nats.Msg) {
	entry, ok := s.receipts.Load(msg.Header.Get(receiptHeader))
	if !ok {
		return
	}
	r := entry.(*storeReceipt)
	if msg.Header.Get("Nats-Stream") != messaging.MqttMessageStore || msg.Header.Get("Nats-Subject") != r.subject {
		return
	}
	seq, err := strconv.ParseUint(msg.Header.Get("Nats-Sequence"), 10, 64)
	if err == nil && seq != 0 {
		select {
		case r.stored <- seq:
		default:
		}
	}
}

func (c *conn) verifyStored(r *storeReceipt, seq uint64) bool {
	ctx, cancel := context.WithTimeout(c.ctx, c.s.cfg.AckTimeout)
	defer cancel()
	// JetStream advances the sequence and returns a normal PubAck for an
	// InterestPolicy append with no matching consumer. It only republishes an
	// actual stored message, even if a fast reader has already acked and removed it.
	select {
	case stored := <-r.stored:
		if stored != seq {
			return false
		}
	case <-ctx.Done():
		return false
	}
	return r.before.ConfirmAppend(ctx, c.s.js, c.s.cfg.Instance, r.subject) == nil
}
