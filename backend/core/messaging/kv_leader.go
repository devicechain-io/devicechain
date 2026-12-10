// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	nats "github.com/nats-io/nats.go"
)

// LeaderReadKV is a KV bucket handle with one more read: LeaderGet, which the bucket's
// stream LEADER answers. Every other call is the embedded handle's, unchanged.
//
// A plain Get on a bucket nats.go created is a DIRECT get, and every replica of the bucket
// answers those, followers included. A follower answers once it counts as caught up, which
// the server decides with some slack, so on replicated messaging a Get can return a value
// that has already been overwritten or deleted on the leader. For most buckets that is the
// right trade (it is why direct gets exist), but a read whose answer decides whether
// something that was revoked is still admitted cannot take it: a deletion the follower has
// not applied yet reads as the old value. LeaderGet asks through the stream's own message
// API ($JS.API.STREAM.MSG.GET, last by subject), which only the leader answers, so it sees
// every write the leader has acknowledged.
//
// The bucket's configuration is not touched: other readers keep their direct gets, and the
// writes are the embedded handle's.
type LeaderReadKV struct {
	nats.KeyValue
	js nats.JetStreamContext
}

// NewLeaderReadKV wraps kv, a handle on a bucket reachable through js, with a leader read.
// js must be the context the bucket was opened through: a bucket in another account is
// not visible through any other.
//
// The bucket must be its own stream, neither a mirror nor sourced from another: those keep
// their origin's subjects, which LeaderGet does not name, so every key would read as
// missing. Such a bucket is refused here rather than answered wrongly later.
func NewLeaderReadKV(js nats.JetStreamContext, kv nats.KeyValue) (*LeaderReadKV, error) {
	if js == nil || kv == nil {
		return nil, errors.New("messaging: a leader-read bucket needs both a JetStream context and a bucket")
	}
	st, err := kv.Status()
	if err != nil {
		return nil, fmt.Errorf("messaging: read the configuration of bucket %q: %w", kv.Bucket(), err)
	}
	bs, ok := st.(*nats.KeyValueBucketStatus)
	if !ok || bs.StreamInfo() == nil {
		return nil, fmt.Errorf("messaging: bucket %q does not report its stream, so a leader read cannot be checked against it", kv.Bucket())
	}
	if cfg := bs.StreamInfo().Config; cfg.Mirror != nil || len(cfg.Sources) > 0 {
		return nil, fmt.Errorf("messaging: bucket %q is a mirror or sourced bucket, which a leader read does not support", kv.Bucket())
	}
	return &LeaderReadKV{KeyValue: kv, js: js}, nil
}

// KeyValueLeaderReads wraps kv, a bucket KeyValueStore returned for logical, with a leader
// read through the same JetStream context KeyValueStore used, so a bucket in the identity
// account is read in that account.
func (nmgr *NatsManager) KeyValueLeaderReads(logical string, kv nats.KeyValue) (*LeaderReadKV, error) {
	js, _, err := nmgr.kvContext(logical)
	if err != nil {
		return nil, err
	}
	return NewLeaderReadKV(js, kv)
}

// leaderKeyRe is nats.go's own key charset. It is checked here because the key becomes part
// of a subject: a wildcard in it would ask for the last message of SEVERAL keys.
var leaderKeyRe = regexp.MustCompile(`^[-/_=\.a-zA-Z0-9]+$`)

func leaderKeyValid(key string) bool {
	// Every dot-separated token is non-empty: no leading, trailing or doubled dot.
	for _, token := range strings.Split(key, ".") {
		if token == "" {
			return false
		}
	}
	return leaderKeyRe.MatchString(key)
}

// LeaderGet returns key's current entry as the bucket's stream leader holds it.
//
// It answers as Get does where Get is right: nats.ErrKeyNotFound for a key that was never
// written, and ALSO for one whose latest entry is a delete or purge marker. Any other
// failure (a timeout, no leader to answer, a broker outage) is returned as-is and is never
// an entry, so a caller that fails closed on a Get error fails closed here too.
func (l *LeaderReadKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	if !leaderKeyValid(key) {
		return nil, nats.ErrInvalidKey
	}
	bucket := l.Bucket()
	m, err := l.js.GetLastMsg(kvStreamPrefix+bucket, "$KV."+bucket+"."+key)
	if err != nil {
		if errors.Is(err, nats.ErrMsgNotFound) {
			return nil, nats.ErrKeyNotFound
		}
		return nil, fmt.Errorf("messaging: leader read of %q in bucket %q: %w", key, bucket, err)
	}
	entry := leaderEntry{bucket: bucket, key: key, value: m.Data, revision: m.Sequence, created: m.Time, op: nats.KeyValuePut}
	switch m.Header.Get("KV-Operation") {
	case "DEL", "PURGE":
		return nil, nats.ErrKeyNotFound
	}
	return entry, nil
}

// leaderEntry is the entry LeaderGet hands back. Delta is zero: a single read has no
// position in a watch.
type leaderEntry struct {
	bucket, key string
	value       []byte
	revision    uint64
	created     time.Time
	op          nats.KeyValueOp
}

func (e leaderEntry) Bucket() string             { return e.bucket }
func (e leaderEntry) Key() string                { return e.key }
func (e leaderEntry) Value() []byte              { return e.value }
func (e leaderEntry) Revision() uint64           { return e.revision }
func (e leaderEntry) Created() time.Time         { return e.created }
func (e leaderEntry) Delta() uint64              { return 0 }
func (e leaderEntry) Operation() nats.KeyValueOp { return e.op }
