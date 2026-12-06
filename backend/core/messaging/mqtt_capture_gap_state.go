// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	nats "github.com/nats-io/nats.go"
)

type captureGapRecord struct {
	LeaseGeneration    time.Time
	Fence              uint64
	Tracker            capturegap.Tracker
	LastPublishedTotal float64
	// LastPublishedUnestimated is the unestimated-incident count a sampler has
	// exported, so a successor exports only the increments that never were.
	LastPublishedUnestimated uint64 `json:",omitempty"`
}

// captureGapState owns one KV revision. A failed write stops the term. The
// successor reads the committed value, including a write whose reply was lost.
type captureGapState struct {
	kv       nats.KeyValue
	key      string
	revision uint64
	record   captureGapRecord
}

func claimCaptureGapState(kv nats.KeyValue, key string, generation time.Time, fence uint64) (*captureGapState, error) {
	s := &captureGapState{kv: kv, key: key}
	entry, err := kv.Get(key)
	switch {
	case err == nil:
		if err := json.Unmarshal(entry.Value(), &s.record); err != nil {
			return nil, err
		}
		s.revision = entry.Revision()
	case !errors.Is(err, nats.ErrKeyNotFound):
		return nil, err
	}
	if generation.Before(s.record.LeaseGeneration) ||
		(generation.Equal(s.record.LeaseGeneration) && fence <= s.record.Fence) {
		return nil, ErrStaleEpoch
	}
	if s.record.Fence != 0 {
		// Core NATS cannot replay advisories missed between sampler terms.
		s.record.Tracker.Handover()
	}
	s.record.LeaseGeneration, s.record.Fence = generation, fence
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *captureGapState) save() error {
	payload, err := json.Marshal(s.record)
	if err != nil {
		return err
	}
	var revision uint64
	if s.revision == 0 {
		revision, err = s.kv.Create(s.key, payload)
	} else {
		revision, err = s.kv.Update(s.key, payload, s.revision)
	}
	if err == nil {
		s.revision = revision
	}
	return err
}
