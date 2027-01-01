// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/stretchr/testify/require"
)

const (
	frozenKey  = "exports/a/b/indexes/run/1"
	frozenBody = "page"
	frozenSize = int64(len(frozenBody))
)

var frozenSum = sha256.Sum256([]byte(frozenBody))

type reply struct {
	body string
	err  error
}

type deliveryStore struct {
	t       *testing.T
	turn    *Turn
	reads   []reply
	outcome parquetstore.Outcome
	putErr  error
	calls   string
}

func (s *deliveryStore) check(ctx context.Context, key, op string) {
	s.t.Helper()
	require.Equal(s.t, s.turn.ctx, ctx)
	require.Equal(s.t, frozenKey, key)
	require.NoError(s.t, s.turn.Read(ok))
	require.NoError(s.t, s.turn.State(ok))
	s.calls += op
}

func (s *deliveryStore) Get(ctx context.Context, key string, limit int64) ([]byte, error) {
	s.check(ctx, key, "G")
	require.Equal(s.t, frozenSize, limit)
	require.NotEmpty(s.t, s.reads, "unexpected GET")
	r := s.reads[0]
	s.reads = s.reads[1:]
	return []byte(r.body), r.err
}

func (s *deliveryStore) PutNew(ctx context.Context, key string, data []byte, digest [sha256.Size]byte) (parquetstore.Outcome, error) {
	s.check(ctx, key, "P")
	require.Equal(s.t, frozenBody, string(data))
	require.Equal(s.t, frozenSum, digest)
	return s.outcome, s.putErr
}

func (s *deliveryStore) deliver(body string, lost bool, err error) error {
	return s.turn.Deliver(s, frozenKey, frozenSize, frozenSum[:], func(ctx context.Context) ([]byte, bool, error) {
		s.calls += "R"
		require.Equal(s.t, s.turn.ctx, ctx)
		return []byte(body), lost, err
	})
}

func delivery(t *testing.T, reads ...reply) *deliveryStore {
	return &deliveryStore{t: t, turn: testTurn(t), reads: reads, outcome: parquetstore.Stored}
}

var absent = reply{err: parquetstore.ErrNotFound}

func TestDeliveryConflictRequiresGet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, absent, reply{body: "else"})
		s.outcome, s.putErr = parquetstore.Exists, parquetstore.ErrExists
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), ErrHold)
		require.Equal(t, "GRPG", s.calls)
	})
}

func TestDeliveryTimeoutIsNotAbsence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, reply{err: parquetstore.ErrUnreachable})
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), parquetstore.ErrUnreachable)
		require.Equal(t, "G", s.calls)
	})
}

func TestDeliveryWrongDigest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, reply{body: "else"})
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), ErrHold)
		require.Equal(t, "G", s.calls)
	})
}

func TestDeliveryOnePut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, absent, absent)
		s.outcome, s.putErr = parquetstore.Uncertain, parquetstore.ErrUnreachable
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), parquetstore.ErrUnreachable)
		require.Equal(t, "GRPG", s.calls)
	})
}

func TestDeliveryRegeneratedDigest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, absent)
		require.ErrorIs(t, s.deliver("else", false, nil), ErrHold)
		require.Equal(t, "GR", s.calls)
	})
}

func TestDeliveryVerifiesEveryOutcome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for outcome, err := range map[parquetstore.Outcome]error{
			parquetstore.Stored:    nil,
			parquetstore.Exists:    parquetstore.ErrExists,
			parquetstore.Uncertain: parquetstore.ErrUnreachable,
		} {
			s := delivery(t, absent, reply{body: frozenBody})
			s.outcome, s.putErr = outcome, err
			s.turn.remaining = 3 * frozenSize
			start := time.Now()
			require.NoError(t, s.deliver(frozenBody, false, nil))
			require.Equal(t, "GRPG", s.calls)
			require.Equal(t, 3, s.turn.requests)
			require.Zero(t, s.turn.remaining)
			require.GreaterOrEqual(t, time.Since(start), 500*time.Millisecond)
		}
	})
}

func TestDeliveryResumeAfterLostReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t, absent, reply{err: parquetstore.ErrThrottled}, reply{body: frozenBody})
		s.outcome, s.putErr = parquetstore.Uncertain, parquetstore.ErrUnreachable
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), parquetstore.ErrThrottled)
		s.turn = testTurn(t)
		require.NoError(t, s.deliver("", true, nil))
		require.Equal(t, "GRPGG", s.calls)
		require.Equal(t, 1, s.turn.requests)
	})
}

func TestDeliverySourceEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			body string
			lost bool
			err  error
			want error
		}{
			{"", true, nil, ErrSourceLost},
			{"", true, context.DeadlineExceeded, ErrRegenerate},
			{"", false, nil, ErrHold},
			{"page+", false, nil, ErrHold},
			{"", false, ErrYield, ErrYield},
			{"", false, fmt.Errorf("private %s", frozenKey), ErrRegenerate},
		} {
			s := delivery(t, absent)
			require.Equal(t, tc.want, s.deliver(tc.body, tc.lost, tc.err))
			require.Equal(t, "GR", s.calls)
		}
	})
}

func TestDeliveryBoundedGet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			read reply
			want error
		}{
			{reply{body: "pag"}, ErrHold},
			{reply{err: parquetstore.ErrTooLarge}, ErrHold},
			{reply{err: parquetstore.ErrAccess}, parquetstore.ErrAccess},
			{reply{err: errors.New(frozenKey)}, parquetstore.ErrOther},
			{absent, parquetstore.ErrNotFound},
		} {
			s := delivery(t, absent, tc.read)
			require.Equal(t, tc.want, s.deliver(frozenBody, false, nil))
			require.Equal(t, "GRPG", s.calls)
		}
	})
}

func TestDeliveryYieldBeforeRegeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, budget := range []int64{2 * frozenSize, 3*frozenSize - 1} {
			s := delivery(t, absent)
			s.turn.remaining = budget
			require.ErrorIs(t, s.deliver(frozenBody, false, nil), ErrYield)
			require.Equal(t, "G", s.calls)
		}
	})
}

func TestDeliveryYieldAtEachAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for i, calls := range []string{"", "G", "G"} {
			s := delivery(t, absent, reply{body: frozenBody})
			s.turn.remaining = int64(i+1)*frozenSize - 1
			require.ErrorIs(t, s.deliver(frozenBody, false, nil), ErrYield)
			require.Equal(t, calls, s.calls)
			require.Equal(t, min(i, 1), s.turn.requests)
		}
	})
}

func TestDeliveryCancelWhilePaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := turnContext(t.Context())
		defer cancel()
		s := delivery(t, absent)
		s.turn = s.turn.pod.turn(ctx, "a")
		time.AfterFunc(time.Millisecond, cancel)
		require.ErrorIs(t, s.deliver(frozenBody, false, nil), ErrYield)
		require.Empty(t, s.calls)
	})
}

func TestDeliveryInvalidIntent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := delivery(t)
		for _, n := range []int64{-1, 0, parquetstore.MaxBytes + 1} {
			require.ErrorIs(t, s.turn.Deliver(s, frozenKey, n, frozenSum[:], nil), ErrHold)
		}
		for _, sum := range [][]byte{nil, frozenSum[:31], make([]byte, 32), make([]byte, 33)} {
			require.ErrorIs(t, s.turn.Deliver(s, frozenKey, frozenSize, sum, nil), ErrHold)
		}
		require.Empty(t, s.calls)
	})
}
