// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"iter"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/klauspost/compress/zstd"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
)

// EncoderVersion names the exact bytes EncodePart makes of given readings. Raise
// it with every change of those bytes, a library upgrade included: a run frozen
// by one version can only be finished by the same version.
const EncoderVersion = 1

// MaxPartBytes bounds one finished file, footer included.
const MaxPartBytes = 16 << 20

// groupBytes bounds the uncompressed size of a row group, unless a single
// reading is larger. It bounds the working memory, and the space left unused
// at the end of a full part.
const groupBytes = 1 << 20

const pageBytes = 256 << 10

// Allowances around the uncompressed size of a group, for deciding that it fits
// before writing it. No text or id reaches a page header, index or the footer
// (see boundless), so these are independent of the readings.
const (
	rowOverhead   = 128 // fixed-width columns, length prefixes, dictionary indexes, levels
	groupOverhead = 4 << 10
	groupFooter   = 6 << 10
	fileFooter    = 4 << 10
)

// boundless columns carry no minimum and maximum: the values are of any length
// and, in time order, their ranges would let a reader skip nothing.
var boundless = []string{"tenant_id", "payload_id", "event_id", "device_token", "name", "text_value", "unit", "data_type"}

// Part is one finished file. The next part starts after Last.
type Part struct {
	Data        []byte
	Count       int
	First, Last model.MeasurementKey
}

// EncodePart fills one file from consecutive pages of one tenant's readings, in
// strict (occurred_time, payload_id) order. It stops taking readings when the
// file is full or the UTC day ends; the caller gives the rest to the next part.
// No readings give a Part without Data.
//
// The bytes depend only on EncoderVersion and the readings taken. How the pages
// were cut, and what followed the last reading taken, leave no trace, so a
// successor given exactly the same Count readings reproduces the file.
//
// A page error is returned as it is. A reading without an exact V1 form is a
// *ReadingError, one that needs more than a whole file a *model.MeasurementTooLarge.
func EncodePart(pages iter.Seq2[[]model.ParquetMeasurement, error]) (Part, error) {
	return encodePart(pages, MaxPartBytes, groupBytes)
}

func encodePart(pages iter.Seq2[[]model.ParquetMeasurement, error], maxPart, maxGroup int) (Part, error) {
	e, err := newEncoder(maxPart)
	if err != nil {
		return Part{}, err
	}
	defer e.zstd.Close()
	var tenant string
	var last model.MeasurementKey
	var day time.Time
	full := false
fill:
	for page, err := range pages {
		if err != nil {
			return Part{}, err
		}
		for i := range page {
			m := &page[i]
			if d := m.OccurredTime.UTC().Truncate(24 * time.Hour); day.IsZero() {
				tenant, day = m.TenantID, d
			} else if m.TenantID != tenant {
				return Part{}, &ReadingError{m.MeasurementKey, "belongs to another tenant"}
			} else if c := m.OccurredTime.Compare(last.OccurredTime); c < 0 || c == 0 && bytes.Compare(m.PayloadID, last.PayloadID) <= 0 {
				return Part{}, &ReadingError{m.MeasurementKey, "is not after the previous reading"}
			} else if !d.Equal(day) {
				break fill
			}
			r, err := toRow(m)
			if err != nil {
				return Part{}, err
			}
			size := r.size()
			if len(e.rows) > 0 && e.size+size > maxGroup {
				if full = !e.fits(); full {
					break fill
				}
				if err := e.flush(); err != nil {
					return Part{}, err
				}
			}
			last = m.MeasurementKey
			e.add(r, last, size)
		}
	}
	if len(e.rows) > 0 && !full && e.fits() {
		if err := e.flush(); err != nil {
			return Part{}, err
		}
	}
	return e.close()
}

type encoder struct {
	maxPart int
	out     bytes.Buffer
	zstd    *zstd.Encoder
	writer  *parquet.GenericWriter[row]
	groups  int
	part    Part

	// The row group being filled.
	rows        []row
	size        int
	first, last model.MeasurementKey
}

