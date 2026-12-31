// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
)

type objectStore interface {
	Get(context.Context, string, int64) ([]byte, error)
	PutNew(context.Context, string, []byte, [sha256.Size]byte) (parquetstore.Outcome, error)
}

var _ objectStore = (*parquetstore.Client)(nil)

var (
	ErrSourceLost = errors.New("Parquet source lost")
	ErrHold       = errors.New("Parquet object conflict")
	ErrRegenerate = errors.New("Parquet regeneration failed")
)

func matchesObject(data []byte, length int64, sum [sha256.Size]byte) bool {
	return int64(len(data)) == length && sha256.Sum256(data) == sum
}

func (t *Turn) verifiedGet(store objectStore, key string, length int64, digest []byte) ([]byte, error) {
	if key == "" || length <= 0 || length > parquetstore.MaxBytes || len(digest) != sha256.Size {
		return nil, ErrHold
	}
	sum := [sha256.Size]byte(digest)
	if sum == [sha256.Size]byte{} {
		return nil, ErrHold
	}
	var data []byte
	err := t.transfer(0, length, func(ctx context.Context) error {
		var err error
		data, err = store.Get(ctx, key, length)
		if err == parquetstore.ErrTooLarge {
			return ErrHold
		}
		if err != nil {
			return destinationClass(err)
		}
		if !matchesObject(data, length, sum) {
			return ErrHold
		}
		return nil
	})
	return data, err
}

// Deliver reconciles one committed intent at its full, pinned destination key.
// Call outside a checkout. Regenerate must release all SQL resources on return
// and report sourceLost only for proven loss in the frozen range.
//
// Only nil permits a checkpoint. ErrSourceLost permits abandoning an unpublished
// part, ErrHold preserves conflicting evidence, and ErrYield ends the turn.
// Retry other classes later, starting with the same frozen intent.
func (t *Turn) Deliver(store objectStore, key string, length int64, digest []byte,
	regenerate func(context.Context) (data []byte, sourceLost bool, err error)) error {
	verify := func() error {
		_, err := t.verifiedGet(store, key, length, digest)
		return err
	}
	if err := verify(); err != parquetstore.ErrNotFound {
		return err
	}
	if err := t.ready(); err != nil {
		return err
	}
	// The miss already consumed its reservation. Check PUT and GET together
	// before doing source work, then charge each actual attempt as usual.
	if !t.send.TryLock() {
		return ErrYield
	}
	fits := t.fits(2, length, length)
	t.send.Unlock()
	if !fits {
		return ErrYield
	}
	data, lost, err := regenerate(t.ctx)
	if err != nil {
		switch {
		case errors.Is(err, ErrYield):
			return ErrYield
		case errors.Is(err, ErrHold):
			return ErrHold
		default:
			return ErrRegenerate
		}
	}
	if lost {
		return ErrSourceLost
	}
	sum := [sha256.Size]byte(digest)
	if !matchesObject(data, length, sum) {
		return ErrHold
	}

	// Only admission can stop us before the readback. Even an unanswered
	// conditional write may have won, and a conflict says nothing about bytes.
	var putErr error
	err = t.transfer(length, 0, func(ctx context.Context) error {
		_, putErr = store.PutNew(ctx, key, data, sum)
		t.pod.metrics.recordWrite(length, putErr)
		return nil
	})
	if err != nil {
		return err
	}
	err = verify()
	if err == parquetstore.ErrNotFound && putErr != nil && putErr != parquetstore.ErrExists {
		return destinationClass(putErr)
	}
	return err
}

// Only retry admission. Attempt consumes the token, so limiter.Wait would
// charge twice. RetryAfter rounds subsecond intervals up to a whole second.
func (t *Turn) transfer(send, receive int64, request func(context.Context) error) error {
	for {
		err := t.Attempt(send, receive, request)
		if err != ErrPaced {
			return err
		}
		rate := t.limiter.Ceiling(t.tenant).RatePerSecond
		select {
		case <-t.ctx.Done():
			return ErrYield
		case <-time.After(time.Duration(float64(time.Second) / rate)):
		}
	}
}

// Return only the store's fixed classes, never peer text or a wrapped error.
func destinationClass(err error) error {
	switch err {
	case parquetstore.ErrNotFound, parquetstore.ErrAccess, parquetstore.ErrBlocked,
		parquetstore.ErrThrottled, parquetstore.ErrUnreachable, parquetstore.ErrTooLarge:
		return err
	default:
		return parquetstore.ErrOther
	}
}
