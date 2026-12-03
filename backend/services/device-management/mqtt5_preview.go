// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "errors"

func serveMQTT5Preview(getenv func(string) string, seed string, serve func(seed, frontendPublic string) error) error {
	switch getenv("DC_MQTT5_PREVIEW_ENABLED") {
	case "", "false":
		return nil
	case "true":
	default:
		return errors.New("DC_MQTT5_PREVIEW_ENABLED must be true or false")
	}
	public := getenv("DC_MQTT5_FRONTEND_XKEY_PUBLIC")
	if seed == "" || public == "" {
		return errors.New("MQTT 5 Preview requires the device auth-callout curve seed and the listener's curve public key")
	}
	return serve(seed, public)
}