func newEncoder(maxPart int) (*encoder, error) {
	// One encoder per part, used by one goroutine: what this process
	// compressed before cannot influence the bytes. The window covers a page;
	// the default one would hold as much memory as the finished file.
	z, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(pageBytes),
		zstd.WithEncoderCRC(false), zstd.WithZeroFrames(true))
	if err != nil {
		return nil, err
	}
	e := &encoder{maxPart: maxPart, zstd: z}
	options := []parquet.WriterOption{
		parquet.Compression(codec{z}),
		// The default would name the version of the library in this binary.
		parquet.CreatedBy("devicechain", strconv.Itoa(EncoderVersion)+".0.0", "parquetfile"),
		parquet.DataPageVersion(2),
		parquet.DataPageStatistics(false),
		parquet.PageBufferSize(pageBytes),
	}
	for _, c := range boundless {
		options = append(options, parquet.SkipPageBounds(c))
	}
	e.writer = parquet.NewGenericWriter[row](&e.out, options...)
	return e, nil
}

// size is at least what the row adds to its group before compression.
func (r *row) size() int {
	n := rowOverhead + len(r.TenantID) + len(r.PayloadID) + len(r.EventID) + len(r.DeviceToken) + len(r.Name)
	for _, s := range []*string{r.TextValue, r.Unit, r.DataType} {
		if s != nil {
			n += len(*s)
		}
	}
	return n
}

func (e *encoder) add(r row, key model.MeasurementKey, size int) {
	if len(e.rows) == 0 {
		e.first = key
	}
	e.rows, e.size, e.last = append(e.rows, r), e.size+size, key
}

// fits decides from the worst case, as a written group cannot be taken back. The
// first group is always tried: compression may make room for a huge reading.
func (e *encoder) fits() bool {
	worst := e.out.Len() + e.size + e.size/128 + groupOverhead + (e.groups+1)*groupFooter + fileFooter
	return e.groups == 0 || worst <= e.maxPart
}

// flush writes the rows in a single call: the writer cuts its pages by call.
func (e *encoder) flush() error {
	if e.groups == 0 {
		// Growing by doubling would hold up to three times the file.
		e.out.Grow(e.maxPart)
		e.part.First = e.first
	}
	if _, err := e.writer.Write(e.rows); err != nil {
		return err
	}
	if err := e.writer.Flush(); err != nil {
		return err
	}
	e.groups++
	e.part.Count += len(e.rows)
	e.part.Last = e.last
	clear(e.rows)
	e.rows, e.size = e.rows[:0], 0
	return nil
}

func (e *encoder) close() (Part, error) {
	if e.groups == 0 {
		return Part{}, nil
	}
	if err := e.writer.Close(); err != nil {
		return Part{}, err
	}
	if n := e.out.Len(); n > e.maxPart {
		if e.part.Count == 1 {
			return Part{}, &model.MeasurementTooLarge{MeasurementKey: e.part.First, Size: int64(n)}
		}
		return Part{}, fmt.Errorf("encoder allowances are wrong: %d readings made %d bytes", e.part.Count, n)
	}
	e.part.Data = e.out.Bytes()
	return e.part, nil
}

// codec compresses with the encoder of one part.
type codec struct{ *zstd.Encoder }

func (codec) String() string                            { return "ZSTD" }
func (codec) CompressionCodec() format.CompressionCodec { return format.Zstd }
func (c codec) Encode(dst, src []byte) ([]byte, error)  { return c.EncodeAll(src, dst[:0]), nil }
func (codec) Decode(dst, src []byte) ([]byte, error)    { return nil, errors.ErrUnsupported }

// ReadPart gives back the readings of a file made by EncodePart, in order and
// without their BatchID, which is not part of the file. It holds one page of
// every column, not the file. The caller has verified the file's digest.
func ReadPart(file io.ReaderAt, size int64) iter.Seq2[model.ParquetMeasurement, error] {
	return func(yield func(model.ParquetMeasurement, error) bool) {
		f, err := parquet.OpenFile(file, size)
		if err != nil {
			yield(model.ParquetMeasurement{}, err)
			return
		}
		if want := parquet.SchemaOf(row{}); !parquet.EqualNodes(want, f.Schema()) {
			yield(model.ParquetMeasurement{}, errors.New("not a V1 measurement file"))
			return
		}
		r := parquet.NewGenericReader[row](f)
		defer r.Close()
		rows := make([]row, 256)
		for {
			clear(rows)
			n, err := r.Read(rows)
			for i := range rows[:n] {
				m, err := rows[i].measurement()
				if !yield(m, err) || err != nil {
					return
				}
			}
			if err == io.EOF {
				return
			}
			if err != nil {
				yield(model.ParquetMeasurement{}, err)
				return
			}
		}
	}
}
