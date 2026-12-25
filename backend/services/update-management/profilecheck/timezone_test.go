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

// zoneAnswers answers the attribute query by "entityType:entity".
type zoneAnswers map[string]string

func (z zoneAnswers) Query(_ context.Context, _, _, _ string, vars map[string]any, out any) error {
	results, ok := z[vars["entityType"].(string)+":"+vars["entity"].(string)]
	if !ok {
		return errors.New("unexpected entity")
	}
	return json.Unmarshal([]byte(`{"entityAttributes":{"results":[`+results+`]}}`), out)
}

func TestDeviceTimezone(t *testing.T) {
	const berlin, tokyo = `{"scope":"SERVER","value":"Europe/Berlin"}`, `{"scope":"SHARED","value":"Asia/Tokyo"}`
	const reported = `{"scope":"CLIENT","value":"America/New_York"}`
	anchors := []string{"customer:c", "area:b", "area:a"}
	for name, tc := range map[string]struct {
		answers zoneAnswers
		want    string
	}{
		"the platform's own value wins":     {zoneAnswers{"device:d": tokyo + "," + berlin}, "Europe/Berlin"},
		"a value the device reports is not": {zoneAnswers{"device:d": reported, "area:a": "", "area:b": tokyo}, "Asia/Tokyo"},
		"the first area by token":           {zoneAnswers{"device:d": "", "area:a": berlin}, "Europe/Berlin"},
		"none":                              {zoneAnswers{"device:d": "", "area:a": "", "area:b": ""}, ""},
	} {
		got, err := New(tc.answers, "http://dm/graphql").DeviceTimezone(context.Background(), "acme", "d", anchors)
		require.NoError(t, err, name)
		require.Equal(t, tc.want, got, name)
	}
	_, err := New(zoneAnswers{}, "http://dm/graphql").DeviceTimezone(context.Background(), "acme", "d", nil)
	require.Error(t, err, "an answer that could not be read is not 'no zone'")
}
