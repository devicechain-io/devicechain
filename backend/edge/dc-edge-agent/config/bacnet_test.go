// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const controller = `{"name":"ahu","driver":"bacnet-ip","address":"10.20.0.17:47808","children":["fan","coil"],
	"bacnet":{"interface":"plant","subnet":"10.20.0.0/24","deviceInstance":0,
	"objects":[{"child":"fan","object":{"type":"binary-input","instance":0}}]}}`

func TestBACnetEndpoint(t *testing.T) {
	validate := func(raw string) error {
		var c IndustrialReadsConfiguration
		require.NoError(t, json.Unmarshal([]byte(`{"endpoints":[`+raw+`]}`), &c))
		require.False(t, c.Enabled)
		return c.validate("gw")
	}
	require.NoError(t, validate(controller))
	for _, address := range []string{
		"127.0.0.1:47808", "169.254.1.3:47808", "169.254.169.254:47808", "100.100.100.200:47808",
		"10.20.0.0:47808", "10.20.0.255:47808", "255.255.255.255:47808", "224.0.0.1:47808",
		"[::ffff:10.20.0.17]:47808", "[fd00::1]:47808", "8.8.8.8:47808", "0.0.0.0:47808",
		"10.20.1.17:47808", "10.20.0.17:47809", "ahu:47808",
	} {
		require.Error(t, validate(strings.Replace(controller, "10.20.0.17:47808", address, 1)), address)
	}
	for _, c := range []struct{ old, new string }{
		{"plant", ""}, {"10.20.0.0/24", "10.20.0.17/24"},
		{`"deviceInstance":0`, `"deviceInstance":4194303`}, {`"deviceInstance":0,`, ""},
		{`"instance":0`, `"instance":4194303`}, {`"child":"fan"`, `"child":"other"`},
		{`"bacnet":`, `"opcua":{},"bacnet":`}, {`"bacnet":`, `"registers":[],"bacnet":`},
		{"bacnet-ip", "modbus-tcp"}, {"bacnet-ip", "opc-ua"},
	} {
		require.Error(t, validate(strings.Replace(controller, c.old, c.new, 1)), c.new)
	}
	require.ErrorContains(t, validate(controller+","+strings.Replace(controller, "ahu", "ahu2", 1)), "address")
}
