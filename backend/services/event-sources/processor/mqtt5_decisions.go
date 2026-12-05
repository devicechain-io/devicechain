// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
)

const mqtt5ForwardDecision = "forward"

const (
	decisionSource    = "Dc-Source"
	decisionSweepPage = 256
)

type mqtt5Disposition string

func (d mqtt5Disposition) Error() string { return string(d) }

// MQTT5Decisions stores one route choice per source record across the two downstream streams.
type MQTT5Decisions struct {
	js       nats.JetStreamContext
	instance string
	replicas int
}

func NewMQTT5Decisions(js nats.JetStreamContext, instance string, replicas int) *MQTT5Decisions {
	return &MQTT5Decisions{js: js, instance: instance, replicas: replicas}
}

func (d *MQTT5Decisions) ensure(ctx context.Context) error {
	return messaging.EnsureMQTT5DecisionStream(ctx, d.js, d.instance, d.replicas)
}

func (d *MQTT5Decisions) subject(id string) string {
	return fmt.Sprintf("%s%x", messaging.MQTT5DecisionRoot(d.instance), sha256.Sum256([]byte(id)))
}

func (d *MQTT5Decisions) read(ctx context.Context, id string) (*nats.RawStreamMsg, error) {
	stored, err := d.js.GetLastMsg(messaging.MQTT5DecisionStream(d.instance), d.subject(id), nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return nil, nil
	}
	return stored, err
}

func (d *MQTT5Decisions) choice(ctx context.Context, id string) (string, error) {
	if d == nil {
		return "", nil
	}
	stored, err := d.read(ctx, id)
	if err != nil || stored == nil {
		return "", err
	}
	return string(stored.Data), nil
}

func (d *MQTT5Decisions) choose(ctx context.Context, record messaging.Message, want string) (string, error) {
	if d == nil {
		return want, nil
	}
	if record.DedupID == "" || record.StreamSeq == 0 || record.AppendTime.IsZero() {
		return "", errHandoffMetadata
	}
	stream := messaging.MQTT5DecisionStream(d.instance)
	msg := nats.NewMsg(d.subject(record.DedupID))
	msg.Data = []byte(want)
	msg.Header.Set(decisionSource, fmt.Sprintf("%d:%d", record.StreamSeq, record.AppendTime.UnixNano()))
	_, err := d.js.PublishMsg(msg, nats.Context(ctx), nats.ExpectStream(stream), nats.ExpectLastSequencePerSubject(0))
	if err != nil {
		choice, readErr := d.choice(ctx, record.DedupID)
		if readErr != nil || choice == "" {
			return "", errors.Join(err, readErr)
		}
		want = choice
	}
	// A writer that resumed after the ACK and ledger cleanup may have created a new choice.
	// Verify the original source still exists after claiming before acting on that choice.
	source, err := d.js.GetMsg(messaging.MQTT5QueueStream(d.instance, messaging.MQTT5LaneEvents), record.StreamSeq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) || errors.Is(err, nats.ErrStreamNotFound) || (err == nil && !source.Time.Equal(record.AppendTime)) {
		return "", errHandoffRecreated
	}
	if err != nil {
		return "", err
	}
	return want, nil
}

// Complete discards a choice after the source ACK has been confirmed. A successful downstream
// write followed by a failed ACK retains the choice for the next reader.
func (d *MQTT5Decisions) Complete(ctx context.Context, id string, sourceSequence uint64) error {
	_, err := d.js.GetMsg(messaging.MQTT5QueueStream(d.instance, messaging.MQTT5LaneEvents), sourceSequence, nats.Context(ctx))
	if !errors.Is(err, nats.ErrMsgNotFound) {
		return err
	}
	stored, err := d.read(ctx, id)
	if err != nil || stored == nil {
		return err
	}
	return d.js.DeleteMsg(messaging.MQTT5DecisionStream(d.instance), stored.Sequence, nats.Context(ctx))
}

type decisionSweep struct {
	epoch  time.Time
	next   uint64
	legacy *legacyDecisionSweep
}

type legacyDecisionSweep struct {
	orphans map[string]uint64
	epoch   time.Time
	from    uint64
	last    uint64
}

