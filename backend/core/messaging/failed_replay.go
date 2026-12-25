// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
)

// ReplaySourceMaxResidence covers the original delivery and every possible split
// retry before the resolved stream and its persistence retries have drained.
const ReplaySourceMaxResidence = streams.ReplaySourceMaxResidence

const (
	HeaderReplaySource = "Dc-Recovery-Source"
	HeaderReplayMeta   = "Dc-Recovery-Meta"
	// HeaderReplayProbe marks a request that only asks whether a resolver answers.
	HeaderReplayProbe = "Dc-Recovery-Probe"
)

func ReplayResolveSubject(instance string) string { return instance + ".internal.event-replay.resolve" }

// ReplayDeviceLock serializes replay and lifecycle changes for one tenant's device.
func ReplayDeviceLock(tenant, token string) string {
	return fmt.Sprintf("replay-device:%d:%s%s", len(tenant), tenant, token)
}

const ReplayDeviceFenceMinTTL = 30 * time.Second

var ErrReplayDeviceFenceTTL = errors.New("replay lifecycle lock TTL is too short")

// OpenReplayDeviceLifecycleLock opens the shared lock and reports its actual
// expiration. The registry also uses the lock on legacy short-TTL brokers.
func (nmgr *NatsManager) OpenReplayDeviceLifecycleLock() (*DistributedLock, time.Duration, error) {
	lock, err := nmgr.NewDistributedLock(ReplayDeviceFenceMinTTL)
	if err != nil {
		return nil, 0, err
	}
	status, err := lock.kv.Status()
	if err != nil {
		return nil, 0, err
	}
	return lock, status.TTL(), nil
}

// NewReplayDeviceFence refuses replay workers on brokers whose lease cannot
// span the final lookup and event-store transaction.
func (nmgr *NatsManager) NewReplayDeviceFence() (*DistributedLock, error) {
	lock, ttl, err := nmgr.OpenReplayDeviceLifecycleLock()
	if err != nil {
		return nil, err
	}
	if ttl < ReplayDeviceFenceMinTTL {
		return nil, fmt.Errorf("%w: got %s, needs at least %s", ErrReplayDeviceFenceTTL, ttl, ReplayDeviceFenceMinTTL)
	}
	return lock, nil
}

// ReplayReply accepts only a concrete subject in the dedicated requester's inbox.
func ReplayReply(subject string) bool {
	suffix, ok := strings.CutPrefix(subject, InboxPrefix(config.NatsReplayRequester)+".")
	return ok && suffix != "" && !strings.ContainsAny(suffix, "*> \t\r\n") &&
		!strings.Contains(suffix, "..") && !strings.HasPrefix(suffix, ".") && !strings.HasSuffix(suffix, ".")
}

type ReplayArchiveRef = streams.ReplayArchiveRef

type ReplayCapability struct {
	Ref ReplayArchiveRef
	MAC []byte
}

func SignReplayCapability(ref ReplayArchiveRef, tenant, key string) ReplayCapability {
	encoded, _ := json.Marshal(ref)
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write(encoded)
	_, _ = mac.Write([]byte(tenant))
	return ReplayCapability{Ref: ref, MAC: mac.Sum(nil)}
}

func (cap ReplayCapability) Valid(archive StoredMessage, tenant, key string, now time.Time) bool {
	ref := cap.Ref
	if tenant == "" || key == "" || ref.Sequence == 0 || ref.Sequence != archive.Sequence ||
		ref.TimeNanos != archive.Time.UnixNano() || ref.Digest != sha256.Sum256(archive.Value) ||
		ref.ExpiresNanos < now.UnixNano() || ref.ExpiresNanos > now.Add(30*time.Second).UnixNano() {
		return false
	}
	return hmac.Equal(cap.MAC, SignReplayCapability(ref, tenant, key).MAC)
}

