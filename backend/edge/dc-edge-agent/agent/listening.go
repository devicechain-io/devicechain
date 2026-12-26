// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/messaging"
)

const (
	// mqttSessionStream is where the embedded broker keeps one record for each MQTT session.
	mqttSessionStream = "$MQTT_sess"
	// mqttQueuePrefix is what the broker puts before the subject of a message it queues for a
	// QoS 1 or 2 subscription.
	mqttQueuePrefix = "$MQTT.msgs."
	// keptSessionsFor is how long one reading of the session records is used. A record that is
	// newer than the reading only makes a command wait for its next attempt.
	keptSessionsFor = 2 * time.Second
)

// listeners answers whether a command published for a child now would be received or kept.
//
// The broker acknowledges a publish that nobody subscribed to and then drops it, so its
// acknowledgement alone says nothing about the child. A child counts as listening while it is
// subscribed, or while it is away and the broker queues for its persistent session.
type listeners struct {
	srv     *natsserver.Server
	js      nats.JetStreamContext
	subject func(child string) string

	mu     sync.Mutex
	readAt time.Time
	queues []string // the filters the broker queues for on behalf of persistent sessions
}

func (l *listeners) listening(child string) (bool, error) {
	subject := l.subject(child)
	if l.srv.GlobalAccount().SubscriptionInterest(subject) {
		return true, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.readAt.IsZero() || time.Since(l.readAt) > keptSessionsFor {
		queues, err := l.persistentQueues()
		if err != nil {
			return false, err
		}
		l.queues, l.readAt = queues, time.Now()
	}
	for _, filter := range l.queues {
		if natsserver.SubjectsCollide(filter, mqttQueuePrefix+subject) {
			return true, nil
		}
	}
	return false, nil
}

// persistentQueues reads the session records, not the broker's consumers: a consumer of a clean
// session outlives an agent that was killed, and that session is thrown away when its device returns.
func (l *listeners) persistentQueues() ([]string, error) {
	info, err := l.js.StreamInfo(mqttSessionStream, &nats.StreamInfoRequest{SubjectsFilter: ">"})
	if err != nil {
		return nil, fmt.Errorf("list the local MQTT sessions: %w", err)
	}
	var queues []string
	for subject := range info.State.Subjects {
		msg, err := l.js.GetLastMsg(mqttSessionStream, subject)
		if err == nats.ErrMsgNotFound {
			continue // the session ended since the listing
		}
		if err != nil {
			return nil, fmt.Errorf("read a local MQTT session: %w", err)
		}
		var session struct {
			Clean bool `json:"clean"`
			Cons  map[string]struct {
				Filter string `json:"filter_subject"`
			} `json:"cons"`
		}
		if err := json.Unmarshal(msg.Data, &session); err != nil {
			return nil, fmt.Errorf("decode a local MQTT session: %w", err)
		}
		if session.Clean {
			continue
		}
		for _, c := range session.Cons {
			queues = append(queues, c.Filter)
		}
	}
	return queues, nil
}

func (a *Agent) cmdLocalSubject(child string) string {
	return messaging.DeviceScopedSubject(a.cfg.InstanceId, a.cfg.Uplink.Tenant, messaging.SubjectDeviceCommands, child)
}
