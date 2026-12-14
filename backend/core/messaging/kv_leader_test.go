// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// leaderRig is one JetStream broker with one bucket, opened the way nats.go opens every
// bucket here (direct gets allowed), and a leader-read handle on it.
type leaderRig struct {
	srv *natsserver.Server
	nc  *nats.Conn
	kv  *LeaderReadKV
}

func newLeaderRig(t *testing.T) *leaderRig {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second), "the test broker never became ready")
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream(nats.MaxWait(2 * time.Second))
	require.NoError(t, err)
	bucket, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "leader-read"})
	require.NoError(t, err)
	st, err := bucket.Status()
	require.NoError(t, err)
	require.True(t, st.(*nats.KeyValueBucketStatus).StreamInfo().Config.AllowDirect,
		"the rig's bucket must allow direct gets, as every bucket here does, or the subject check below proves nothing")
	kv, err := NewLeaderReadKV(js, bucket)
	require.NoError(t, err)
	return &leaderRig{srv: srv, nc: nc, kv: kv}
}

func TestLeaderGetReadsTheLatestValue(t *testing.T) {
	r := newLeaderRig(t)
	_, err := r.kv.Put("sid.a", []byte("one"))
	require.NoError(t, err)
	rev, err := r.kv.Put("sid.a", []byte("two"))
	require.NoError(t, err)

	got, err := r.kv.LeaderGet("sid.a")
	require.NoError(t, err)
	require.Equal(t, "two", string(got.Value()))
	require.Equal(t, rev, got.Revision())
	require.Equal(t, "sid.a", got.Key())
	require.Equal(t, "leader-read", got.Bucket())
	require.Equal(t, nats.KeyValuePut, got.Operation())
}

// A key never written, a deleted key and a purged key all read as not found: a marker is
// not an entry, and a caller that admits on a found entry must not admit a deleted one.
func TestLeaderGetMapsMarkersToNotFound(t *testing.T) {
	r := newLeaderRig(t)
	for _, key := range []string{"sid.deleted", "sid.purged"} {
		_, err := r.kv.Put(key, []byte("live"))
		require.NoError(t, err)
		_, err = r.kv.LeaderGet(key)
		require.NoError(t, err, "the key reads before it is removed, so the not-found below is the removal's")
	}
	require.NoError(t, r.kv.Delete("sid.deleted"))
	require.NoError(t, r.kv.Purge("sid.purged"))

	for _, key := range []string{"sid.never", "sid.deleted", "sid.purged"} {
		got, err := r.kv.LeaderGet(key)
		require.ErrorIs(t, err, nats.ErrKeyNotFound, key)
		require.Nil(t, got, key)
	}
}

// The key becomes part of a subject, so a wildcard would ask for the last message of every
// key it matches. It is refused before any request is made.
func TestLeaderGetRefusesAKeyOutsideTheCharset(t *testing.T) {
	r := newLeaderRig(t)
	_, err := r.kv.Put("sid.a", []byte("live"))
	require.NoError(t, err)
	for _, key := range []string{"", ">", "sid.>", "sid.*", "*", ".sid", "sid.", "sid..a", "sid a"} {
		got, err := r.kv.LeaderGet(key)
		require.ErrorIs(t, err, nats.ErrInvalidKey, "%q", key)
		require.Nil(t, got)
	}
}

