// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"math"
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
