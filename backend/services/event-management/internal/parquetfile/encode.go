// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetfile

import (
	"errors"
	"io"
	"iter"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/parquet-go/parquet-go"
)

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
