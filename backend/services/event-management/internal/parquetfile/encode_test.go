// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/stretchr/testify/require"
)

var testDay = time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

// fleet makes n readings of a plausible fleet: every event of a device carries
// five readings of one instant, ids are digests, some columns are null.
func fleet(n int) []model.ParquetMeasurement {
	names := []string{"temperature", "humidity", "battery", "state", "rssi"}
	units := []string{"Cel", "%RH", "V", "", "dB"}
	types := []string{"DOUBLE", "DOUBLE", "DOUBLE", "STRING", "INT64"}
	out := make([]model.ParquetMeasurement, 0, n+4)
	for i := 0; len(out) < n; i++ {
		event := sha256.Sum256(binary.BigEndian.AppendUint64(nil, uint64(i)))
		at := testDay.Add(time.Duration(i) * 50_123 * time.Microsecond)
		from := len(out)
		for k, name := range names {
			payload := sha256.Sum256(append(event[:], byte(k)))
			m := model.ParquetMeasurement{
				MeasurementKey: model.MeasurementKey{OccurredTime: at, PayloadID: payload[:]},
				TenantID:       "acme", EventID: event[:], EventType: 2, Name: name,
				DeviceToken: fmt.Sprintf("sensor-%04d", event[0]), DataType: &types[k],
			}
			if k == 3 {
				m.TextValue = new([]string{"open", "closed", ""}[event[1]%3])
			} else {
				m.Value = new(fmt.Sprintf("%d.%02d000000", int(event[k+2])-40, event[k+9]%100))
				m.Unit = &units[k]
			}
			if k == 4 {
				m.Classifier = new(int64(event[8]))
			}
			out = append(out, m)
		}
		slices.SortFunc(out[from:], func(a, b model.ParquetMeasurement) int { return bytes.Compare(a.PayloadID, b.PayloadID) })
	}
	return out[:n]
}

// extremes holds what a careless conversion would change.
func extremes() []model.ParquetMeasurement {
	big := "999999999999.99999999"
	values := []*string{&big, new("-" + big), new("0.00000001"), new("-0.00000001"), new("0.00000000"),
		new("184467440737.09551615"), new("-184467440737.09551616"), new("123456789012.34567891"), nil}
	var out []model.ParquetMeasurement
	for i, v := range values {
		m := model.ParquetMeasurement{
			MeasurementKey: model.MeasurementKey{OccurredTime: testDay.Add(1234567 * time.Microsecond), PayloadID: []byte{0, 0xff, byte(i)}},
			TenantID:       "tenant-ü", EventID: []byte{0xfe, 0}, DeviceToken: "设备", EventType: -1 << 63, Name: "", Value: v,
		}
		if i%2 == 0 {
			m.TextValue, m.Unit, m.DataType, m.Classifier = new(""), new("°C\x00"), new(""), new(int64(0))
		}
		out = append(out, m)
	}
	last := out[0]
	last.OccurredTime = testDay.Add(24*time.Hour - time.Microsecond)
	return append(out, last)
}

func mustRead(t *testing.T, data []byte) (out []model.ParquetMeasurement) {
	t.Helper()
	for m, err := range ReadPart(bytes.NewReader(data), int64(len(data))) {
		require.NoError(t, err)
		out = append(out, m)
	}
	return out
}
