// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// wave is a series with a reading every two hours, but for the third day.
func wave(w Window, low, high float64) Figures {
	out := Figures{Readings: 5000, Min: low, Avg: low/2 + high/2, Max: high}
	for i := range 84 {
		if i >= 24 && i < 36 {
			continue
		}
		mid := low + (high-low)*(0.5+0.35*math.Sin(float64(i)/6))
		out.Points = append(out.Points, Point{At: w.From.Add(time.Duration(2*i+1) * time.Hour), Min: mid - (high-low)*0.1, Avg: mid, Max: mid + (high-low)*0.1})
	}
	return out
}

func aReport(t *testing.T) *Content {
	w := aWindow(t)
	flat := Figures{Readings: 84, Min: 5, Avg: 5, Max: 5}
	for i := range 84 {
		flat.Points = append(flat.Points, Point{At: w.From.Add(time.Duration(2*i+1) * time.Hour), Min: 5, Avg: 5, Max: 5})
	}
	lone := Figures{Readings: 3, Min: -2, Avg: 1, Max: 4, Points: []Point{{At: w.From.Add(75 * time.Hour), Min: -2, Avg: 1, Max: 4}}}
	return &Content{Title: "Planta de Alcalá", Version: 3, Window: w, DetailViews: true, NotIncluded: []string{"Site map", "Energy flow"}, Rows: []Row{
		{Widget: "Boiler", Device: "pump-1", Measurement: "temp", Unit: "°C", Decimals: 1, Figures: wave(w, 18, 74)},
		{Device: "pump-2", Measurement: "flow", Unit: "m³/h", Decimals: -1, Figures: flat},
		{Device: "pump-3", Measurement: "level", Decimals: -1, Figures: lone},
		{Device: "pump-4", Measurement: "level", Decimals: -1},
		{Device: "pump-1", Measurement: "mode", Decimals: -1, Figures: Figures{Text: true}},
		{Widget: "A name that is far longer than a line of the page, so that it has to go on below: " + strings.Repeat("compressor hall ", 6),
			Device: "pump-5", Measurement: "pressure", Unit: "bar", Decimals: 2, Figures: wave(w, -3, 12)},
		{Device: "pump-6", Measurement: "huge", Decimals: -1, Figures: wave(w, -math.MaxFloat64/4, math.MaxFloat64/4)},
	}}
}

