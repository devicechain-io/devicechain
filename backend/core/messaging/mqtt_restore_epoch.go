// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
)

// MqttRestoredEpochKey is stream metadata set by experimental dcctl recovery.
// Native restore preserves message timestamps and sequences but recreates the store.
const MqttRestoredEpochKey = "dc.mqtt.restored_epochs"

type MqttRestoredEpoch struct {
	Created  time.Time `json:"created"`
	LastTime time.Time `json:"last_time"`
	First    uint64    `json:"first"`
	Last     uint64    `json:"last"`
}

func (epoch MqttRestoredEpoch) Contains(stored time.Time, sequence uint64) bool {
	return sequence >= epoch.First && sequence <= epoch.Last &&
		!stored.Before(epoch.Created) && !stored.After(epoch.LastTime)
}

// ValidateMqttRestoredEpochs accepts only disjoint, chronologically ordered
// ranges within the stream's sequence space.
func ValidateMqttRestoredEpochs(epochs []MqttRestoredEpoch, last uint64) error {
	var prev MqttRestoredEpoch
	for _, epoch := range epochs {
		if epoch.First <= prev.Last || epoch.First > epoch.Last || epoch.Last > last ||
			epoch.Created.IsZero() || epoch.LastTime.Before(epoch.Created) ||
			(!prev.LastTime.IsZero() && !epoch.Created.After(prev.LastTime)) {
			return fmt.Errorf("invalid MQTT restored epoch range %d-%d", epoch.First, epoch.Last)
		}
		prev = epoch
	}
	return nil
}

func MqttRestoredEpochs(info *nats.StreamInfo) ([]MqttRestoredEpoch, error) {
	raw := info.Config.Metadata[MqttRestoredEpochKey]
	if raw == "" {
		return nil, nil
	}
	var epochs []MqttRestoredEpoch
	if err := json.Unmarshal([]byte(raw), &epochs); err != nil {
		return nil, err
	}
	if err := ValidateMqttRestoredEpochs(epochs, info.State.LastSeq); err != nil {
		return nil, err
	}
	if len(epochs) == 0 || !epochs[len(epochs)-1].LastTime.Before(info.Created) {
		return nil, fmt.Errorf("MQTT restored epochs do not precede the store incarnation")
	}
	return epochs, nil
}
