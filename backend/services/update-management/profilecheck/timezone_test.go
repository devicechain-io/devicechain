// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package profilecheck

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// zoneAnswers answers the attribute query by "entityType:entity", and the areas of the devices.
type zoneAnswers struct {
	zones   map[string]string
	anchors map[string][]string
	calls   int
}

func (z *zoneAnswers) Query(_ context.Context, _, _, query string, vars map[string]any, out any) error {
	z.calls++
	answer := map[string]any{}
	if tokens, ok := vars["tokens"].([]string); ok {
		list := []map[string]any{}
		for _, t := range tokens {
			list = append(list, map[string]any{"deviceToken": t, "anchors": z.anchors[t]})
		}
		answer["deviceScopeAnchors"] = list
	}
	for name, v := range vars {
		if entity, ok := v.(string); ok && name != "type" {
			results, known := z.zones[vars["type"].(string)+":"+entity]
			if !known {
				return errors.New("unexpected entity")
			}
			answer[name] = json.RawMessage(`{"results":[` + results + `]}`)
		}
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func TestDeviceTimezones(t *testing.T) {
	const berlin, tokyo = `{"scope":"SERVER","value":"Europe/Berlin"}`, `{"scope":"SHARED","value":"Asia/Tokyo"}`
	const reported = `{"scope":"CLIENT","value":"America/New_York"}`
	z := &zoneAnswers{
		zones: map[string]string{"device:own": tokyo + "," + berlin, "device:reported": reported, "device:two-areas": "", "device:none": "", "device:apart": "",
			"area:a": berlin, "area:b": tokyo, "area:c": ""},
		anchors: map[string][]string{"reported": {"area:b"}, "two-areas": {"customer:c", "area:b", "area:c", "area:a"}, "none": {"area:c"}},
	}
	got, err := New(z, "http://dm/graphql").DeviceTimezones(context.Background(), "acme", []string{"own", "reported", "two-areas", "none", "apart"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"own":       "Europe/Berlin", // the platform's own value wins
		"reported":  "Asia/Tokyo",    // a value the device reports is not one
		"two-areas": "Europe/Berlin", // the first area by token
	}, got)
	require.Equal(t, 3, z.calls, "one request for the devices, one for their areas, one for the areas' zones")

	_, err = New(&zoneAnswers{}, "http://dm/graphql").DeviceTimezones(context.Background(), "acme", []string{"d"})
	require.Error(t, err, "an answer that could not be read is not 'no zone'")
}