// reclaim scans a bounded page regardless of whether the queue is being drained or
// appended to. Only the queue leader's authoritative absence permits deletion.
func (d *MQTT5Decisions) reclaim(ctx context.Context, nc *nats.Conn, sweep *decisionSweep) error {
	stream := messaging.MQTT5DecisionStream(d.instance)
	info, err := d.js.StreamInfo(stream, nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		return nil
	}
	if err != nil || info.State.Msgs == 0 {
		return err
	}
	if !sweep.epoch.Equal(info.Created) {
		*sweep = decisionSweep{epoch: info.Created}
	}
	start := max(sweep.next, info.State.FirstSeq)
	if start > info.State.LastSeq {
		start = info.State.FirstSeq
	}
	lane := messaging.MQTT5LaneEvents
	queue := messaging.MQTT5QueueStream(d.instance, lane)
	var legacy []*nats.RawStreamMsg
	for range decisionSweepPage {
		seq, _, err := nextHandoffRecord(ctx, nc, stream, messaging.MQTT5DecisionRoot(d.instance)+"*", start)
		if err != nil {
			return err
		}
		if seq == 0 || seq > info.State.LastSeq {
			start = info.State.FirstSeq
			break
		}
		start = seq + 1
		choice, err := d.js.GetMsg(stream, seq, nats.Context(ctx))
		if errors.Is(err, nats.ErrMsgNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		ref := choice.Header.Get(decisionSource)
		if ref == "" {
			if sweep.legacy == nil {
				legacy = append(legacy, choice)
			}
			continue
		}
		sequence, timestamp, ok := strings.Cut(ref, ":")
		sourceSeq, seqErr := strconv.ParseUint(sequence, 10, 64)
		appended, timeErr := strconv.ParseInt(timestamp, 10, 64)
		if !ok || seqErr != nil || timeErr != nil || sourceSeq == 0 {
			continue
		}
		source, err := d.js.GetMsg(queue, sourceSeq, nats.Context(ctx))
		if err == nil && source.Time.Equal(time.Unix(0, appended)) {
			continue
		}
		if err != nil && !errors.Is(err, nats.ErrMsgNotFound) && !errors.Is(err, nats.ErrStreamNotFound) {
			return err
		}
		if err := d.deleteChoice(ctx, stream, seq); err != nil {
			return err
		}
	}
	if len(legacy) != 0 {
		sweep.legacy, err = d.beginLegacySweep(ctx, queue, legacy)
		if err != nil {
			return err
		}
	}
	sweep.next = start
	if sweep.legacy != nil {
		done, err := d.reclaimLegacy(ctx, nc, stream, queue, sweep.legacy)
		if done {
			sweep.legacy = nil
		}
		return err
	}
	return nil
}

func (d *MQTT5Decisions) deleteChoice(ctx context.Context, stream string, seq uint64) error {
	err := d.js.DeleteMsg(stream, seq, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return nil // another worker reclaimed it
	}
	return err
}

// Older ledger records have only a hash of the queue incarnation, tenant and sequence.
// Compare the page's legacy keys with a snapshot of the live source range.
func (d *MQTT5Decisions) beginLegacySweep(ctx context.Context, queue string, legacy []*nats.RawStreamMsg) (*legacyDecisionSweep, error) {
	sweep := &legacyDecisionSweep{orphans: make(map[string]uint64, len(legacy)), from: 1}
	for _, record := range legacy {
		sweep.orphans[record.Subject] = record.Sequence
	}
	info, err := d.js.StreamInfo(queue, nats.Context(ctx))
	if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
		return nil, err
	}
	if err == nil && info.State.Msgs != 0 {
		sweep.epoch, sweep.from, sweep.last = info.Created, info.State.FirstSeq, info.State.LastSeq
	}
	return sweep, nil
}

func (d *MQTT5Decisions) reclaimLegacy(ctx context.Context, nc *nats.Conn, stream, queue string, sweep *legacyDecisionSweep) (bool, error) {
	lane := messaging.MQTT5LaneEvents
	for range decisionSweepPage {
		if sweep.from > sweep.last || len(sweep.orphans) == 0 {
			break
		}
		seq, subject, err := nextHandoffRecord(ctx, nc, queue, messaging.MQTT5QueueRoot(d.instance, lane), sweep.from)
		if err != nil {
			return false, err
		}
		if seq == 0 || seq > sweep.last {
			sweep.from = sweep.last + 1
			break
		}
		sweep.from = seq + 1
		subject, _ = messaging.MQTT5QueueOriginal(d.instance, lane, subject)
		tenant, _ := tenantFromSubject(subject)
		id := messaging.MQTT5QueueDedupID(tenant, sweep.epoch, lane, seq)
		delete(sweep.orphans, d.subject(id))
	}
	if sweep.from <= sweep.last && len(sweep.orphans) != 0 {
		return false, nil
	}
	for key, seq := range sweep.orphans {
		if err := d.deleteChoice(ctx, stream, seq); err != nil {
			return false, err
		}
		delete(sweep.orphans, key)
	}
	return true, nil
}

// The leader-side next-by-subject API skips gaps left by deletes without relying
// on a follower's potentially stale direct-get result.
func nextHandoffRecord(ctx context.Context, nc *nats.Conn, stream, filter string, from uint64) (uint64, string, error) {
	body, err := json.Marshal(struct {
		Seq     uint64 `json:"seq"`
		NextFor string `json:"next_by_subj"`
	}{from, filter})
	if err != nil {
		return 0, "", err
	}
	msg, err := nc.RequestWithContext(ctx, "$JS.API.STREAM.MSG.GET."+stream, body)
	if err != nil {
		return 0, "", err
	}
	var reply struct {
		Error   *nats.APIError `json:"error"`
		Message *struct {
			Seq     uint64 `json:"seq"`
			Subject string `json:"subject"`
		} `json:"message"`
	}
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return 0, "", err
	}
	if reply.Error != nil {
		if errors.Is(reply.Error, nats.ErrMsgNotFound) || errors.Is(reply.Error, nats.ErrStreamNotFound) {
			return 0, "", nil
		}
		return 0, "", reply.Error
	}
	if reply.Message == nil || reply.Message.Seq < from || reply.Message.Subject == "" {
		return 0, "", errors.New("invalid MQTT 5 next-record reply")
	}
	return reply.Message.Seq, reply.Message.Subject, nil
}

func (d *MQTT5Decisions) RecordTerminal(ctx context.Context, tenant string, msg messaging.Message, reason error,
	record func(context.Context, string, messaging.Message, error) error,
) error {
	chosen, err := d.choose(ctx, msg, MQTT5DispositionReason(reason))
	if err != nil {
		return err
	}
	if chosen == mqtt5ForwardDecision {
		return errors.New("MQTT 5 event already has a forward decision")
	}
	return record(ctx, tenant, msg, mqtt5Disposition(chosen))
}
