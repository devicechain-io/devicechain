// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package outcomeobserve reads retained evidence for reviewed outcome targets.
package outcomeobserve

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/eventidentity/eventid"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/transport"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

var (
	ErrIncomplete = errors.New("incomplete resolved event read")
	// ErrOversized: the interval holds more than one read takes, and it only grows.
	ErrOversized = errors.New("too many resolved events for one read")
	ErrEvicted   = errors.New("resolved event start evicted")
	ErrRecreated = errors.New("resolved event stream recreated")
	ErrRouting   = errors.New("resolved event route changed")
)

type Metric struct {
	Name       string
	Classifier uint64
}

type Target struct {
	Incarnation, UnitGeneration uint64
	Profile                     string
	Metrics                     []Metric
}

type Position = outcome.Position

type Observation struct {
	Position
	resolvedevent.ResolvedMeasurementEntry
	Device, Profile, Source, Principal string
	Incarnation, UnitGeneration        uint64
	EventID                            []byte
	Member                             uint32
	Entry                              int
	At, Received                       time.Time
}

// Read pins the current head without replay on a zero position. Otherwise
// it returns (after, head] in broker order. Targets are keyed by device token.
func Read(ctx context.Context, broker *messaging.NatsManager, incarnation rdb.TenantIncarnation, targets map[string]Target, after Position) ([]Observation, Position, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.ValidateToken(tenant) != nil || !incarnation.Known {
		return nil, after, ErrRouting
	}
	if broker == nil || broker.Conn() == nil || !broker.Conn().IsConnected() {
		return nil, after, ErrIncomplete
	}
	group, err := broker.TenantShardGroup(tenant, streams.ResolvedEvents)
	if err != nil {
		return nil, after, ErrRouting
	}
	instance := broker.Microservice.InstanceId
	suffix := messaging.GroupSuffix(streams.ResolvedEvents, group)
	subject := messaging.TenantSubjectFilter(instance, tenant, suffix)
	initial := after == (Position{})
	if !initial && (after.Subject != subject || !after.Epoch.Equal(incarnation.Epoch)) {
		return nil, after, ErrRouting
	}
	js, err := jetstream.New(broker.Conn())
	if err != nil {
		return nil, after, ErrIncomplete
	}
	name := messaging.StreamName(instance, suffix)
	stream, err := js.Stream(ctx, name)
	if err != nil {
		return nil, after, ErrIncomplete
	}
	info := stream.CachedInfo()
	head := Position{Subject: subject, Epoch: incarnation.Epoch, Generation: info.Created, Sequence: info.State.LastSeq}
	check := func(info *jetstream.StreamInfo) error {
		current, err := broker.TenantShardGroup(tenant, streams.ResolvedEvents)
		if err != nil || current != group || info.Config.Name != name ||
			!slices.Equal(info.Config.Subjects, messaging.StreamSubjects(instance, suffix)) {
			return ErrRouting
		}
		s := info.State
		if info.Created.IsZero() || !info.Created.Equal(head.Generation) || s.LastSeq < head.Sequence ||
			!initial && (!head.Generation.Equal(after.Generation) || head.Sequence < after.Sequence) {
			return ErrRecreated
		}
		if !initial && s.FirstSeq > 0 && after.Sequence < s.FirstSeq-1 {
			return ErrEvicted
		}
		// A subject-filtered get cannot distinguish a deleted event from
		// another tenant's sequence. Refuse holes conservatively.
		if ctx.Err() != nil || s.Lost != nil || s.NumDeleted != 0 {
			return ErrIncomplete
		}
		return nil
	}
	if err := check(info); err != nil {
		return nil, after, err
	}
	if initial {
		return nil, head, nil
	}
	var out []Observation
	remaining := 8 << 20
	for seq, count := after.Sequence, 0; seq < head.Sequence; count++ {
		msg, err := stream.GetMsg(ctx, seq+1, jetstream.WithGetMsgSubject(subject))
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			// DIRECT.GET may hit a lagging replica. Confirm an empty
			// tail with the leader before advancing through it.
			leader, err := broker.Conn().JetStream()
			if err != nil {
				return nil, after, ErrIncomplete
			}
			last, err := leader.GetLastMsg(name, subject, nats.Context(ctx))
			if errors.Is(err, nats.ErrMsgNotFound) || err == nil && last.Subject == subject && last.Sequence <= seq {
				break
			}
			return nil, after, ErrIncomplete
		}
		if err != nil || msg.Subject != subject || msg.Sequence <= seq {
			return nil, after, ErrIncomplete
		}
		if msg.Sequence > head.Sequence {
			break
		}
		remaining -= (&nats.Msg{Subject: subject, Header: msg.Header, Data: msg.Data}).Size()
		if count >= 10000 || remaining < 0 {
			return nil, after, ErrOversized
		}
		seq = msg.Sequence
		pos := head
		pos.Sequence = seq
		if eventenvelope.Marked(msg.Header) {
			r, err := eventenvelope.Parse(msg.Data)
			if err != nil || r.VerifyTenant(tenant) != nil || r.Header().Kind != eventenvelope.KindResolved {
				return nil, after, ErrIncomplete
			}
			for i := range r.Len() {
				e, err := resolvedevent.UnmarshalEnvelopeMember(r, i)
				if err != nil || !collect(ctx, tenant, targets, pos, r.Index(i), e, &out) {
					return nil, after, stopped(out)
				}
			}
		} else {
			e, err := resolvedevent.UnmarshalResolvedEvent(msg.Data)
			if err != nil || msg.Header.Get(eventenvelope.HeaderName) != "" || !collect(ctx, tenant, targets, pos, 0, e, &out) {
				return nil, after, stopped(out)
			}
		}
	}
	info, err = stream.Info(ctx)
	if err != nil {
		return nil, after, ErrIncomplete
	}
	if err := check(info); err != nil {
		return nil, after, err
	}
	return out, head, nil
}

