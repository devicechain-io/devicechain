// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/occupancy"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/rs/zerolog/log"
)

// errOccupancyNotOpen is what the store answers until its bucket has been opened.
var errOccupancyNotOpen = errors.New("messaging: the subscription occupancy bucket is not open")

// occupancyOpenTimeout bounds binding to the bucket once it has been verified.
const occupancyOpenTimeout = 5 * time.Second

// SubscriptionOccupancyStore returns the store a subscription ledger (core/occupancy) shares
// between the replicas of every area that serves GraphQL subscriptions: the instance's
// subscription-occupancy bucket.
//
// 🔴 IT NEVER FAILS, AND IT NEVER BLOCKS A CALLER ON THE BROKER. The bucket is opened in the
// background, starting now, and until that has succeeded every call answers an error at once,
// which a ledger reads as "the store is away" and bounds each tenant by what this replica
// alone holds. That is deliberate for the two places a bucket can be missing: a pod of this
// release started against a broker whose administrator has not yet run (the bucket appears
// minutes later, and the next attempt finds it), and an install that never runs the
// administrator. Neither is a reason for a service to stop, or for a subscription to be
// refused.
func (nmgr *NatsManager) SubscriptionOccupancyStore() occupancy.Store {
	s := &occupancyStore{open: nmgr.openSubscriptionOccupancy}
	s.handle()
	return s
}

// openSubscriptionOccupancy verifies the bucket (or, for a test's manager, creates it)
// through KeyValueStore like every other, and binds the jetstream package's handle to it,
// because every call on it takes the caller's context and deadline.
func (nmgr *NatsManager) openSubscriptionOccupancy() (jetstream.KeyValue, error) {
	bucket := SubscriptionOccupancyBucketName(nmgr.Microservice.InstanceId)
	if _, err := nmgr.KeyValueStore(kv.BucketSubscriptionOccupancy, bucket, kv.SubscriptionOccupancyTTL); err != nil {
		return nil, err
	}
	js, err := jetstream.New(nmgr.nc)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(nmgr.opContext(), occupancyOpenTimeout)
	defer cancel()
	return js.KeyValue(ctx, bucket)
}

// occupancyStore adapts a JetStream KV bucket to occupancy.Store.
type occupancyStore struct {
	open func() (jetstream.KeyValue, error)

	mu      sync.Mutex
	bucket  jetstream.KeyValue
	opening bool
	warned  bool
}

// handle returns the open bucket, or errOccupancyNotOpen after starting (at most one)
// attempt to open it. The ledger asks again after its own back-off, which is what paces
// the attempts.
func (s *occupancyStore) handle() (jetstream.KeyValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bucket != nil {
		return s.bucket, nil
	}
	if !s.opening {
		s.opening = true
		go func() {
			b, err := s.open()
			s.mu.Lock()
			defer s.mu.Unlock()
			s.opening = false
			if err != nil {
				// Once at warn: a missing bucket is retried for as long as the pod runs,
				// and the admission counter is where it goes on showing.
				ev := log.Debug()
				if !s.warned {
					ev, s.warned = log.Warn(), true
				}
				ev.Err(err).Msg("The subscription occupancy bucket is not available; each tenant's " +
					"subscription allowance is enforced by this replica alone until it is.")
				return
			}
			s.bucket = b
			log.Info().Msg("Opened the subscription occupancy bucket.")
		}()
	}
	return nil, errOccupancyNotOpen
}

func (s *occupancyStore) Get(ctx context.Context, key string) ([]byte, uint64, error) {
	b, err := s.handle()
	if err != nil {
		return nil, 0, err
	}
	e, err := b.Get(ctx, key)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return nil, 0, occupancy.ErrNotFound
		}
		return nil, 0, err
	}
	return e.Value(), e.Revision(), nil
}

func (s *occupancyStore) Create(ctx context.Context, key string, value []byte) (uint64, error) {
	b, err := s.handle()
	if err != nil {
		return 0, err
	}
	rev, err := b.Create(ctx, key, value)
	return rev, occupancyConflict(err)
}

func (s *occupancyStore) Update(ctx context.Context, key string, value []byte, rev uint64) (uint64, error) {
	b, err := s.handle()
	if err != nil {
		return 0, err
	}
	next, err := b.Update(ctx, key, value, rev)
	return next, occupancyConflict(err)
}

func (s *occupancyStore) Put(ctx context.Context, key string, value []byte) error {
	b, err := s.handle()
	if err != nil {
		return err
	}
	_, err = b.Put(ctx, key, value)
	return err
}

func (s *occupancyStore) Delete(ctx context.Context, key string) error {
	b, err := s.handle()
	if err != nil {
		return err
	}
	if err := b.Delete(ctx, key); err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	return nil
}

// occupancyConflict turns the broker's two ways of saying "somebody else wrote first" into
// occupancy.ErrConflict: a Create over a live key, and an Update whose expected revision is
// no longer the key's last.
//
// ONE CHECK RECOGNISES BOTH, and that is the broker's design rather than a coincidence: a
// Create is an Update expecting revision zero, so both come back as the stream's
// wrong-last-sequence refusal, and jetstream.ErrKeyExists matches any API error with that
// code (it compares error codes, not identity). A second test for the code alone was here
// and could be removed without any test noticing, because it never decided anything.
// TestSubscriptionOccupancyStoreAgainstTheBroker pins both paths to a real server.
//
// 🔴 A CONFLICT MISREAD AS A FAILURE WOULD BE SILENT AND PERMANENT. The ledger retries a
// conflict and treats anything else as the store being away, so it would fall back to
// counting per replica whenever two replicas admitted the same tenant together, which is
// exactly when the shared count matters.
// TestSubscriptionOccupancyStoreAgainstTheBroker holds this to a real server.
func occupancyConflict(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, jetstream.ErrKeyExists) {
		return occupancy.ErrConflict
	}
	return err
}
