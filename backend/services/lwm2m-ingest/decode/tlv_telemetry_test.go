// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package decode

import (
	"math"
	"testing"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Sensor Value (5700 = 0x1644), IEEE 754 binary32, 21.5.
var temperature = []byte{0xe4, 0x16, 0x44, 0x41, 0xac, 0, 0}

func TestTLVTemperature(t *testing.T) {
	for _, tc := range []struct {
		path string
		body []byte
		want adapter.Sample
	}{
		{"/3303/0", temperature, adapter.Sample{Name: "/3303/0/5700", Value: 21.5, Time: fixedNowMs}},
		{"/3303/257", append([]byte{0x27, 1, 1}, temperature...), adapter.Sample{Name: "/3303/257/5700", Value: 21.5, Time: fixedNowMs}},
		{"/3303/2", []byte{0xe8, 0x16, 0x44, 8, 0xc0, 0x29, 0, 0, 0, 0, 0, 0}, adapter.Sample{Name: "/3303/2/5700", Value: -12.5, Time: fixedNowMs}},
	} {
		got, skips, err := TLVTelemetry(tc.path, tc.body, fixedNow())
		require.NoError(t, err)
		assert.Equal(t, []adapter.Sample{tc.want}, got)
		assert.Zero(t, skips)
	}
}

// Exercise an integer multiple resource without adding one to the shipped table.
func TestTLVTypedInstances(t *testing.T) {
	w := telemetryWalker{path: "/3303/0", receipt: fixedNowMs}
	body := []byte{
		0x41, 0, 0xff,
		0x42, 2, 0xff, 0xfe,
		0x44, 3, 0x41, 0xac, 0, 0,
		0x48, 4, 8, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xf8,
	}
	require.NoError(t, w.instances(42, tlvSigned, body))
	assert.Equal(t, []adapter.Sample{
		{Name: "/3303/0/42/0", Value: -1, Time: fixedNowMs},
		{Name: "/3303/0/42/2", Value: -2, Time: fixedNowMs},
		{Name: "/3303/0/42/3", Value: 0x41ac0000, Time: fixedNowMs},
		{Name: "/3303/0/42/4", Value: -8, Time: fixedNowMs},
	}, w.samples)
	for _, bad := range [][]byte{{0, 1, 2}, {0, 0x20, 0, 0, 0, 0, 0, 1}, {0x7f, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}} {
		_, err := tlvSigned.number(bad)
		assert.ErrorIs(t, err, ErrMalformedTLV)
	}
}

func TestTLVUnknownResources(t *testing.T) {
	// A four-byte object link to /3303/0 and two unknown instances, including zero.
	body := []byte{0xc4, 1, 0x0c, 0xe7, 0, 0, 0x86, 2, 0x41, 0, 1, 0x41, 1, 2}
	got, skips, err := TLVTelemetry("/3303/0", append(body, temperature...), fixedNow())
	require.NoError(t, err)
	assert.Equal(t, Skips{NonNumeric: 3}, skips)
	require.Len(t, got, 1)
	assert.Equal(t, "/3303/0/5700", got[0].Name)

	got, skips, err = TLVTelemetry("/3304/0", temperature, fixedNow())
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, Skips{NonNumeric: 1}, skips)
}

func rejectTelemetry(t *testing.T, body []byte) {
	t.Helper()
	got, skips, err := TLVTelemetry("/3303/0", body, fixedNow())
	require.ErrorIs(t, err, ErrMalformedTLV)
	assert.Nil(t, got)
	assert.Zero(t, skips)
}

func TestTLVWrongWrapper(t *testing.T) {
	rejectTelemetry(t, append([]byte{7, 1}, temperature...))
}

func TestTLVDuplicateResource(t *testing.T) {
	rejectTelemetry(t, append(temperature, temperature...))
}

