// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/nats-io/nats.go"
)

// mqtt5PreviewEnabled reads the staged process opt-in. The chart does not project it.
func mqtt5PreviewEnabled(getenv func(string) string) (bool, error) {
	switch getenv("DC_MQTT5_PREVIEW_ENABLED") {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New("DC_MQTT5_PREVIEW_ENABLED must be true or false")
	}
}

// serveMQTT5Preview is a staged process opt-in. The chart does not project these
// environment variables. Enabling the responder does not start a listener.
//
// It refuses to start without kicks that reach the listener: a Preview session would otherwise
// outlive the revocation, disable or delete of its device, and the token quarantine would count
// the token's sessions as ended while one was still open.
func serveMQTT5Preview(getenv func(string) string, seed string, kicker model.SessionKicker,
	serve func(seed, frontendPublic string) error) error {
	enabled, err := mqtt5PreviewEnabled(getenv)
	if err != nil || !enabled {
		return err
	}
	public := getenv("DC_MQTT5_FRONTEND_XKEY_PUBLIC")
	if seed == "" || public == "" {
		return errors.New("MQTT 5 Preview requires the device auth-callout curve seed and the listener's curve public key")
	}
	if _, ok := kicker.(processor.PreviewSessionKicker); !ok {
		return errors.New("MQTT 5 Preview requires session kicks that reach the listener")
	}
	return serve(seed, public)
}

// previewSessionEvictor extends the broker's session eviction to the listener's sessions when
// the Preview is on, so the per-device session bound holds across both doors.
func previewSessionEvictor(getenv func(string) string, broker processor.SessionEvictor, conn func() *nats.Conn,
	instance string) (processor.SessionEvictor, error) {
	enabled, err := mqtt5PreviewEnabled(getenv)
	if err != nil || !enabled {
		return broker, err
	}
	return processor.PreviewSessionEvictor{Broker: broker, Conn: conn, Instance: instance}, nil
}