// OpenReplayConnection uses a dedicated broker login and its own inbox namespace.
func (nmgr *NatsManager) OpenReplayConnection(principal string) (*NatsManager, error) {
	cfg := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	user, password := os.Getenv(config.EnvNatsReplayUser), os.Getenv(config.EnvNatsReplayPassword)
	if (principal != config.NatsReplayRequester && principal != config.NatsReplayResolver) ||
		!cfg.Auth.AreaLogins || !config.IsNatsLoginOf(user, principal) || password == "" {
		return nil, errors.New("failed-event replay requires its dedicated broker credentials")
	}
	opts := []nats.Option{nats.UserInfo(user, password), nats.CustomInboxPrefix(InboxPrefix(principal)), nats.MaxReconnects(-1)}
	tls, err := cfg.TLSConfig(cfg.Hostname)
	if err != nil {
		return nil, err
	}
	if tls != nil {
		opts = append(opts, nats.Secure(tls))
	}
	// Replay has its own credentials and request lifetime. Keep its v1.18
	// reconnect behavior: an isolated replay failure must not trip shared
	// liveness and restart a service whose main connection is healthy.
	conn, err := nats.Connect(nmgr.NatsUrl(), opts...)
	if err != nil {
		return nil, err
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &NatsManager{Microservice: nmgr.Microservice, nc: conn, js: js}, nil
}

type recoveryReaderBinding struct {
	sub        *nats.Subscription
	generation time.Time
}

func (r *natsReader) tracksRecoverySource() bool {
	return (r.suffix == streams.InboundEvents || r.suffix == streams.IntegrationUplinks) &&
		r.nmgr.Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay
}

func (r *natsReader) readStreamGeneration(ctx context.Context) (time.Time, error) {
	request, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := r.nmgr.js.StreamInfo(r.stream, nats.Context(request))
	if err != nil {
		return time.Time{}, err
	}
	if info.Created.IsZero() {
		return time.Time{}, errors.New("broker did not supply a stream generation")
	}
	return info.Created, nil
}

// confirmRecoveryGeneration keeps a successfully fetched batch in flight while
// its metadata lookup is unavailable. No source gets authority until a fresh
// broker observation agrees with the generation captured at bind time.
func confirmRecoveryGeneration(ctx context.Context, generation time.Time,
	read func(context.Context) (time.Time, error), progress func()) bool {
	for ctx.Err() == nil {
		current, err := read(ctx)
		if err == nil {
			return current.Equal(generation)
		}
		if errors.Is(err, nats.ErrStreamNotFound) || ctx.Err() != nil {
			return false
		}
		progress()
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return false
}

// ReplaySource binds a source's original sequence and member to its stream generation.
func ReplaySource(msg Message, suffix string) string {
	if msg.IsSplitCopy() {
		source := msg.Headers[HeaderReplaySource]
		route, valid := ReplaySourceRoute(source)
		if valid && route == suffix {
			return source
		}
		return ""
	}
	if msg.StreamGeneration.IsZero() || msg.StreamSeq == 0 {
		return ""
	}
	seq, member, split := msg.SourceCoordinate()
	if !split {
		seq = msg.StreamSeq
	}
	return fmt.Sprintf("%s:%s:%s:%s", suffix, strconv.FormatInt(msg.StreamGeneration.UnixNano(), 36),
		strconv.FormatUint(seq, 36), strconv.FormatUint(uint64(member), 36))
}

func ReplaySourceRoute(source string) (string, bool) {
	parts := strings.Split(source, ":")
	if len(parts) != 4 || (parts[0] != streams.InboundEvents && parts[0] != streams.IntegrationUplinks) {
		return "", false
	}
	for i, s := range parts[1:] {
		v, err := strconv.ParseUint(s, 36, 64)
		if err != nil || (i < 2 && v == 0) {
			return "", false
		}
	}
	return parts[0], true
}

// ReplaySourcePosition identifies the broker generation and original sequence of a source.
func ReplaySourcePosition(source string) (route string, generation int64, sequence uint64, ok bool) {
	route, ok = ReplaySourceRoute(source)
	if !ok {
		return "", 0, 0, false
	}
	parts := strings.Split(source, ":")
	generation, err := strconv.ParseInt(parts[1], 36, 64)
	if err != nil || generation <= 0 {
		return "", 0, 0, false
	}
	sequence, err = strconv.ParseUint(parts[2], 36, 64)
	return route, generation, sequence, err == nil
}

// ReplaySourceHead is a broker observation of arrivals through LastSequence.
type ReplaySourceHead struct {
	Route        string
	Generation   int64
	LastSequence uint64
}

func (nmgr *NatsManager) ReplaySourceHeads(ctx context.Context) ([]ReplaySourceHead, error) {
	if nmgr == nil || nmgr.js == nil {
		return nil, errors.New("the broker connection is not available")
	}
	var heads []ReplaySourceHead
	config := nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.ShardGroups
	for _, route := range []string{streams.InboundEvents, streams.IntegrationUplinks} {
		groups := 1
		if config != nil && slices.Contains(config.Suffixes, route) {
			groups = config.Count
		}
		for group := range groups {
			info, err := nmgr.js.StreamInfo(StreamName(nmgr.Microservice.InstanceId, GroupSuffix(route, group)), nats.Context(ctx))
			if errors.Is(err, nats.ErrStreamNotFound) && route == streams.IntegrationUplinks {
				continue
			}
			if err != nil {
				return nil, err
			}
			if info.Created.IsZero() {
				return nil, errors.New("broker did not supply a stream generation")
			}
			heads = append(heads, ReplaySourceHead{Route: route, Generation: info.Created.UnixNano(), LastSequence: info.State.LastSeq})
		}
	}
	return heads, nil
}

// ReadFailedArchive reads the exact record, including holes in the retained sequence.
func (nmgr *NatsManager) ReadFailedArchive(ctx context.Context, seq uint64) (StoredMessage, error) {
	if nmgr == nil || nmgr.js == nil {
		return StoredMessage{}, errors.New("the broker connection is not available")
	}
	raw, err := nmgr.js.GetMsg(StreamName(nmgr.Microservice.InstanceId, streams.FailedEvents), seq, nats.Context(ctx))
	if err != nil {
		return StoredMessage{}, err
	}
	return StoredMessage{
		Sequence: raw.Sequence, Subject: raw.Subject, Time: raw.Time, Value: raw.Data,
		Headers: map[string]string{HeaderReplaySource: raw.Header.Get(HeaderReplaySource)},
	}, nil
}
