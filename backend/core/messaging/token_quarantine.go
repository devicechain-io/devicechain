// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

// TokenReuseWindow follows the longest path from capture to resolution. Inbound
// may be renewed once when a retrying envelope member is published on its own.
// Decoder input and forwarded device reports follow their own downstream streams.
func (nmgr *NatsManager) TokenReuseWindow(ctx context.Context, _ string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	capture, err := nmgr.tokenReuseAge(ctx, streams.DeviceEventsCapture)
	if err != nil {
		return 0, err
	}
	inbound, err := nmgr.tokenReuseAge(ctx, streams.InboundEvents)
	if err != nil {
		return 0, err
	}
	uplinks, err := nmgr.tokenReuseAge(ctx, streams.IntegrationUplinks)
	if err != nil {
		return 0, err
	}
	reports, err := nmgr.tokenReuseAge(ctx, streams.DeviceReports)
	if err != nil {
		return 0, err
	}
	if inbound > time.Duration(math.MaxInt64)/2 {
		return 0, errors.New("inbound retention exceeds the supported token reuse window")
	}
	afterCapture := max(2*inbound, uplinks, reports)
	if afterCapture > time.Duration(math.MaxInt64)-capture {
		return 0, errors.New("combined stream retention exceeds the supported token reuse window")
	}
	return capture + afterCapture, nil
}

// Include every currently enabled shard. A tenant might have just moved, and a
// live retention override on its prior stream can still govern queued input.
func (nmgr *NatsManager) tokenReuseAge(ctx context.Context, suffix string) (time.Duration, error) {
	if nmgr.js == nil {
		return 0, errors.New("JetStream is unavailable")
	}
	shards := 1
	if sharding := nmgr.streamSharding(); sharding.selects(suffix) {
		shards = sharding.cfg.Count
	}
	var age time.Duration
	for group := 0; group < shards; group++ {
		name := StreamName(nmgr.Microservice.InstanceId, GroupSuffix(suffix, group))
		info, err := nmgr.js.StreamInfo(name, nats.Context(ctx))
		if err != nil {
			return 0, err
		}
		if info.Config.MaxAge <= 0 {
			return 0, fmt.Errorf("stream %s has no age bound", name)
		}
		age = max(age, info.Config.MaxAge)
	}
	return age, nil
}

// TokenReuseMQTTBarrier captures the store leader's last sequence and the
// stream creation time. A replacement stream cannot attest to the old cut.
func (nmgr *NatsManager) TokenReuseMQTTBarrier(ctx context.Context) (uint64, time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := nmgr.tokenReuseMqttStore(ctx)
	if err != nil {
		return 0, time.Time{}, err
	}
	return info.State.LastSeq, info.Created.Truncate(time.Microsecond), nil
}

func (nmgr *NatsManager) tokenReuseMqttStore(ctx context.Context) (*nats.StreamInfo, error) {
	if nmgr.js == nil {
		return nil, errors.New("JetStream is unavailable")
	}
	info, err := nmgr.readMqttStore(ctx)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, fmt.Errorf("stream %s is unavailable", MqttMessageStore)
	}
	if why := unsettledGroup(info.Cluster, max(info.Config.Replicas, 1), true); why != "" {
		return nil, fmt.Errorf("stream %s cannot confirm its sequence: %s", MqttMessageStore, why)
	}
	return info, nil
}

// TokenReuseMQTTDrained checks only this token's subjects. A message still
// retained for an unrelated MQTT subscriber is safe once the platform forwarder
// has acknowledged it. For a sparse subject, the leader can confirm that there
// is no message above the forwarder's ack floor and through the cut.
func (nmgr *NatsManager) TokenReuseMQTTDrained(ctx context.Context, tenant, token string, sequence uint64, epoch time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	before, err := nmgr.tokenReuseMqttStore(ctx)
	if err != nil {
		return false, err
	}
	if !before.Created.Truncate(time.Microsecond).Equal(epoch) || before.State.LastSeq < sequence {
		return false, nil
	}
	instance := nmgr.Microservice.InstanceId
	for _, d := range MqttFailClosedDurables(instance) {
		var floor uint64
		info, err := nmgr.js.ConsumerInfo(MqttMessageStore, d.Name, nats.Context(ctx))
		switch {
		case err == nil:
			floor = info.AckFloor.Stream
		case !errors.Is(err, nats.ErrConsumerNotFound):
			return false, err
		}
		if floor >= sequence {
			continue
		}
		var subjects []string
		switch d.Kind {
		case MqttFailClosedEvents:
			subjects = []string{
				DeviceEventsSubject(instance, tenant, token),
				DeviceUplinkSubject(instance, tenant, token),
				GatewayEventsSubject(instance, tenant, "*", token),
				GatewayEventsSubject(instance, tenant, token, "*"),
			}
		case MqttFailClosedResponses:
			subjects = []string{DeviceScopedSubject(instance, tenant, SubjectCommandResponses, token)}
		case MqttFailClosedReports:
			subjects = []string{DeviceScopedSubject(instance, tenant, SubjectDeviceReports, token)}
		}
		for _, subject := range subjects {
			seq, found, err := nmgr.mqttStoreNextSeq(ctx, floor+1, mqttMsgsSubjectPrefix+subject)
			if err != nil || (found && seq <= sequence) {
				return false, err
			}
		}
	}
	after, err := nmgr.tokenReuseMqttStore(ctx)
	return err == nil && after.Created.Truncate(time.Microsecond).Equal(epoch) && after.State.LastSeq >= sequence &&
		((before.Cluster == nil && after.Cluster == nil) || sameLeader(before.Cluster, after.Cluster)), err
}

