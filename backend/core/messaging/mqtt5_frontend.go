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

// mqtt5AuthorizeLeaf is the leaf of the MQTT 5 listener's authorization door.
const mqtt5AuthorizeLeaf = ".mqtt5-authorize"

// MQTT5AuthorizeSubject is the subject the MQTT 5 listener sends a device's sealed CONNECT on and
// device-management's callout responder answers: "$DC.{instance}.mqtt5-authorize". It sits under
// controlSubjectRoot, outside every stream's capture space, so no stream can store a request (it
// carries a device's password, sealed) and replay it.
//
// The broker's own callout door ($SYS.REQ.USER.AUTH) cannot be reused: no client may publish on
// it. This is a second door onto the same decision, and only the listener's login may publish on
// it (natsauth.MQTT5FrontendPermissions; no other login's allow-list names it).
func MQTT5AuthorizeSubject(instanceId string) string {
	return controlSubjectRoot + instanceId + mqtt5AuthorizeLeaf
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
	opt := nats.Context(ctx)
	info, err := js.StreamInfo(MqttMessageStore, opt)
	if err != nil {
		return 0, err
	}
	cfg := info.Config
	fill, refuse := MqttStoreFill(info)
	if !refuse || cfg.DiscardNewPerSubject || cfg.MaxBytes <= 0 || cfg.MaxAge != 0 ||
		cfg.MaxMsgsPerSubject > 0 || cfg.Storage != nats.FileStorage || cfg.Retention != nats.InterestPolicy ||
		!slices.Equal(cfg.Subjects, []string{mqttMsgsSubjectPrefix + ">"}) ||
		cfg.Metadata[mqttFailClosedOwnerKey] != instance {
		return 0, errors.New("MQTT 5 requires the instance's bounded fail-closed MQTT message store")
	}
	for _, d := range MqttFailClosedDurables(instance) {
		consumer, err := js.ConsumerInfo(MqttMessageStore, d.Name, opt)
		if err != nil {
			return 0, fmt.Errorf("checking MQTT 5 durable %s: %w", d.Name, err)
		}
		if consumer.Config.FilterSubject != d.Filter || len(consumer.Config.FilterSubjects) != 0 ||
			consumer.Config.AckPolicy != nats.AckExplicitPolicy {
			return 0, fmt.Errorf("MQTT 5 durable %s is incompatible", d.Name)
		}
	}
	return fill, nil
}

// MQTT5DoorWindow bounds the life of a sealed authorization request. The nonce
// record lives longer in the instance's replicated, expiring lock bucket.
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
	return "$KV." + LockBucketName(instance) + ".mqtt5-auth." + nonce
}
