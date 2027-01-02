// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/parquet-go/parquet-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goldenDigests pins the bytes of each encoder version. If this version's
// digest no longer matches, raise EncoderVersion and add a line; do not edit one.
var goldenDigests = map[int]string{
	1: "35262e1df64d98c4aa9fc768cec7cb531001fc6b43c39f799010225e9493e604",
}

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

func pagesOf(readings []model.ParquetMeasurement, size int) iter.Seq2[[]model.ParquetMeasurement, error] {
	return func(yield func([]model.ParquetMeasurement, error) bool) {
		for page := range slices.Chunk(readings, size) {
			if !yield(page, nil) {
				return
			}
		}
	}
}

func mustEncode(t *testing.T, readings []model.ParquetMeasurement, page int) Part {
	t.Helper()
	part, err := EncodePart(pagesOf(readings, page))
	require.NoError(t, err)
	return part
}

func mustRead(t *testing.T, data []byte) (out []model.ParquetMeasurement) {
	t.Helper()
	for m, err := range ReadPart(bytes.NewReader(data), int64(len(data))) {
		require.NoError(t, err)
		out = append(out, m)
	}
	return out
}

func TestV1RoundTrip(t *testing.T) {
	for name, readings := range map[string][]model.ParquetMeasurement{"extremes": extremes(), "fleet": fleet(12_345)} {
		part := mustEncode(t, readings, 1000)
		assert.Equal(t, len(readings), part.Count, name)
		assert.Equal(t, readings[0].MeasurementKey, part.First, name)
		assert.Equal(t, readings[len(readings)-1].MeasurementKey, part.Last, name)
		assert.True(t, assert.ObjectsAreEqual(readings, mustRead(t, part.Data)), "%s changed on the way", name)
	}
	assert.Equal(t, Part{}, mustEncode(t, nil, 1))
}

func TestV1Schema(t *testing.T) {
	data := mustEncode(t, extremes(), 100).Data
	f, err := parquet.OpenFile(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	var got []string
	for _, c := range f.Metadata().Schema[1:] {
		got = append(got, fmt.Sprintf("%d %s %s %s %s", c.FieldID, c.Name, c.RepetitionType.V, c.Type.V, c.LogicalType.String()))
	}
	assert.Equal(t, []string{
		"1 tenant_id REQUIRED BYTE_ARRAY STRING",
		"2 occurred_time REQUIRED INT64 TIMESTAMP(isAdjustedToUTC=true,unit=MICROS)",
		"3 payload_id REQUIRED BYTE_ARRAY ",
		"4 event_id REQUIRED BYTE_ARRAY ",
		"5 device_token REQUIRED BYTE_ARRAY STRING",
		"6 event_type REQUIRED INT64 INT(64,true)",
		"7 name REQUIRED BYTE_ARRAY STRING",
		"8 value OPTIONAL FIXED_LEN_BYTE_ARRAY DECIMAL(20,8)",
		"9 text_value OPTIONAL BYTE_ARRAY STRING",
		"10 classifier OPTIONAL INT64 INT(64,true)",
		"11 unit OPTIONAL BYTE_ARRAY STRING",
		"12 data_type OPTIONAL BYTE_ARRAY STRING",
	}, got)
}

// The bytes depend on the readings taken and on nothing else.
func TestDeterministicBytes(t *testing.T) {
	readings := append(extremes()[:9:9], fleet(20_000)[200:]...)
	for i := range readings {
		readings[i].TenantID = "acme"
	}
	want := mustEncode(t, readings, 2000).Data
	assert.Equal(t, goldenDigests[EncoderVersion], fmt.Sprintf("%x", sha256.Sum256(want)))
	mustEncode(t, fleet(3000), 100) // other work in this process
	assert.True(t, bytes.Equal(want, mustEncode(t, readings, 777).Data), "page cuts or earlier work changed the bytes")

	full, err := encodePart(pagesOf(readings, 2000), 900_000, groupBytes)
	require.NoError(t, err)
	require.Less(t, full.Count, len(readings))
	again, err := encodePart(pagesOf(readings[:full.Count], 500), 900_000, groupBytes)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(full.Data, again.Data), "a full part differs from the same readings alone")
}

// Text that does not compress leaves only the allowances between the readings
// and the limit, so a footer nobody counted shows at some of these limits.
func TestPartWithinLimitIncludingFooter(t *testing.T) {
	random := rand.NewChaCha8([32]byte{1})
	readings := fleet(4000)
	for i := range readings {
		text := make([]byte, 1500)
		_, _ = random.Read(text)
		for k := range text {
			text[k] &= 0x7f
		}
		readings[i].TextValue = new(string(text))
	}
	for limit := 300_000; limit < 900_000; limit += 7_001 {
		var taken, parts int
		for rest := readings; len(rest) > 0 && parts < 3; parts++ {
			part, err := encodePart(pagesOf(rest, 100), limit, 64<<10)
			require.NoError(t, err, "limit %d", limit)
			require.LessOrEqual(t, len(part.Data), limit)
			require.Greater(t, len(part.Data), limit-150_000, "limit %d leaves too much unused", limit)
			require.Equal(t, rest[part.Count-1].MeasurementKey, part.Last)
			taken, rest = taken+part.Count, rest[part.Count:]
		}
		require.Less(t, taken, len(readings))
	}
}

