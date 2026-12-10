// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/messaging"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// leaderGetOf is the leader read of a store a test double wraps, or errNoLeaderRead for one
// that has none, exactly as loadSession would answer it.
func leaderGetOf(kv nats.KeyValue, key string) (nats.KeyValueEntry, error) {
	lr, ok := kv.(leaderReader)
	if !ok {
		return nil, errNoLeaderRead
	}
	return lr.LeaderGet(key)
}

// staleFollowerKV stands in for a replica that has not yet applied a sign-out: a direct Get of
// a sign-in record answers with the record as it was, while the leader read answers with the
// bucket as it is. Every Get of a sign-in record is counted.
type staleFollowerKV struct {
	nats.KeyValue
	held        map[string]nats.KeyValueEntry
	sessionGets atomic.Int32
}

func (k *staleFollowerKV) Get(key string) (nats.KeyValueEntry, error) {
	if strings.HasPrefix(key, sessionKeyPrefix) {
		k.sessionGets.Add(1)
		if e, ok := k.held[key]; ok {
			return e, nil
		}
	}
	return k.KeyValue.Get(key)
}

func (k *staleFollowerKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	return leaderGetOf(k.KeyValue, key)
}

// holdSessionRecords snapshots every sign-in record the bucket holds for email, so a
// staleFollowerKV can keep answering with them after they are gone.
func (e *sessionEnv) holdSessionRecords(t *testing.T, email string) map[string]nats.KeyValueEntry {
	t.Helper()
	held := map[string]nats.KeyValueEntry{}
	for _, key := range sessionKeysFor(t, e.m.refreshKV, email) {
		if !strings.HasPrefix(key, sessionKeyPrefix) {
			continue
		}
		entry, err := e.m.refreshKV.Get(key)
		require.NoError(t, err)
		held[key] = entry
	}
	require.NotEmpty(t, held, "the sign-in wrote no record to hold")
	return held
}

// The hole this closes: a sign-out the replica answering a direct get has not applied yet.
// With the record still on that replica, every credential of the ended sign-in is refused,
// because the check reads from the leader and never asks the replica.
func TestASignOutHoldsAgainstAReplicaThatHasNotAppliedIt(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()
	e.createMember(t, "pat@example.com", "pw-1")
	idTok, pair := e.login(t, "pat@example.com", "pw-1")
	held := e.holdSessionRecords(t, "pat@example.com")

	require.NoError(t, e.m.Logout(ctx, idTok))
	stale := &staleFollowerKV{KeyValue: e.m.refreshKV, held: held}
	e.m.refreshKV = stale

	_, err := e.m.Refresh(ctx, pair.RefreshToken)
	require.ErrorIs(t, err, ErrInvalidToken, "a refresh of an ended sign-in was admitted from a stale replica")
	_, err = e.m.SelectTenant(ctx, idTok, "acme")
	require.ErrorIs(t, err, ErrInvalidToken, "a tenant selection of an ended sign-in was admitted from a stale replica")
	for sid := range held {
		_, err := e.m.loadSession(auth.SessionID(strings.TrimPrefix(sid, sessionKeyPrefix)), "pat@example.com")
		require.ErrorIs(t, err, errSessionEnded)
	}
	require.Zero(t, stale.sessionGets.Load(), "a sign-in record was read with a direct get")
}

// A sign-in that is open is still admitted through the leader read, and no path that checks it
// reads the record any other way: the counterweight to the test above, which a check that
// refused everything would also pass.
func TestAnOpenSignInIsReadOnlyFromTheLeader(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()
	e.createMember(t, "pat@example.com", "pw-1")
	idTok, pair := e.login(t, "pat@example.com", "pw-1")
	stale := &staleFollowerKV{KeyValue: e.m.refreshKV}
	e.m.refreshKV = stale

	_, err := e.m.SelectTenant(ctx, idTok, "acme")
	require.NoError(t, err)
	_, err = e.m.Refresh(ctx, pair.RefreshToken)
	require.NoError(t, err)
	require.Zero(t, stale.sessionGets.Load(), "a sign-in record was read with a direct get")
}

// A purge marker is a removed record, as a delete marker is: the sign-in has ended.
func TestAPurgedSignInRecordHasEnded(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()
	e.createMember(t, "pat@example.com", "pw-1")
	idTok, pair := e.login(t, "pat@example.com", "pw-1")
	held := e.holdSessionRecords(t, "pat@example.com")
	for key := range held {
		require.NoError(t, e.m.refreshKV.Purge(key))
	}

	_, err := e.m.Refresh(ctx, pair.RefreshToken)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = e.m.SelectTenant(ctx, idTok, "acme")
	require.ErrorIs(t, err, ErrInvalidToken)
}

// leaderDownKV fails every leader read of a sign-in record with err, as a broker with no
// leader for the bucket, or one that does not answer in time, does.
type leaderDownKV struct {
	nats.KeyValue
	err error
}

func (k *leaderDownKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	if strings.HasPrefix(key, sessionKeyPrefix) {
		return nil, k.err
	}
	return leaderGetOf(k.KeyValue, key)
}

// A leader read that fails is an outage: the sign-in is neither admitted nor ended. The refresh
// is refused as retryable and its token left unconsumed, so it works once the leader answers.
func TestALeaderReadFailureIsAnOutageNotAnAnswer(t *testing.T) {
	for _, fault := range []error{nats.ErrTimeout, nats.ErrNoResponders, errors.New("jetstream: no stream leader")} {
		t.Run(fault.Error(), func(t *testing.T) {
			e := newSessionEnv(t)
			ctx := context.Background()
			e.createMember(t, "pat@example.com", "pw-1")
			idTok, pair := e.login(t, "pat@example.com", "pw-1")
			real := e.m.refreshKV
			e.m.refreshKV = &leaderDownKV{KeyValue: real, err: fault}

			_, err := e.m.Refresh(ctx, pair.RefreshToken)
			require.ErrorIs(t, err, ErrRefreshUnavailable)
			_, err = e.m.SelectTenant(ctx, idTok, "acme")
			require.Error(t, err, "a tenant selection was admitted with the leader unreachable")
			require.NotErrorIs(t, err, ErrInvalidToken, "an outage ended the sign-in")
			sid := e.sidOf(t, "pat@example.com")
			_, err = e.m.loadSession(sid, "pat@example.com")
			require.ErrorIs(t, err, fault)

			e.m.refreshKV = real
			_, err = e.m.Refresh(ctx, pair.RefreshToken)
			require.NoError(t, err, "the refresh refused during the outage was consumed anyway")
		})
	}
}

// A store that cannot read from its leader is refused: at startup by Initialize, and on every
// load if one is installed afterwards. It is never read with a plain Get instead.
func TestASessionStoreWithoutALeaderReadIsRefused(t *testing.T) {
	e := newSessionEnv(t)
	e.createMember(t, "pat@example.com", "pw-1")
	e.login(t, "pat@example.com", "pw-1")
	lr, ok := e.m.refreshKV.(*messaging.LeaderReadKV)
	require.True(t, ok, "the session env's store is not the service's leader-read bucket")
	plain := lr.KeyValue

	require.ErrorIs(t, (&Manager{}).Initialize(context.Background(), plain, nil), errNoLeaderRead)
	require.ErrorIs(t, (&Manager{}).Initialize(context.Background(), nil, nil), errNoLeaderRead)

	e.m.SetSessionStore(plain)
	_, err := e.m.loadSession(e.sidOf(t, "pat@example.com"), "pat@example.com")
	require.ErrorIs(t, err, errNoLeaderRead)
	require.NotErrorIs(t, err, errSessionEnded)
}
