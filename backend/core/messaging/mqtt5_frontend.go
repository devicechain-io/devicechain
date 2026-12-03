// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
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

// MQTT5PublishSubjects lists only routes with a platform reader. An accepted QoS 1
// packet uses the $MQTT_msgs variant of the same subject.
func MQTT5PublishSubjects(instance string, rawUplinks bool) []string {
	subjects := []string{
		DeviceEventsWildcard(instance),
		GatewayEventsWildcard(instance),
		DeviceScopedSubject(instance, "*", SubjectCommandResponses, "*"),
		DeviceScopedSubject(instance, "*", SubjectDeviceReports, "*"),
	}
	if rawUplinks {
		subjects = append(subjects, DeviceUplinkWildcard(instance))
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

// MQTT5StoreSubject translates an enabled route to the authoritative gateway store.
func MQTT5StoreSubject(instance, subject string, rawUplinks bool) (string, bool) {
	for _, pattern := range MQTT5PublishSubjects(instance, rawUplinks) {
		if storeSubjectMatches(pattern, subject) {
			return MqttMsgsSubject(subject), true
		}
	}
	return "", false
}

// CheckMQTT5Store checks the same store and durable filters that the gateway's
// fail-closed reconciler owns. A bounded Interest store with missing readers can
// acknowledge a write without storing it, so both parts of the contract matter.
func CheckMQTT5Store(ctx context.Context, js nats.JetStreamContext, instance string) (float64, error) {
	info, err := ReadMQTT5Store(ctx, js, instance)
	return info.Fill, err
}

// MQTT5Store records the stream incarnation and durable generations seen before append.
type MQTT5Store struct {
	Fill            float64
	Receipts        bool
	PreviewBytes    int64
	PreviewMessages int64
	epoch           time.Time
	readers         map[string]mqtt5ReaderVersion
}

type mqtt5ReaderVersion struct {
	created time.Time
	repair  string
}

func MQTT5StoredSubject(instance string) string {
	return controlSubjectRoot + instance + ".mqtt5-stored.>"
}

func mqtt5RePublish(instance string) nats.RePublish {
	return nats.RePublish{Source: mqttMsgsSubjectPrefix + ">", Destination: MQTT5StoredSubject(instance), HeadersOnly: true}
}

// EnableMQTT5StoreReceipts asks the fail-closed reconciler to enable append receipts.
func (nmgr *NatsManager) EnableMQTT5StoreReceipts() { nmgr.mqtt5Receipts.Store(true) }

func ReadMQTT5Store(ctx context.Context, js nats.JetStreamContext, instance string) (MQTT5Store, error) {
	info, fill, err := mqtt5StoreInfo(ctx, js, instance)
	if err != nil {
		return MQTT5Store{}, err
	}
	result := MQTT5Store{Fill: fill, epoch: info.Created, readers: make(map[string]mqtt5ReaderVersion),
		Receipts:        info.Config.RePublish != nil && *info.Config.RePublish == mqtt5RePublish(instance),
		PreviewBytes:    max(0, info.Config.MaxBytes/5*3-int64(info.State.Bytes)),
		PreviewMessages: -1}
	if info.Config.MaxMsgs > 0 {
		result.PreviewMessages = max(0, info.Config.MaxMsgs/5*3-int64(info.State.Msgs))
	}
	for _, d := range MqttFailClosedDurables(instance) {
		version, err := mqtt5Reader(ctx, js, d)
		if err != nil {
			return MQTT5Store{}, err
		}
		result.readers[d.Name] = version
	}
	return result, nil
}

// ConfirmAppend fences the stored copy through stream or durable replacement
// and in-place filter repair. Another durable can hold interest in a copy that
// the intended reader skipped while its filter was different.
func (before MQTT5Store) ConfirmAppend(ctx context.Context, js nats.JetStreamContext, instance, subject string) error {
	info, _, err := mqtt5StoreInfo(ctx, js, instance)
	if err != nil {
		return err
	}
	if !before.epoch.Equal(info.Created) {
		return errors.New("MQTT 5 message store was replaced during append")
	}
	for _, d := range MqttFailClosedDurables(instance) {
		if !storeSubjectMatches(d.Forwards, subject) && !slices.ContainsFunc(d.AlsoForwards, func(pattern string) bool {
			return storeSubjectMatches(pattern, subject)
		}) {
			continue
		}
		version, err := mqtt5Reader(ctx, js, d)
		if err != nil {
			return err
		}
		previous := before.readers[d.Name]
		if !version.created.Equal(previous.created) {
			return errors.New("MQTT 5 platform durable was replaced during append")
		}
		if version.repair != previous.repair {
			return errors.New("MQTT 5 platform durable filter was repaired during append")
		}
		return nil
	}
	return errors.New("MQTT 5 append has no platform reader")
}

func mqtt5StoreInfo(ctx context.Context, js nats.JetStreamContext, instance string) (*nats.StreamInfo, float64, error) {
	opt := nats.Context(ctx)
	info, err := js.StreamInfo(MqttMessageStore, opt)
	if err != nil {
		return nil, 0, err
	}
	cfg := info.Config
	fill, refuse := MqttStoreFill(info)
	if !refuse || cfg.DiscardNewPerSubject || cfg.MaxBytes <= 0 || cfg.MaxAge != 0 ||
		cfg.MaxMsgsPerSubject > 0 || cfg.Storage != nats.FileStorage || cfg.Retention != nats.InterestPolicy ||
		!slices.Equal(cfg.Subjects, []string{mqttMsgsSubjectPrefix + ">"}) ||
		cfg.Metadata[mqttFailClosedOwnerKey] != instance {
		return nil, 0, errors.New("MQTT 5 requires the instance's bounded fail-closed MQTT message store")
	}
	return info, fill, nil
}

func mqtt5Reader(ctx context.Context, js nats.JetStreamContext, d MqttFailClosedDurable) (mqtt5ReaderVersion, error) {
	consumer, err := js.ConsumerInfo(MqttMessageStore, d.Name, nats.Context(ctx))
	if err != nil {
		return mqtt5ReaderVersion{}, fmt.Errorf("checking MQTT 5 durable %s: %w", d.Name, err)
	}
	if consumer.Config.FilterSubject != d.Filter || len(consumer.Config.FilterSubjects) != 0 ||
		consumer.Config.AckPolicy != nats.AckExplicitPolicy {
		return mqtt5ReaderVersion{}, fmt.Errorf("MQTT 5 durable %s is incompatible", d.Name)
	}
	return mqtt5ReaderVersion{created: consumer.Created, repair: consumer.Config.Metadata[mqttFailClosedFilterRepairKey]}, nil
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