func TestPartEndsWithTheUTCDay(t *testing.T) {
	readings := fleet(10)
	for i := range readings[5:] {
		// Midnight UTC, spelled in a zone where it is still the day before.
		readings[5+i].OccurredTime = testDay.Add(24 * time.Hour).In(time.FixedZone("", -5*3600))
	}
	part := mustEncode(t, readings, 3)
	assert.Equal(t, 5, part.Count)
	assert.Len(t, mustRead(t, part.Data), 5)
	assert.Equal(t, 5, mustEncode(t, readings[5:], 3).Count)
}

func TestRefusedReadingIsNamed(t *testing.T) {
	for name, spoil := range map[string]func(r []model.ParquetMeasurement){
		"nanoseconds":      func(r []model.ParquetMeasurement) { r[2].OccurredTime = r[2].OccurredTime.Add(1) },
		"out of order":     func(r []model.ParquetMeasurement) { r[2].OccurredTime = r[2].OccurredTime.Add(-time.Second) },
		"repeated key":     func(r []model.ParquetMeasurement) { r[2].MeasurementKey = r[1].MeasurementKey },
		"another tenant":   func(r []model.ParquetMeasurement) { r[2].TenantID = "other" },
		"invalid text":     func(r []model.ParquetMeasurement) { r[2].Name = "\xff" },
		"not a number":     func(r []model.ParquetMeasurement) { r[2].Value = new("NaN") },
		"13 whole digits":  func(r []model.ParquetMeasurement) { r[2].Value = new("1000000000000.00000000") },
		"9 decimal places": func(r []model.ParquetMeasurement) { r[2].Value = new("0.000000001") },
		"other spelling":   func(r []model.ParquetMeasurement) { r[2].Value = new("01.50000000") },
		"negative zero":    func(r []model.ParquetMeasurement) { r[2].Value = new("-0.00000000") },
		"exponent":         func(r []model.ParquetMeasurement) { r[2].Value = new("1e3") },
	} {
		readings := fleet(4)
		spoil(readings)
		part, err := EncodePart(pagesOf(readings, 2))
		var refused *ReadingError
		if assert.ErrorAs(t, err, &refused, name) {
			assert.Equal(t, readings[2].MeasurementKey, refused.MeasurementKey, name)
		}
		assert.Empty(t, part.Data, name)
	}

	broken := errors.New("page")
	_, err := EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) {
		_ = yield(fleet(4), nil) && yield(nil, broken)
	})
	assert.ErrorIs(t, err, broken)
}

func TestReadingLargerThanAPart(t *testing.T) {
	noise := make([]byte, 100_000)
	_, _ = rand.NewChaCha8([32]byte{2}).Read(noise)
	readings := fleet(3)
	readings[1].TextValue = new(fmt.Sprintf("%x", noise)) // about 100 kB compressed
	encode := func(r []model.ParquetMeasurement) (Part, error) { return encodePart(pagesOf(r, 3), 60_000, 8<<10) }
	part, err := encode(readings)
	require.NoError(t, err)
	assert.Equal(t, 1, part.Count, "the readings before it are not held back")
	_, err = encode(readings[1:])
	var large *model.MeasurementTooLarge
	require.ErrorAs(t, err, &large)
	assert.Equal(t, readings[1].MeasurementKey, large.MeasurementKey)
	assert.Greater(t, large.Size, int64(60_000))

	readings[1].TextValue = new(strings.Repeat("compressible ", 20_000))
	part, err = encode(readings[1:])
	require.NoError(t, err)
	assert.Equal(t, readings[1:1+part.Count], mustRead(t, part.Data))
}

// BenchmarkFullPart reports the size of a reading and the peak heap of one full
// part. DC_PARQUET_OUT keeps the file, for a look with another reader.
func BenchmarkFullPart(b *testing.B) {
	readings := fleet(400_000)
	defer debug.SetGCPercent(debug.SetGCPercent(5)) // keep garbage out of the peak
	runtime.GC()
	var before, now runtime.MemStats
	runtime.ReadMemStats(&before)
	var peak uint64
	var part Part
	for b.Loop() {
		var err error
		part, err = EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) {
			for page := range slices.Chunk(readings, 2000) {
				runtime.ReadMemStats(&now)
				peak = max(peak, now.HeapAlloc-before.HeapAlloc)
				if !yield(page, nil) {
					return
				}
			}
		})
		if err != nil || part.Count == len(readings) {
			b.Fatal("not a full part", err)
		}
	}
	b.ReportMetric(float64(peak)/(1<<20), "peak-MiB")
	b.ReportMetric(float64(len(part.Data))/float64(part.Count), "file-B/reading")
	b.ReportMetric(float64(len(part.Data))/(1<<20), "file-MiB")
	if out := os.Getenv("DC_PARQUET_OUT"); out != "" {
		if err := os.WriteFile(out, part.Data, 0o600); err != nil {
			b.Fatal(err)
		}
	}
}