// TokenReuseDrainStages are the streams a deleted device's messages can still be queued in,
// in the order they flow: capture forwards into the uplink and report streams and into inbound,
// an uplink is resolved through inbound, and inbound may publish a retrying envelope member to
// itself once (the 2x in TokenReuseWindow). A stage's cut is taken only after every earlier
// stage has drained past its own, so a copy an earlier stage forwarded is already inside it.
var TokenReuseDrainStages = [][]string{
	{streams.DeviceEventsCapture},
	{streams.IntegrationUplinks, streams.DeviceReports},
	{streams.InboundEvents},
	{streams.InboundEvents},
}

// ErrTokenReuseCutReplaced is a cut taken on a stream that has since been replaced: its
// sequences no longer describe the stream, so the stage must be cut again.
var ErrTokenReuseCutReplaced = errors.New("a stream was replaced after its token reuse cut")

// TokenReuseCut is where one stage's streams stood when it was cut: per physical stream (every
// shard group), its last sequence and its creation time.
type TokenReuseCut map[string]TokenReuseStreamCut

// TokenReuseStreamCut is one physical stream's position in a TokenReuseCut.
type TokenReuseStreamCut struct {
	Suffix  string
	Group   int
	LastSeq uint64
	Created time.Time
}

// TokenReuseStageCut records where every physical stream of stage stands now.
func (nmgr *NatsManager) TokenReuseStageCut(ctx context.Context, stage int) (TokenReuseCut, error) {
	if stage < 0 || stage >= len(TokenReuseDrainStages) {
		return nil, fmt.Errorf("token reuse drain stage %d does not exist", stage)
	}
	if nmgr.js == nil {
		return nil, errors.New("JetStream is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cut := TokenReuseCut{}
	for _, suffix := range TokenReuseDrainStages[stage] {
		for group := 0; group < nmgr.tokenReuseShards(suffix); group++ {
			name := StreamName(nmgr.Microservice.InstanceId, GroupSuffix(suffix, group))
			info, err := nmgr.js.StreamInfo(name, nats.Context(ctx))
			if err != nil {
				return nil, err
			}
			cut[name] = TokenReuseStreamCut{Suffix: suffix, Group: group, LastSeq: info.State.LastSeq,
				Created: info.Created.Truncate(time.Microsecond)}
		}
	}
	return cut, nil
}

// TokenReuseStageDrained reports whether nothing at or below a cut is still waiting in its
// stream: the stream no longer holds it, or every declared durable reader of the stream has
// acknowledged through it. It is a proof or nothing: a reader that cannot be read, or a stream
// with no reader to read, answers false. A declared reader whose durable does not exist is passed
// over only beside another reader whose durable does: an area that is not deployed reads nothing,
// and one deployed later meets the incarnation checks that refuse a deleted device's messages.
func (nmgr *NatsManager) TokenReuseStageDrained(ctx context.Context, cut TokenReuseCut) (bool, error) {
	if nmgr.js == nil {
		return false, errors.New("JetStream is unavailable")
	}
	if len(cut) == 0 {
		return false, errors.New("an empty token reuse cut proves nothing")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	instance := nmgr.Microservice.InstanceId
	for name, at := range cut {
		info, err := nmgr.js.StreamInfo(name, nats.Context(ctx))
		if err != nil {
			return false, err
		}
		if !info.Created.Truncate(time.Microsecond).Equal(at.Created) || info.State.LastSeq < at.LastSeq {
			return false, ErrTokenReuseCutReplaced
		}
		if at.LastSeq == 0 || info.State.FirstSeq > at.LastSeq {
			continue
		}
		readers := 0
		for _, reader := range streams.ReadersOf(at.Suffix) {
			for _, durable := range tokenReuseDurables(instance, at.Suffix, at.Group, reader) {
				ci, err := nmgr.js.ConsumerInfo(name, durable, nats.Context(ctx))
				if errors.Is(err, nats.ErrConsumerNotFound) {
					continue
				}
				if err != nil {
					return false, err
				}
				readers++
				if ci.AckFloor.Stream < at.LastSeq {
					return false, nil
				}
			}
		}
		if readers == 0 {
			return false, nil
		}
	}
	return true, nil
}

func (nmgr *NatsManager) tokenReuseShards(suffix string) int {
	if sharding := nmgr.streamSharding(); sharding.selects(suffix) {
		return sharding.cfg.Count
	}
	return 1
}

// tokenReuseDurables are the durables a reader keeps on one shard group of a stream, named as
// the shard grants name them (natsauth.groupGrant).
func tokenReuseDurables(instance, suffix string, group int, reader streams.Reader) []string {
	declared := DeclaredDurables(instance, suffix, reader)
	if group == 0 {
		return declared
	}
	base, grouped := DurableName(instance, reader.Area, suffix), DurableName(instance, reader.Area, GroupSuffix(suffix, group))
	out := make([]string, 0, len(declared))
	for _, durable := range declared {
		out = append(out, grouped+strings.TrimPrefix(durable, base))
	}
	return out
}
