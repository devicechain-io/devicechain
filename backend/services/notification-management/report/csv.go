// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-notification-management/model"
)

const (
	maxCSVFiles      = 20
	maxCSVRows       = 10_000
	maxCSVFileBytes  = 1 << 20
	maxCSVTotalBytes = 2 << 20
)

// A refusal applies to the whole set. Callers can explain the specific limit without
// including any dashboard data in a diagnostic.
var (
	ErrCSVFiles      = errors.New("report CSV exceeds 20 files")
	ErrCSVRows       = errors.New("report CSV exceeds 10,000 interval rows")
	ErrCSVFileBytes  = errors.New("report CSV exceeds 1 MiB in one file")
	ErrCSVTotalBytes = errors.New("report CSV exceeds 2 MiB in total")
	ErrCSVInterval   = errors.New("invalid report CSV interval")
)

// CSVFile is one widget's complete interval table, including the UTF-8 BOM.
type CSVFile = model.ReportCSVFile

type intervalRow struct {
	row   *Row
	point Point
}

// EncodeCSV consumes Reader.Read's board-ordered rows. A widget with no numeric
// intervals produces no file. Any failure discards all files.
func EncodeCSV(content *Content) ([]CSVFile, error) {
	var files []CSVFile
	total, count := 0, 0
	rows := content.Rows
	for len(rows) > 0 {
		ordinal := rows[0].Ordinal
		var intervals []intervalRow
		for len(rows) > 0 && rows[0].Ordinal == ordinal {
			row := &rows[0]
			rows = rows[1:]
			if row.Text {
				continue
			}
			if len(row.Points) > maxCSVRows-count {
				return nil, ErrCSVRows
			}
			count += len(row.Points)
			for _, p := range row.Points {
				intervals = append(intervals, intervalRow{row, p})
			}
		}
		if len(intervals) == 0 {
			continue
		}
		if len(files) >= maxCSVFiles {
			return nil, ErrCSVFiles
		}
		slices.SortFunc(intervals, func(a, b intervalRow) int {
			if order := a.point.Start.Compare(b.point.Start); order != 0 {
				return order
			}
			return cmp.Compare(a.row.Measurement, b.row.Measurement)
		})
		data, err := widgetCSV(content.Window, intervals, maxCSVTotalBytes-total)
		if err != nil {
			return nil, err
		}
		name := fmt.Sprintf("widget-%03d-%s.csv", ordinal, content.Window.To.Format(time.DateOnly))
		files = append(files, CSVFile{Name: name, Data: data})
		total += len(data)
	}
	return files, nil
}

type csvBuffer struct {
	buf       bytes.Buffer
	remaining int
}

func (b *csvBuffer) Write(p []byte) (int, error) {
	if len(p) > maxCSVFileBytes-b.buf.Len() {
		return 0, ErrCSVFileBytes
	}
	if len(p) > b.remaining-b.buf.Len() {
		return 0, ErrCSVTotalBytes
	}
	return b.buf.Write(p)
}

func widgetCSV(window Window, intervals []intervalRow, remaining int) ([]byte, error) {
	out := &csvBuffer{remaining: remaining}
	w := csv.NewWriter(out)
	write := func(fields ...string) error {
		// UseCRLF would also rewrite embedded newlines and discard bare CRs.
		// Replace just the record terminator, charging its extra byte too.
		if err := w.Write(fields); err != nil {
			return err
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return err
		}
		out.buf.Truncate(out.buf.Len() - 1)
		_, err := out.Write([]byte("\r\n"))
		return err
	}
	if err := write("\ufeffwidget", "device", "measurement", "unit", "start", "end", "min", "mean", "max", "count"); err != nil {
		return nil, err
	}

	zone := window.To.Location()
	interval := intervalFor(window)
	for _, item := range intervals {
		r, p := item.row, item.point
		start, end := p.Start, p.Start.Add(interval)
		if start.Before(window.From) {
			start = window.From
		}
		if end.After(window.To) {
			end = window.To
		}
		if !start.Before(end) || p.Count <= 0 {
			return nil, ErrCSVInterval
		}
		for _, v := range []float64{p.Min, p.Avg, p.Max} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, ErrCSVInterval
			}
		}
		if len(r.Widget)+len(r.Device)+len(r.Measurement)+len(r.Unit) > maxCSVFileBytes {
			return nil, ErrCSVFileBytes
		}
		if err := write(csvText(r.Widget), csvText(r.Device), csvText(r.Measurement), csvText(r.Unit),
			start.In(zone).Format(time.RFC3339), end.In(zone).Format(time.RFC3339),
			strconv.FormatFloat(p.Min, 'g', -1, 64), strconv.FormatFloat(p.Avg, 'g', -1, 64),
			strconv.FormatFloat(p.Max, 'g', -1, 64), strconv.FormatInt(p.Count, 10)); err != nil {
			return nil, err
		}
	}
	return out.buf.Bytes(), nil
}

// Mirror widget-sdk/src/export-csv.ts, also guarding a leading LF.
var plainNumber = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

func csvText(s string) string {
	lead := strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
	first, _ := utf8.DecodeRuneInString(lead)
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\r") || strings.HasPrefix(s, "\n") ||
		strings.ContainsRune("=+-@＝＋－＠", first) && !plainNumber.MatchString(s) {
		return "'" + s
	}
	return s
}