// pages are a PDF's page contents, decompressed.
func pages(t *testing.T, pdf []byte) string {
	var out strings.Builder
	for _, m := range regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`).FindAllSubmatch(pdf, -1) {
		if r, err := zlib.NewReader(bytes.NewReader(m[1])); err == nil {
			part, err := io.ReadAll(r)
			require.NoError(t, err)
			if bytes.Contains(part, []byte(" Td ")) {
				out.Write(part)
			}
		}
	}
	return out.String()
}

func TestPDFDrawsEveryKindOfSeries(t *testing.T) {
	content := aReport(t)
	letter := Letter{Report: "Informe semanal", Owner: "ana@x.io"}
	got, err := PDF(content, letter)
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(got, []byte("%PDF-1.")))
	require.Contains(t, string(got), "/Count 2", "pages")
	require.Contains(t, string(got), "/CreationDate (D:20270607070000", "the time of the report, not of the drawing")
	drawn := pages(t, got)
	require.NotEmpty(t, drawn)
	require.NotRegexp(t, "NaN|Inf|p\x00a\x00g\x00e\x00s\x00}", drawn)
	// To look at the pages: DC_REPORT_PDF=<file> go test -run TestPDFDrawsEveryKindOfSeries
	if path := os.Getenv("DC_REPORT_PDF"); path != "" {
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}

	again, err := PDF(content, letter)
	require.NoError(t, err)
	require.True(t, bytes.Equal(got, again), "the same content gives the same bytes")

	empty, err := PDF(&Content{Title: "Plant", Window: aWindow(t)}, Letter{Report: "r", Owner: "o", Test: true, Late: true})
	require.NoError(t, err)
	require.Contains(t, string(empty), "/Count 1")
}

// The figures come from devices, so any number may be among them.
func TestPDFDrawsTheLargestNumbers(t *testing.T) {
	w := aWindow(t)
	for _, v := range [][2]float64{{math.MaxFloat64, math.MaxFloat64}, {-math.MaxFloat64, math.MaxFloat64}, {0, math.SmallestNonzeroFloat64}, {0, 0}} {
		p := Point{At: w.From.Add(time.Hour), Min: v[0], Avg: v[0]/2 + v[1]/2, Max: v[1]}
		q := p
		q.At = w.From.Add(3 * time.Hour)
		got, err := PDF(&Content{Title: "t", Window: w, Rows: []Row{{Decimals: -1, Figures: Figures{Readings: 2, Min: p.Min, Avg: p.Avg, Max: p.Max, Points: []Point{p, q}}}}}, Letter{Report: "r", Owner: "o"})
		require.NoError(t, err)
		require.NotRegexp(t, "NaN|Inf", pages(t, got), "%v", v)
	}
}

func TestPDFRefusesWhatItsFontsLack(t *testing.T) {
	for name, change := range map[string]func(*Content, *Letter){
		"arabic device":       func(c *Content, _ *Letter) { c.Rows[0].Device = "مضخة" },
		"korean unit":         func(c *Content, _ *Letter) { c.Rows[0].Unit = "도" },
		"emoji title":         func(c *Content, _ *Letter) { c.Title = "Plant \U0001F525" },
		"first beyond 16 bit": func(c *Content, _ *Letter) { c.Title = "\U00010000" },
		"skipped widget":      func(c *Content, _ *Letter) { c.NotIncluded = []string{"แผนที่"} },
		"no font has both":    func(c *Content, l *Letter) { l.Report, c.Title = "每周报告", "Łódź" },
	} {
		t.Run(name, func(t *testing.T) {
			content, letter := aReport(t), Letter{Report: "r", Owner: "o"}
			change(content, &letter)
			_, err := PDF(content, letter)
			require.ErrorIs(t, err, ErrNotDrawable)
		})
	}
}

// A report with Chinese anywhere in it is drawn in the second font, and any other in the first.
func TestPDFDrawsChinese(t *testing.T) {
	box := regexp.MustCompile(`/FontBBox \[[^]]+\]`)
	for name, change := range map[string]func(*Content, *Letter){
		"report name":                         func(_ *Content, l *Letter) { l.Report = "每周报告：一号水泵房" },
		"device":                              func(c *Content, _ *Letter) { c.Rows[0].Device = "水泵" },
		"unit":                                func(c *Content, _ *Letter) { c.Rows[0].Unit = "度" },
		"skipped widget":                      func(c *Content, _ *Letter) { c.NotIncluded = []string{"地图"} },
		"longer than a line, without a space": func(c *Content, _ *Letter) { c.Title = strings.Repeat("一号水泵房温度", 40) },
	} {
		t.Run(name, func(t *testing.T) {
			content, letter := aReport(t), Letter{Report: "r", Owner: "o"}
			latin, err := PDF(content, letter)
			require.NoError(t, err)
			change(content, &letter)
			chinese, err := PDF(content, letter)
			require.NoError(t, err)
			require.Less(t, len(chinese), 200_000, "only the characters used are in the file")
			again, err := PDF(content, letter)
			require.NoError(t, err)
			require.True(t, bytes.Equal(chinese, again))
			require.NotEqual(t, box.Find(latin), box.Find(chinese), "another font")
		})
	}
}

// The font is a file nobody can read in a review, so what was reviewed is what is embedded.
func TestTheChineseFontIsTheOneDescribed(t *testing.T) {
	require.Equal(t, "c7d4a6ac2c365c9111de1396dada6364b8618fb87eb5385bda8830fd48aa7043", fmt.Sprintf("%x", sha256.Sum256(notoSansSC)))
}

func TestTheFontDrawsTheLanguagesItIsFor(t *testing.T) {
	require.True(t, fonts[0].canDraw("Año, größe, Ελληνικά, Привіт, Łódź, m³/h, °C, µg, Ω, – … € “x”"))
	require.False(t, fonts[0].canDraw("水"))
	require.Greater(t, len(fonts[0].drawable()), 2500)
	require.True(t, fonts[1].canDraw("水泵温度（℃）：正常，压力 3.5 bar。Año größe m³/h µg Ω – …"))
	require.Greater(t, len(fonts[1].drawable()), 30000)
}

func TestALineBreaksWhereNoReadingsAre(t *testing.T) {
	at := func(hours ...int) []Point {
		var out []Point
		for _, h := range hours {
			out = append(out, Point{At: time.Unix(int64(h)*3600, 0)})
		}
		return out
	}
	require.Empty(t, runs(nil, time.Hour))
	require.Equal(t, [][]Point{at(1, 2), at(4), at(6, 7)}, runs(at(1, 2, 4, 6, 7), time.Hour))
}

// The longest report there can be fits an email with room to spare, and is not slow.
func TestTheLargestReportStaysSmall(t *testing.T) {
	content := aReport(t)
	row := content.Rows[0]
	content.Rows = nil
	for range MaxSeries * 2 {
		content.Rows = append(content.Rows, row)
	}
	got, err := PDF(content, Letter{Report: "r", Owner: "o"})
	require.NoError(t, err)
	require.Less(t, len(got), 1<<20)
}