func TestTLVInvalidStructure(t *testing.T) {
	wrapped := append([]byte{7, 0}, temperature...)
	for i := 0; i < len(wrapped); i++ {
		rejectTelemetry(t, wrapped[:i])
	}
	for name, body := range map[string][]byte{
		"two wrappers":       append(wrapped, wrapped...),
		"mixed":              append(wrapped, 0xc0, 1),
		"nested wrapper":     {2, 0, 0, 0},
		"four levels":        {6, 0, 0x84, 1, 0x82, 2, 0x40, 0},
		"orphan instance":    {0x41, 1, 0},
		"multiple sensor":    {0xa6, 0x16, 0x44, 0x44, 0, 0, 0, 0, 0},
		"repeated instance":  {0x84, 1, 0x40, 0, 0x40, 0},
		"repeated unknown":   {0xc0, 1, 0xe0, 0, 1},
		"mixed multiplicity": {0xc0, 1, 0x82, 1, 0x40, 0},
		"escaped length":     {0x83, 1, 0x43, 0, 1, 0xc0, 2},
		"oversize length":    {0xd8, 1, 0xff, 0xff, 0xff},
		"bad float width":    {0xe2, 0x16, 0x44, 0, 1},
		"NaN":                {0xe4, 0x16, 0x44, 0x7f, 0xc0, 0, 0},
		"positive infinity":  {0xe4, 0x16, 0x44, 0x7f, 0x80, 0, 0},
		"negative infinity":  {0xe8, 0x16, 0x44, 8, 0xff, 0xf0, 0, 0, 0, 0, 0, 0},
		"bad tail":           append(temperature, 0xc1),
		"partial skip":       {0xc0, 1, 0xc1},
	} {
		t.Run(name, func(t *testing.T) { rejectTelemetry(t, body) })
	}
	for _, path := range []string{"/3303", "/3303/0/5700", "/3303/65535", "bad"} {
		_, _, err := TLVTelemetry(path, temperature, fixedNow())
		assert.ErrorIs(t, err, ErrMalformedTLV)
	}
}

func TestTLVEntryBudget(t *testing.T) {
	// 512 multiple resources, each with its own instance zero. A matching
	// wrapper adds entry 1025 without exceeding the leaf or depth limits.
	var body []byte
	for i := range 512 {
		body = append(body, 0xa3, byte(i>>8), byte(i), 0x41, 0, 42)
	}
	_, skips, err := TLVTelemetry("/3303/0", body, fixedNow())
	require.NoError(t, err)
	assert.Equal(t, 512, skips.Total())
	rejectTelemetry(t, append([]byte{0x10, 0, 0x0c, 0}, body...))
}

func TestTLVLeafBudget(t *testing.T) {
	var body []byte
	for i := range 512 {
		body = append(body, 0xe1, byte(i>>8), byte(i), 42)
	}
	_, skips, err := TLVTelemetry("/3303/0", body, fixedNow())
	require.NoError(t, err)
	assert.Equal(t, 512, skips.Total())
	rejectTelemetry(t, append(body, 0xa3, 2, 0, 0x41, 0, 42))
	leaf := append([]byte{0xd0, 7, 0x10, 0}, make([]byte, 4096)...)
	_, _, err = TLVTelemetry("/3303/0", leaf, fixedNow())
	require.NoError(t, err)
	leaf[3]++
	rejectTelemetry(t, append(leaf, 0))

	// A 4096-byte instance fits even though its container exceeds 4096.
	leaf[0], leaf[3] = 0x50, 0
	multiple := append([]byte{0x90, 1, 0x10, 4}, leaf...)
	_, _, err = TLVTelemetry("/3303/0", multiple, fixedNow())
	require.NoError(t, err)
	multiple[3]++
	multiple[7]++
	rejectTelemetry(t, append(multiple, 0))
}

func FuzzTLVTelemetry(f *testing.F) {
	f.Add(temperature)
	f.Add([]byte{4, 0, 0x82, 1, 0x40, 0})
	f.Add([]byte{0xd8, 1, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, body []byte) {
		got, skips, err := TLVTelemetry("/3303/0", body, fixedNow())
		if err != nil {
			require.Nil(t, got)
			require.Zero(t, skips)
			return
		}
		require.LessOrEqual(t, len(got)+skips.Total(), 512)
		require.LessOrEqual(t, len(got), 1)
		for _, sample := range got {
			require.Equal(t, "/3303/0/5700", sample.Name)
			require.Equal(t, fixedNowMs, sample.Time)
			require.False(t, math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0))
		}
	})
}
