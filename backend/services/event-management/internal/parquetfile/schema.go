// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package parquetfile turns stored measurements into the V1 Parquet files of the
// tenant export, and reads such files back.
//
// Pattern-exempt: the file format of one export, used only by its worker.
package parquetfile

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-event-management/model"
)

// row is the V1 schema. Field ids and order are a published contract: a new
// column is nullable, goes last and takes a fresh id.
type row struct {
	TenantID     string   `parquet:"tenant_id,id(1),dict"`
	OccurredTime int64    `parquet:"occurred_time,id(2),delta,timestamp(microsecond:utc)"`
	PayloadID    []byte   `parquet:"payload_id,id(3),plain"`
	EventID      []byte   `parquet:"event_id,id(4),plain"`
	DeviceToken  string   `parquet:"device_token,id(5),dict"`
	EventType    int64    `parquet:"event_type,id(6),dict"`
	Name         string   `parquet:"name,id(7),dict"`
	Value        *decimal `parquet:"value,id(8),optional,plain,decimal(8:20)"`
	TextValue    *string  `parquet:"text_value,id(9),optional,plain"`
	Classifier   *int64   `parquet:"classifier,id(10),optional,dict"`
	Unit         *string  `parquet:"unit,id(11),optional,dict"`
	DataType     *string  `parquet:"data_type,id(12),optional,dict"`
}

// ReadingError names a reading that has no exact V1 form, or that breaks the
// order the encoder was promised. Retrying the same reading cannot succeed.
type ReadingError struct {
	model.MeasurementKey
	Reason string
}

func (e *ReadingError) Error() string {
	return fmt.Sprintf("measurement %v/%x: %s", e.OccurredTime, e.PayloadID, e.Reason)
}

func toRow(m *model.ParquetMeasurement) (row, error) {
	r := row{
		TenantID: m.TenantID, OccurredTime: m.OccurredTime.UnixMicro(), PayloadID: m.PayloadID,
		EventID: m.EventID, DeviceToken: m.DeviceToken, EventType: m.EventType, Name: m.Name,
		TextValue: m.TextValue, Classifier: m.Classifier, Unit: m.Unit, DataType: m.DataType,
	}
	fail := func(reason string) (row, error) { return row{}, &ReadingError{m.MeasurementKey, reason} }
	if !time.UnixMicro(r.OccurredTime).Equal(m.OccurredTime) {
		return fail("occurred_time is not a whole microsecond in range")
	}
	for _, s := range []*string{&m.TenantID, &m.DeviceToken, &m.Name, m.TextValue, m.Unit, m.DataType} {
		if s != nil && !utf8.ValidString(*s) {
			return fail("text is not valid UTF-8")
		}
	}
	if m.Value != nil {
		d, err := parseDecimal(*m.Value)
		if err != nil {
			return fail(err.Error())
		}
		r.Value = &d
	}
	return r, nil
}

func (r *row) measurement() (model.ParquetMeasurement, error) {
	m := model.ParquetMeasurement{
		MeasurementKey: model.MeasurementKey{OccurredTime: time.UnixMicro(r.OccurredTime).UTC(), PayloadID: r.PayloadID},
		TenantID:       r.TenantID, EventID: r.EventID, DeviceToken: r.DeviceToken, EventType: r.EventType, Name: r.Name,
		TextValue: r.TextValue, Classifier: r.Classifier, Unit: r.Unit, DataType: r.DataType,
	}
	if r.Value != nil {
		text, err := r.Value.text()
		if err != nil {
			return m, &ReadingError{m.MeasurementKey, err.Error()}
		}
		m.Value = &text
	}
	return m, nil
}

// decimal is the unscaled numeric(20,8), big-endian two's complement in the
// fewest bytes that hold 20 digits, which is the width Iceberg requires.
type decimal [9]byte

const (
	fractionDigits = 8
	fractionUnit   = 100_000_000
	integerLimit   = 1_000_000_000_000
)

var errDecimal = errors.New("value is not a decimal(20,8)")

// parseDecimal accepts only the spelling PostgreSQL gives a numeric(20,8), so
// that text() returns the very same text. NaN, which the column admits, fails.
func parseDecimal(s string) (d decimal, err error) {
	digits, negative := strings.CutPrefix(s, "-")
	whole, frac, _ := strings.Cut(digits, ".")
	i, err1 := strconv.ParseUint(whole, 10, 64)
	f, err2 := strconv.ParseUint(frac, 10, 64)
	if err1 != nil || err2 != nil || len(frac) != fractionDigits || i >= integerLimit {
		return d, errDecimal
	}
	hi, lo := bits.Mul64(i, fractionUnit)
	lo, carry := bits.Add64(lo, f, 0)
	hi += carry
	if negative {
		hi, lo = negate(hi, lo)
	}
	d[0] = byte(hi)
	for n := range 8 {
		d[8-n] = byte(lo >> (8 * n))
	}
	if back, err := d.text(); err != nil || back != s {
		return d, errDecimal
	}
	return d, nil
}

func (d decimal) text() (string, error) {
	hi, lo, sign := uint64(int64(int8(d[0]))), uint64(0), ""
	for _, b := range d[1:] {
		lo = lo<<8 | uint64(b)
	}
	if d[0]&0x80 != 0 {
		sign = "-"
		hi, lo = negate(hi, lo)
	}
	i, f := bits.Div64(hi, lo, fractionUnit)
	if i >= integerLimit {
		return "", errDecimal
	}
	return fmt.Sprintf("%s%d.%0*d", sign, i, fractionDigits, f), nil
}

func negate(hi, lo uint64) (uint64, uint64) {
	lo, borrow := bits.Sub64(0, lo, 0)
	hi, _ = bits.Sub64(0, hi, borrow)
	return hi, lo
}