const maxObservations = 32768

func stopped(out []Observation) error {
	if len(out) >= maxObservations {
		return ErrOversized
	}
	return ErrIncomplete
}

// currentUnit matches the reading to the physical unit the target is pinned to. An
// ordinary MQTT connection never marks its unit, so an unmarked reading belongs to
// the original unit. It never counts for a device that was replaced: its generation is
// the replacement's journal ID. A pending replacement is refused by OutcomeFacts.
func currentUnit(e *resolvedevent.ResolvedEvent, generation uint64) bool {
	if e.UnitGeneration == nil {
		return generation == 0
	}
	return *e.UnitGeneration == generation
}

// fromDevice accepts a reading whose message carried the device's own credential, or
// one from a connection this platform authenticated as the device. Sparkplug and LwM2M
// share the second kind but always stamp a minted source, so the source tells them
// apart. The resolver records no principal ID for that kind.
func fromDevice(e *resolvedevent.ResolvedEvent) bool {
	if e.SenderPrincipalKind == nil {
		return false
	}
	switch *e.SenderPrincipalKind {
	case resolvedevent.PrincipalKind_DEVICE_DIRECT:
		return e.SenderPrincipalId == e.SourceDeviceToken
	case resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED:
		return e.SenderPrincipalId == "" && e.Source != "" && !transport.IsMinted(transport.Of(e.Source))
	}
	return false
}

func collect(ctx context.Context, tenant string, targets map[string]Target, pos Position, member uint32, e *resolvedevent.ResolvedEvent, out *[]Observation) bool {
	if ctx.Err() != nil {
		return false
	}
	p, ok := e.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	target, found := targets[e.SourceDeviceToken]
	if !ok || !found || e.SourceDeviceDisabled || e.DeviceIncarnation == 0 || e.DeviceIncarnation != target.Incarnation ||
		!currentUnit(e, target.UnitGeneration) || !fromDevice(e) ||
		e.ProfileVersionToken == "" || e.ProfileVersionToken != target.Profile {
		return true
	}
	id, err := eventid.OfResolved(tenant, e)
	if err != nil {
		return false
	}
	for i, sample := range p.Entries {
		for _, m := range sample.Entries {
			if m.Derived || m.Classifier == nil || m.DataType == nil ||
				(*m.DataType != string(model.MetricInt) && *m.DataType != string(model.MetricDouble)) {
				continue
			}
			metric := Metric{m.Name, *m.Classifier}
			if !slices.Contains(target.Metrics, metric) {
				continue
			}
			if len(*out) >= maxObservations {
				return false
			}
			*out = append(*out, Observation{
				Position: pos, ResolvedMeasurementEntry: m, Device: e.SourceDeviceToken,
				Profile: e.ProfileVersionToken, Source: e.Source, Principal: e.SenderPrincipalId,
				Incarnation: e.DeviceIncarnation, UnitGeneration: target.UnitGeneration,
				EventID: id, Member: member, Entry: i, At: sample.OccurredTime, Received: e.ProcessedTime,
			})
		}
	}
	return true
}
