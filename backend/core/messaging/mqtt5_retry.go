// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"slices"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	// The retry record must expire before the queue's duplicate window.
	MQTT5RetryWindow = time.Minute
	// Leave space for other tenants even if one tenant spends its entire
	// frontend publish budget on distinct packet IDs during the retry window.
	MQTT5RetryMaxBytes int64 = 32 << 20
)

func MQTT5RetryStream(instance, generation string) string {
	return StreamName(instance, "mqtt5-retry-g"+generation)
}

func MQTT5RetrySubject(instance, generation, tenant, key string) string {
	return controlSubjectRoot + instance + ".mqtt5-retry." + generation + "." + tenant + "." + key
}

func mqtt5RetryConfig(instance, generation string, replicas int) *nats.StreamConfig {
	return &nats.StreamConfig{
		Name:        MQTT5RetryStream(instance, generation),
		Subjects:    []string{MQTT5RetrySubject(instance, generation, "*", "*")},
		Description: "MQTT 5 Preview short-lived QoS 1 packet receipts",
		Storage:     nats.FileStorage, Replicas: max(1, replicas), Retention: nats.LimitsPolicy,
		Discard: nats.DiscardNew, MaxMsgsPerSubject: 1, MaxAge: MQTT5RetryWindow,
		MaxBytes: MQTT5RetryMaxBytes, MaxMsgSize: 512, DenyDelete: true, DenyPurge: true,
		Duplicates: MQTT5RetryWindow,
	}
}

func CheckMQTT5RetryConfig(instance, generation string, cfg nats.StreamConfig) error {
	want := mqtt5RetryConfig(instance, generation, cfg.Replicas)
	if cfg.Name != want.Name || !slices.Equal(cfg.Subjects, want.Subjects) ||
		cfg.Storage != want.Storage || cfg.Retention != want.Retention || cfg.Discard != want.Discard ||
		cfg.DiscardNewPerSubject || cfg.MaxMsgsPerSubject != want.MaxMsgsPerSubject ||
		cfg.MaxAge != want.MaxAge || cfg.MaxBytes != want.MaxBytes || cfg.MaxMsgSize != want.MaxMsgSize ||
		cfg.AllowRollup || !cfg.DenyDelete || !cfg.DenyPurge || cfg.NoAck || cfg.Sealed ||
		cfg.AllowMsgTTL || cfg.SubjectDeleteMarkerTTL != 0 || cfg.SubjectTransform != nil ||
		cfg.Mirror != nil || len(cfg.Sources) != 0 || cfg.RePublish != nil {
		return fmt.Errorf("%w: stream %s does not enforce the MQTT 5 retry contract", errMQTT5Queue, cfg.Name)
	}
	return nil
}
