// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nats-io/nkeys"

	"github.com/nats-io/nats.go"
)

// MQTT5FrontendPrincipal names the MQTT 5 Preview listener's broker login. It is not a platform
// area: the listener mounts no instance document, opens no database and mints no service token.
// Its one broker login is the second publisher (after the broker's own MQTT gateway) that may put
// a message on a device subject, which is what makes that login worth naming on its own.
const MQTT5FrontendPrincipal = "mqtt5-frontend"

const (
	mqtt5AuthorizeLeaf = ".mqtt5-authorize"
	mqtt5HealthLeaf    = ".mqtt5-health"
	// The replay-store protocol needs its own routes. A probe answered by a
	// compatible responder must never qualify a mixed CONNECT queue.
	mqtt5DoorVersion = ".v3"
)

// MQTT5AuthorizeSubject is the subject the MQTT 5 listener sends a device's sealed CONNECT on and
// device-management's compatible callout responders answer. It sits under
// controlSubjectRoot, outside every stream's capture space, so no stream can store a request (it
// carries a device's password, sealed) and replay it.
//
// The broker's own callout door ($SYS.REQ.USER.AUTH) cannot be reused: no client may publish on
// it. This is a second door onto the same decision, and only the listener's login may publish on
// it (natsauth.MQTT5FrontendPermissions; no other login's allow-list names it).
func MQTT5AuthorizeSubject(instanceId string) string {
	return controlSubjectRoot + instanceId + mqtt5AuthorizeLeaf + mqtt5DoorVersion
}

// MQTT5HealthSubject has a separate subscription from device CONNECTs.
func MQTT5HealthSubject(instance string) string {
	return controlSubjectRoot + instance + mqtt5HealthLeaf + mqtt5DoorVersion
}

// MQTT5LegacyDoorSubjects keeps the retired, unversioned routes protected in broker ACLs.
func MQTT5LegacyDoorSubjects(instance string) []string {
	root := controlSubjectRoot + instance
	return []string{root + mqtt5AuthorizeLeaf, root + mqtt5HealthLeaf}
}

// MQTT5PublishSubjects lists the enabled live uplink routes. A QoS 1 publish on one is appended to
// the route's Preview work queue instead (MQTT5QueueFor); QoS 0 goes live.
func MQTT5PublishSubjects(instance string, rawUplinks bool) []string {
	var subjects []string
	for _, r := range mqtt5Routes(instance, rawUplinks) {
		subjects = append(subjects, r.pattern)
	}
	return subjects
}

// MQTT5SubscribeSubjects lists enabled live downlink routes.
func MQTT5SubscribeSubjects(instance string) []string {
	return []string{
		DeviceScopedSubject(instance, "*", SubjectDeviceCommands, "*"),
		DeviceScopedSubject(instance, "*", SubjectDeviceDesired, "*"),
		GatewayNoticesSubject(instance, "*", "*"),
		GatewayAcceptsSubject(instance, "*", "*"),
	}
}

// MQTT5DoorWindow bounds the life of a sealed authorization request.
const MQTT5DoorWindow = 4 * time.Second

// MQTT5DoorRequest binds the sealed credentials to a particular requester and inbox.
type MQTT5DoorRequest struct {
	Instance string    `json:"instance"`
	Reply    string    `json:"reply"`
	Deadline time.Time `json:"deadline"`
	Probe    bool      `json:"probe,omitempty"`
	Username string    `json:"username,omitempty"`
	Password []byte    `json:"password,omitempty"`
	ClientID string    `json:"clientId,omitempty"`
	UserNkey string    `json:"userNkey"` // fresh user key also serves as the nonce
}

func (r MQTT5DoorRequest) Valid(instance, reply string, now time.Time) bool {
	prefix := InboxPrefix(MQTT5FrontendPrincipal) + "."
	token, ok := strings.CutPrefix(reply, prefix)
	return r.Instance == instance && r.Reply == reply && ok && token != "" &&
		!strings.ContainsAny(token, ".*> \r\n\t") && nkeys.IsValidPublicUserKey(r.UserNkey) &&
		r.Deadline.After(now) && !r.Deadline.After(now.Add(MQTT5DoorWindow))
}

func MQTT5NonceSubject(instance, nonce string) string {
	return controlSubjectRoot + instance + ".mqtt5-nonce." + nonce
}

func MQTT5ReplayStream(instance string) string { return StreamName(instance, "mqtt5-replay") }

// EnsureMQTT5ReplayStore keeps replay claims apart from ownership and shared locks.
func EnsureMQTT5ReplayStore(ctx context.Context, js nats.JetStreamContext, instance string) error {
	opt := nats.Context(ctx)
	name := MQTT5ReplayStream(instance)
	subject := MQTT5NonceSubject(instance, "*")
	const age = 3 * MQTT5DoorWindow
	const bytes = 2 << 20
	info, err := js.StreamInfo(name, opt)
	if errors.Is(err, nats.ErrStreamNotFound) {
		locks, err := js.StreamInfo(KvStreamName(LockBucketName(instance)), opt)
		if err != nil {
			return err
		}
		if err := CheckMQTT5ControlStore(locks); err != nil {
			return err
		}
		info, err = js.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{subject},
			Storage: nats.FileStorage, Replicas: locks.Config.Replicas, Retention: nats.LimitsPolicy,
			MaxAge: age, MaxBytes: bytes, Discard: nats.DiscardNew, MaxMsgsPerSubject: 1}, opt)
		if errors.Is(err, nats.ErrStreamNameAlreadyInUse) {
			info, err = js.StreamInfo(name, opt)
		}
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	cfg := info.Config
	if cfg.Storage != nats.FileStorage || cfg.Retention != nats.LimitsPolicy || cfg.Discard != nats.DiscardNew ||
		cfg.MaxAge != age || cfg.MaxBytes != bytes || cfg.MaxMsgsPerSubject != 1 ||
		!slices.Equal(cfg.Subjects, []string{subject}) {
		return errors.New("MQTT 5 replay store must retain bounded discard-new claims")
	}
	return nil
}
