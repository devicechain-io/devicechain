// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

const air = `{"enabled":true,"sources":[{"endpoint":"ahu","driver":"bacnet-ip","intervalSeconds":1,"points":[` +
	`{"child":"fan","metric":"running","object":{"type":"binary-input","instance":0}}]}]}`

func bacnetPlan(t *testing.T, raw string) (*Plan, error) {
	t.Helper()
	drivers := NewDrivers()
	drivers[BACnetIP] = func(context.Context, Source, Dial, Emit) error { panic("unexpected read") }
	return Parse([]byte(raw), "gw", drivers)
}

func TestBACnetUnregistered(t *testing.T) {
	for _, raw := range []string{air, strings.Replace(air, "true", "false", 1)} {
		p, err := Parse([]byte(raw), "gw", NewDrivers())
		require.ErrorContains(t, err, "bacnet-ip is not registered")
		require.Nil(t, p)
	}
}

func TestBACnetObjectChildPermission(t *testing.T) {
	var endpoints []config.IndustrialEndpoint
	require.NoError(t, json.Unmarshal([]byte(`[{"name":"ahu","driver":"bacnet-ip","children":["fan","coil"],
		"bacnet":{"objects":[{"child":"fan","object":{"type":"binary-input","instance":0}},
		{"child":"coil","object":{"type":"analog-value","instance":1}}]}}]`), &endpoints))
	s := Site{Endpoints: endpoints}
	p, err := bacnetPlan(t, air)
	require.NoError(t, err)
	require.NoError(t, s.allows(p))
	for _, raw := range []string{
		strings.Replace(air, "fan", "coil", 1),
		strings.Replace(air, "binary-input", "binary-output", 1),
		strings.Replace(air, `"instance":0`, `"instance":1`, 1),
	} {
		p, err := bacnetPlan(t, raw)
		require.NoError(t, err)
		require.ErrorContains(t, s.allows(p), "object not allowed for this child")
	}
}

func TestBACnetSingleReads(t *testing.T) {
	p, err := bacnetPlan(t, air)
	require.NoError(t, err)
	require.Equal(t, 1, p.Sources[0].requests())
	require.Nil(t, p.Sources[0].Points[0].Unit)
}

func TestBACnetPoint(t *testing.T) {
	for _, kind := range []string{"analog-input", "analog-output", "analog-value", "binary-input", "binary-output", "binary-value"} {
		_, err := bacnetPlan(t, strings.Replace(air, "binary-input", kind, 1))
		require.NoError(t, err, kind)
	}
	for _, field := range []string{`"unit":0`, `"address":0`, `"type":"uint16"`, `"node":"i=1"`, `"namespace":"urn:fan"`,
		`"property":85`, `"scale":2`, `"offset":1`, `"deviceInstance":3`, `"port":47808`} {
		_, err := bacnetPlan(t, strings.Replace(air, `"metric"`, field+`,"metric"`, 1))
		require.Error(t, err, field)
	}
	for _, raw := range []string{
		strings.Replace(air, "binary-input", "device", 1),
		strings.Replace(air, `,"instance":0`, "", 1),
		strings.Replace(air, `"instance":0`, `"instance":4194303`, 1),
		strings.Replace(air, `"instance":0`, `"instance":1,"property":"other"`, 1),
	} {
		_, err := bacnetPlan(t, raw)
		require.Error(t, err, raw)
	}
	for _, raw := range []string{press, line} {
		original := []byte(raw)
		p, err := Parse(original, "gw", NewDrivers())
		require.NoError(t, err)
		require.Equal(t, raw, string(original))
		encoded, err := json.Marshal(p)
		require.NoError(t, err)
		require.NotContains(t, string(encoded), `"object"`)
		_, err = bacnetPlan(t, strings.Replace(raw, `"metric"`, `"object":{"type":"analog-input","instance":1},"metric"`, 1))
		require.ErrorContains(t, err, "object is for BACnet/IP only")
	}
}

func TestBACnetRates(t *testing.T) {
	source := func(name int, points int) string {
		var reads []string
		for i := range points {
			reads = append(reads, fmt.Sprintf(`{"child":"fan","metric":"m%d_%d","object":{"type":"analog-value","instance":%d}}`, name, i, i))
		}
		return fmt.Sprintf(`{"endpoint":"e%d","driver":"bacnet-ip","intervalSeconds":1,"points":[%s]}`, name, strings.Join(reads, ","))
	}
	parse := func(sources ...string) error {
		_, err := bacnetPlan(t, `{"enabled":true,"sources":[`+strings.Join(sources, ",")+`]}`)
		return err
	}
	require.ErrorContains(t, parse(source(1, 6)), "5 requests")
	four := []string{source(1, 5), source(2, 5), source(3, 5), source(4, 5)}
	require.NoError(t, parse(four...))
	require.ErrorContains(t, parse(append(four, source(5, 1))...), "20 requests")
}
