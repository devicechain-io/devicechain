// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"bytes"
	"encoding/csv"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func csvExample(t *testing.T) *Content {
	t.Helper()
	w := aWindow(t)
	return &Content{Window: w, Rows: []Row{{
		Ordinal: 3, Widget: "Tank", Device: "pump", Measurement: "temp", Unit: "°C",
		Figures: Figures{Readings: 2, Points: []Point{
			{Start: w.From.UTC().Add(-time.Hour), Min: -2, Avg: -1.23456789012345, Max: 0, Count: 2},
		}},
	}}}
}

func TestCSVByBoardPosition(t *testing.T) {
	c := csvExample(t)
	r := c.Rows[0]
	other := r
	other.Ordinal = 5
	flow := r
	flow.Measurement = "flow"
	last := r.Points[0]
	last.Start = c.Window.To.UTC().Add(-time.Hour)
	r.Points = append(r.Points, last)
	c.Rows = []Row{{Ordinal: 1, Figures: Figures{Text: true}}, {Ordinal: 2}, r, flow, other}

	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.Equal(t, "widget-003-2027-06-07.csv", files[0].Name)
	require.Equal(t, "widget-005-2027-06-07.csv", files[1].Name)
	header := "\ufeffwidget,device,measurement,unit,start,end,min,mean,max,count\r\n"
	first := "Tank,pump,temp,°C,2027-05-31T07:00:00+02:00,2027-05-31T08:00:00+02:00,-2,-1.23456789012345,0,2\r\n"
	final := "Tank,pump,temp,°C,2027-06-07T06:00:00+02:00,2027-06-07T07:00:00+02:00,-2,-1.23456789012345,0,2\r\n"
	require.Equal(t, header+strings.Replace(first, "temp", "flow", 1)+first+final, string(files[0].Data))
	require.Equal(t, header+first, string(files[1].Data))
	c.Rows = c.Rows[:2]
	files, err = EncodeCSV(c)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestCSVTimeChange(t *testing.T) {
	c := csvExample(t)
	c.Window = WindowEnding(time.Date(2027, 3, 28, 7, 30, 0, 0, c.Window.To.Location()), 1)
	c.Rows[0].Points[0].Start = time.Date(2027, 3, 28, 0, 45, 0, 0, time.UTC)
	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "widget-003-2027-03-28.csv", files[0].Name)
	require.Contains(t, string(files[0].Data), "2027-03-28T01:45:00+01:00,2027-03-28T03:00:00+02:00")
}

func TestCSVGuardsEveryTextColumn(t *testing.T) {
	c := csvExample(t)
	r := &c.Rows[0]
	r.Widget, r.Device, r.Measurement, r.Unit = "=1,\"x\"\n2", "+SUM(A1)", " \ufeff＠x", "\u3000－2+3"
	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 1)
	records, err := csv.NewReader(bytes.NewReader(files[0].Data)).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.Equal(t, []string{"'" + r.Widget, "'" + r.Device, "'" + r.Measurement, "'" + r.Unit}, records[1][:4])
	for _, s := range []string{"-1+cmd", "@x", "＝1", "\u00a0＋1", "\tcmd", "\rcmd", "\ncmd", " -1", "－5"} {
		require.Equal(t, "'"+s, csvText(s))
	}
	for _, s := range []string{"", "°C", "-12.5", "+3", "-.1e+2", "wind"} {
		require.Equal(t, s, csvText(s))
	}
}

func TestCSVRowLimit(t *testing.T) {
	c := csvExample(t)
	row := c.Rows[0]
	c.Rows = nil
	for i := range 10 {
		row.Ordinal = i + 1
		row.Points = make([]Point, 1000)
		for j := range row.Points {
			row.Points[j] = Point{Start: c.Window.From, Count: 1}
		}
		c.Rows = append(c.Rows, row)
	}
	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 10)
	for _, f := range files {
		require.Equal(t, 1001, bytes.Count(f.Data, []byte("\r\n")))
	}
	c.Rows[9].Points = append(row.Points, row.Points[0])
	files, err = EncodeCSV(c)
	require.ErrorIs(t, err, ErrCSVRows)
	require.Nil(t, files)
}

func TestCSVFileLimit(t *testing.T) {
	c := csvExample(t)
	for i := 4; i <= 22; i++ {
		r := c.Rows[0]
		r.Ordinal = i
		c.Rows = append(c.Rows, r)
	}
	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 20)
	c.Rows = append(c.Rows, Row{Ordinal: 23, Figures: c.Rows[0].Figures})
	files, err = EncodeCSV(c)
	require.ErrorIs(t, err, ErrCSVFiles)
	require.Nil(t, files)
}

func TestCSVByteLimits(t *testing.T) {
	c := csvExample(t)
	files, err := EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 1)
	c.Rows[0].Widget += strings.Repeat("a", 1<<20-len(files[0].Data))
	second := c.Rows[0]
	second.Ordinal++
	c.Rows = append(c.Rows, second)
	files, err = EncodeCSV(c)
	require.NoError(t, err)
	require.Len(t, files, 2)
	for _, f := range files {
		require.Len(t, f.Data, 1<<20)
	}
	c.Rows[0].Widget += "a"
	files, err = EncodeCSV(c)
	require.ErrorIs(t, err, ErrCSVFileBytes)
	require.Nil(t, files)

	c.Rows[0].Widget = ""
	third := c.Rows[0]
	third.Ordinal = 5
	c.Rows = append(c.Rows, third)
	files, err = EncodeCSV(c)
	require.NoError(t, err)
	c.Rows[0].Widget = strings.Repeat("a", 2<<20+1-len(files[0].Data)-len(files[1].Data)-len(files[2].Data))
	files, err = EncodeCSV(c)
	require.ErrorIs(t, err, ErrCSVTotalBytes)
	require.Nil(t, files)
}

func TestCSVRefusesNonFinite(t *testing.T) {
	c := csvExample(t)
	c.Rows[0].Points[0].Avg = math.Inf(-1)
	files, err := EncodeCSV(c)
	require.ErrorIs(t, err, ErrCSVInterval)
	require.Nil(t, files)
}
