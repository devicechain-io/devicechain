// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

// MQTT5SessionLease is the local serving window after a broker-confirmed membership
// update. The broker retains the member for longer, including a lost ACK or partition.
const MQTT5SessionLease = 2 * time.Second

func MQTT5MemberSubject(instance, member string) string {
	return "$KV." + LockBucketName(instance) + ".mqtt5-member." + member
}

func MQTT5OwnerSubject(instance string) string {
	return "$KV." + LockBucketName(instance) + ".mqtt5-owner"
}

func MQTT5ControlSubject(instance, member string) string {
	return controlSubjectRoot + instance + ".mqtt5-session." + member
}

func MQTT5ControlReply(instance, reply string) string {
	return controlSubjectRoot + instance + ".mqtt5-session-reply." + reply
}

func MQTT5SessionKickSubject(instance string) string {
	return controlSubjectRoot + instance + ".session-kick-preview"
}

func MQTT5SessionKickInbox(instance, token string) string {
	return controlSubjectRoot + instance + ".session-kick-preview-reply." + token
}

func MQTT5PresenceSubject(instance string) string {
	return controlSubjectRoot + instance + ".mqtt5-presence"
}

// MQTT5Presence reports the lifecycle of an authenticated live Preview session.
type MQTT5Presence struct {
	ClientID string    `json:"clientId"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitempty"`
}

// MQTT5ReplicaSessions is the bounded snapshot of one listener's live device connections.
type MQTT5ReplicaSessions struct {
	OK        bool                 `json:"ok"`
	Kicked    int                  `json:"kicked,omitempty"`
	Live      map[string]time.Time `json:"live,omitempty"`
	OwnsLease bool                 `json:"ownsLease,omitempty"`
}

// MQTT5ReplicaControl is used by event-sources for revocation and broker presence.
type MQTT5ReplicaControl struct {
	Kick      *SessionKickRequest `json:"kick,omitempty"`
	Inventory bool                `json:"inventory,omitempty"`
	Evict     string              `json:"evict,omitempty"` // broker-compatible, hashed client ID
	// Owner is the plain client id of the device whose session Evict names. The digest alone
	// is eight characters and two devices' ids can share one, so a replica ends a session only
	// when its full client id is one of Owner's discriminated ids (DiscriminatedSessionOf), the
	// check the broker store makes on the id its record carries.
	Owner string `json:"owner,omitempty"`
}

func (r MQTT5ReplicaControl) Valid() bool {
	switch {
	case r.Inventory:
		return r.Kick == nil && r.Evict == "" && r.Owner == ""
	case r.Kick != nil:
		return r.Evict == "" && r.Owner == "" && ValidateSessionKick(*r.Kick) == nil
	default:
		// The hash is an internal subject-safe device session identifier. An eviction with no
		// owner is refused: the digest cannot tell two devices' sessions apart.
		return len(r.Evict) > 0 && len(r.Evict) <= 64 && !strings.ContainsAny(r.Evict, ".*> /") &&
			r.Owner != "" && len(r.Owner) <= 1024
	}
}

// CheckMQTT5ControlStore checks that the lock bucket retains live ownership and
// membership records through transient broker failures.
func CheckMQTT5ControlStore(info *nats.StreamInfo) error {
	if info.Config.MaxAge < 5*MQTT5SessionLease || info.Config.Discard != nats.DiscardNew ||
		info.Config.DiscardNewPerSubject || info.Config.Storage != nats.FileStorage {
		return errors.New("MQTT 5 needs a durable discard-new control bucket with a lease margin")
	}
	return nil
}

// VisitMQTT5Replicas asks every member known to the stream leader. Missing replies
// leave the result incomplete unless the sole serving lease holder confirmed it.
func VisitMQTT5Replicas(ctx context.Context, nc *nats.Conn, instance string, request MQTT5ReplicaControl, visit func(MQTT5ReplicaSessions)) error {
	js, err := nc.JetStream()
	if err != nil {
		return err
	}
	info, err := js.StreamInfo(KvStreamName(LockBucketName(instance)), nats.Context(ctx),
		&nats.StreamInfoRequest{SubjectsFilter: MQTT5MemberSubject(instance, "*")})
	if err != nil {
		return fmt.Errorf("listing MQTT 5 replicas: %w", err)
	}
	if err := CheckMQTT5ControlStore(info); err != nil {
		return err
	}
	prefix := MQTT5MemberSubject(instance, "")
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	type result struct {
		reply MQTT5ReplicaSessions
		err   error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replies := make(chan result, len(info.State.Subjects))
	var failures, missing error
	requested := 0
	for subject := range info.State.Subjects {
		member, ok := strings.CutPrefix(subject, prefix)
		if !ok || member == "" || strings.ContainsAny(member, ".*> ") {
			failures = errors.Join(failures, errors.New("invalid MQTT 5 membership record"))
			continue
		}
		requested++
		go func() {
			reply, err := requestMQTT5Replica(ctx, nc, instance, member, body)
			replies <- result{reply: reply, err: err}
		}()
	}
	confirmedLease := false
	for range requested {
		res := <-replies
		if res.err != nil {
			if errors.Is(res.err, context.DeadlineExceeded) || errors.Is(res.err, nats.ErrTimeout) || errors.Is(res.err, nats.ErrNoResponders) {
				missing = errors.Join(missing, res.err)
			} else {
				failures = errors.Join(failures, res.err)
			}
			continue
		}
		confirmedLease = confirmedLease || res.reply.OwnsLease
		visit(res.reply)
		if request.Evict != "" && res.reply.OwnsLease {
			// The sole serving replica completed the eviction. The caller
			// needs the rest of its deadline to record the replacement slot.
			return failures
		}
	}
	if confirmedLease {
		return failures
	}
	return errors.Join(failures, missing)
}

func requestMQTT5Replica(ctx context.Context, nc *nats.Conn, instance, member string, body []byte) (MQTT5ReplicaSessions, error) {
	var reply MQTT5ReplicaSessions
	msg, err := previewRequest(ctx, nc, MQTT5ControlSubject(instance, member), MQTT5ControlReply(instance, rand.Text()), body)
	if err != nil {
		return reply, fmt.Errorf("MQTT 5 replica did not confirm: %w", err)
	}
	if json.Unmarshal(msg.Data, &reply) != nil || !reply.OK {
		return reply, errors.New("MQTT 5 replica declined the session request")
	}
	return reply, nil
}

func previewRequest(ctx context.Context, nc *nats.Conn, subject, replySubject string, body []byte) (*nats.Msg, error) {
	//subconfirm:ok the request below goes out on this same connection, so the server reads
	// SUB before PUB and the reply cannot arrive before the subscription exists
	sub, err := nc.SubscribeSync(replySubject)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := sub.AutoUnsubscribe(1); err != nil {
		return nil, err
	}
	// The ordered SUB and PUB are on the same connection.
	if err := nc.PublishRequest(subject, replySubject, body); err != nil {
		return nil, err
	}
	return sub.NextMsgWithContext(ctx)
}
