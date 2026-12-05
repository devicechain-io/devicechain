// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nats-io/nats.go"
)

// MQTT5DecisionMaxBytes bounds the persistent choices for unsettled Preview events on each replica.
const MQTT5DecisionMaxBytes int64 = 32 << 20

func MQTT5DecisionStream(instance string) string {
	return StreamName(instance, "mqtt5-decisions")
}

func MQTT5DecisionRoot(instance string) string {
	return controlSubjectRoot + instance + ".mqtt5decision."
}

// EnsureMQTT5DecisionStream provisions a first-writer-wins ledger. A choice must survive for the
// entire time its source record can be retried, including a prolonged handoff outage.
func EnsureMQTT5DecisionStream(ctx context.Context, js nats.JetStreamContext, instance string, replicas int) error {
	stream, subject := MQTT5DecisionStream(instance), MQTT5DecisionRoot(instance)+"*"
	info, err := js.StreamInfo(stream, nats.Context(ctx))
	if errors.Is(err, nats.ErrStreamNotFound) {
		info, err = js.AddStream(&nats.StreamConfig{
			Name: stream, Subjects: []string{subject}, Storage: nats.FileStorage, Replicas: max(1, replicas),
			Discard: nats.DiscardNew, DiscardNewPerSubject: true, MaxMsgsPerSubject: 1,
			MaxBytes: MQTT5DecisionMaxBytes, MaxMsgSize: 256,
		}, nats.Context(ctx))
	}
	if err != nil {
		return err
	}
	cfg := info.Config
	if !slices.Equal(cfg.Subjects, []string{subject}) || cfg.Storage != nats.FileStorage ||
		cfg.Retention != nats.LimitsPolicy || cfg.Discard != nats.DiscardNew || !cfg.DiscardNewPerSubject ||
		cfg.MaxMsgsPerSubject != 1 || cfg.MaxAge != 0 || cfg.MaxBytes <= 0 || cfg.AllowMsgTTL ||
		cfg.SubjectDeleteMarkerTTL != 0 || cfg.AllowRollup || cfg.Sealed || cfg.DenyDelete ||
		cfg.SubjectTransform != nil || cfg.Mirror != nil || len(cfg.Sources) != 0 {
		return fmt.Errorf("MQTT 5 decision stream %s does not preserve unsettled choices", stream)
	}
	if raised, _ := applyStreamReplicas(&cfg, max(1, replicas)); raised {
		_, err := js.UpdateStream(&cfg, nats.Context(ctx))
		return err
	}
	return nil
}