// LeaderGet goes through the stream's message API, which only the leader answers, and never
// through the direct-get API every replica answers. The control half shows the monitor sees
// a direct get when one is made, so an empty direct list is not a monitor that saw nothing.
func TestLeaderGetUsesTheStreamMessageAPI(t *testing.T) {
	r := newLeaderRig(t)
	_, err := r.kv.Put("sid.a", []byte("live"))
	require.NoError(t, err)

	var mu sync.Mutex
	seen := map[string]int{}
	mon, err := nats.Connect(r.srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(mon.Close)
	for _, subj := range []string{"$JS.API.DIRECT.GET.>", "$JS.API.STREAM.MSG.GET.>"} {
		_, err := mon.Subscribe(subj, func(m *nats.Msg) {
			mu.Lock()
			defer mu.Unlock()
			if strings.HasPrefix(m.Subject, "$JS.API.DIRECT.GET.") {
				seen["direct"]++
			} else {
				seen["stream"]++
			}
		})
		require.NoError(t, err)
	}
	require.NoError(t, mon.Flush())
	count := func(kind string) int {
		mu.Lock()
		defer mu.Unlock()
		return seen[kind]
	}
	waitCount := func(kind string, want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for count(kind) < want {
			if time.Now().After(deadline) {
				t.Fatalf("the monitor saw %d %s requests, want %d", count(kind), kind, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	_, err = r.kv.LeaderGet("sid.a")
	require.NoError(t, err)
	waitCount("stream", 1)

	// Control: the embedded handle's own Get is a direct get, and the monitor sees it.
	_, err = r.kv.Get("sid.a")
	require.NoError(t, err)
	waitCount("direct", 1)

	require.Equal(t, 1, count("stream"), "only the leader read used the stream message API")
	require.Equal(t, 1, count("direct"), "the leader read made no direct get")
}

// A failed read is an error and never an entry, and it is not mistaken for a missing key: a
// caller that ends a session on not-found must see an outage as an outage.
func TestLeaderGetFailureIsNotNotFound(t *testing.T) {
	r := newLeaderRig(t)
	_, err := r.kv.Put("sid.a", []byte("live"))
	require.NoError(t, err)
	r.srv.Shutdown()
	r.srv.WaitForShutdown()

	got, err := r.kv.LeaderGet("sid.a")
	require.Error(t, err)
	require.Nil(t, got)
	require.False(t, errors.Is(err, nats.ErrKeyNotFound), "an outage read as a missing key: %v", err)
}

func TestNewLeaderReadKVRefusesAMissingPart(t *testing.T) {
	r := newLeaderRig(t)
	_, err := NewLeaderReadKV(nil, r.kv.KeyValue)
	require.Error(t, err)
	js, err := r.nc.JetStream()
	require.NoError(t, err)
	_, err = NewLeaderReadKV(js, nil)
	require.Error(t, err)
}

// On a three-node cluster, a client connected to a server that does not lead the bucket
// reads a delete the moment it is acknowledged. This is a smoke test of the read on a
// replicated bucket, NOT a reproduction of a lagging follower: no in-process cluster here
// holds a follower behind on demand while still letting it answer, so the stale direct
// read this read exists to avoid is not shown.
func TestLeaderGetOnAReplicatedBucket(t *testing.T) {
	servers := dctest.StartJetStreamCluster(t, 3)
	setup, _ := replicatedCacheManager(t, servers[0])
	const bucket = "leader-read-r3"
	var store nats.KeyValue
	retryWhileGroupSettles(t, "create the bucket", func() error {
		var err error
		store, err = setup.js.CreateKeyValue(&nats.KeyValueConfig{Bucket: bucket, Replicas: 3})
		return err
	})
	info := waitForReplicated(t, setup.js, kvStreamPrefix+bucket, 3)

	var follower *natsserver.Server
	for _, s := range servers {
		if s.Name() != info.Cluster.Leader {
			follower = s
			break
		}
	}
	require.NotNil(t, follower)
	reader, _ := replicatedCacheManager(t, follower)
	handle, err := reader.js.KeyValue(bucket)
	require.NoError(t, err)
	lr, err := NewLeaderReadKV(reader.js, handle)
	require.NoError(t, err)

	for i := 0; i < 20; i++ {
		retryWhileGroupSettles(t, "put", func() error { _, err := store.Put("sid.a", []byte("live")); return err })
		got, err := lr.LeaderGet("sid.a")
		require.NoError(t, err, "round %d", i)
		require.Equal(t, "live", string(got.Value()))
		require.NoError(t, store.Delete("sid.a"))
		_, err = lr.LeaderGet("sid.a")
		require.ErrorIs(t, err, nats.ErrKeyNotFound, "round %d: a delete the leader acknowledged must read as gone", i)
	}
}

// A mirror keeps its origin's subjects, so a leader read of it would name subjects it does
// not hold and answer every key as missing. It is refused when the handle is made.
func TestNewLeaderReadKVRefusesAMirror(t *testing.T) {
	r := newLeaderRig(t)
	js, err := r.nc.JetStream(nats.MaxWait(2 * time.Second))
	require.NoError(t, err)
	mirror, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "leader-read-mirror", Mirror: &nats.StreamSource{Name: "leader-read"}})
	require.NoError(t, err)
	_, err = NewLeaderReadKV(js, mirror)
	require.ErrorContains(t, err, "mirror or sourced")

	sourced, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "leader-read-sourced",
		Sources: []*nats.StreamSource{{Name: "leader-read"}}})
	require.NoError(t, err)
	status, err := sourced.Status()
	require.NoError(t, err)
	cfg := status.(*nats.KeyValueBucketStatus).StreamInfo().Config
	require.Nil(t, cfg.Mirror)
	require.Len(t, cfg.Sources, 1)
	_, err = NewLeaderReadKV(js, sourced)
	require.ErrorContains(t, err, "mirror or sourced")

	// Control: the origin bucket, opened the same way, is accepted.
	origin, err := js.KeyValue("leader-read")
	require.NoError(t, err)
	_, err = NewLeaderReadKV(js, origin)
	require.NoError(t, err)
}
