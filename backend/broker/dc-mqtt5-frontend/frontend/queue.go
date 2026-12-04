// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"github.com/devicechain-io/dc-microservice/messaging"
)

// publishOverhead is the framing a stored record costs beyond its topic, payload and properties.
const publishOverhead = 256

// 🔴 A QoS 1 PUBACK MEANS "STORED IN A WORK QUEUE THAT ONLY A READER'S ACK CAN EMPTY". The
// listener appends an accepted publish to its lane's Preview queue (messaging.MQTT5QueueFor) and
// answers success only for a PubAck naming that queue, with a sequence, that is not a duplicate.
// Before the append it reserves room against the last sample of that queue, so a publish the
// queue could not hold is refused locally (0x97) rather than sent to be refused.

type storeBudget struct {
	bytes, messages int64
}

type laneBudgets [messaging.MQTT5LaneCount]storeBudget

type storeSample struct {
	issued, inFlight laneBudgets
}

func (s *Server) beginStoreSample() storeSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	return storeSample{issued: s.storeIssued, inFlight: s.storeInFlight}
}

// setQueues installs a new broker sample. Everything that could be missing from it is charged on
// top: appends issued since the sample began, and appends in flight when it began.
func (s *Server) setQueues(queues *messaging.MQTT5Queues, sample storeSample) {
	s.mu.Lock()
	for lane := range s.storeUsed {
		s.storeUsed[lane] = storeBudget{
			bytes:    s.storeIssued[lane].bytes - sample.issued[lane].bytes + sample.inFlight[lane].bytes,
			messages: s.storeIssued[lane].messages - sample.issued[lane].messages + sample.inFlight[lane].messages,
		}
	}
	s.queues.Store(queues)
	s.mu.Unlock()
}

// reserveQueue charges one append against the lane's sample it was checked under.
func (s *Server) reserveQueue(before *messaging.MQTT5Queues, lane messaging.MQTT5Lane, bytes int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queues.Load() != before || !s.canReserveQueueLocked(before, lane, bytes) {
		return false
	}
	s.storeUsed[lane].bytes += bytes
	s.storeUsed[lane].messages++
	s.storeIssued[lane].bytes += bytes
	s.storeIssued[lane].messages++
	s.storeInFlight[lane].bytes += bytes
	s.storeInFlight[lane].messages++
	return true
}

func (s *Server) canReserveQueueLocked(queues *messaging.MQTT5Queues, lane messaging.MQTT5Lane, bytes int64) bool {
	q := queues.Lanes[lane]
	return s.storeUsed[lane].bytes+bytes <= q.Bytes && s.storeUsed[lane].messages < q.Messages
}

// queuesAdmitLocked is the readiness and CONNECT predicate: every lane has room for the smallest
// publish it could be sent — framing plus its shortest permitted topic.
func (s *Server) queuesAdmitLocked(queues *messaging.MQTT5Queues) bool {
	for _, lane := range messaging.MQTT5Lanes() {
		if !s.canReserveQueueLocked(queues, lane, int64(publishOverhead+queues.Lanes[lane].MinPublishLen)) {
			return false
		}
	}
	return true
}

// finishQueueAppend returns an append's in-flight charge once its outcome is known.
func (s *Server) finishQueueAppend(lane messaging.MQTT5Lane, bytes int64) {
	if bytes == 0 {
		return
	}
	s.mu.Lock()
	s.storeInFlight[lane].bytes -= bytes
	s.storeInFlight[lane].messages--
	s.mu.Unlock()
}
