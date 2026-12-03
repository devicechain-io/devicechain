// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
)

const (
	HeaderReplaySource = "Dc-Recovery-Source"
	HeaderReplayMeta   = "Dc-Recovery-Meta"
)

func ReplayResolveSubject(instance string) string { return instance + ".internal.event-replay.resolve" }

// ReplaySource binds a source's original sequence and member to its stream generation.
func ReplaySource(msg Message, suffix string, generation time.Time) string {
	if generation.IsZero() || msg.StreamSeq == 0 {
		return ""
	}
	seq, member, split := msg.SourceCoordinate()
	if !split {
		seq = msg.StreamSeq
	}
	return fmt.Sprintf("%s:%s:%s:%s", suffix, strconv.FormatInt(generation.UnixNano(), 36),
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

func (nmgr *NatsManager) StreamGeneration(ctx context.Context, suffix string) (time.Time, error) {
	if nmgr == nil || nmgr.js == nil {
		return time.Time{}, errors.New("the broker connection is not available")
	}
	info, err := nmgr.js.StreamInfo(StreamName(nmgr.Microservice.InstanceId, suffix), nats.Context(ctx))
	if err != nil {
		return time.Time{}, err
	}
	return info.Created, nil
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
