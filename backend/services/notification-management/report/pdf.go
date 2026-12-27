// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"codeberg.org/go-pdf/fpdf"
)

// ErrNotDrawable means the report has text that no one of the PDF's fonts has all characters for.
var ErrNotDrawable = errors.New("the report has text its fonts cannot draw")

// Millimetres on an A4 page.
const (
	pageWidth, pageHeight = 210.0, 297.0
	margin                = 15.0
	textWidth             = pageWidth - 2*margin
	bottom                = pageHeight - 18
	axisWidth             = 22.0 // left of a chart, for its values
	chartHeight           = 30.0
)

type colour struct{ r, g, b int }

var (
	ink   = colour{28, 36, 48}
	muted = colour{86, 96, 114}
	rule  = colour{215, 220, 228}
	band  = colour{205, 222, 246}
	trace = colour{29, 91, 178}
)

type drawing struct {
	*fpdf.Fpdf
	font    *font
	missing bool // some text could not be drawn
}

// PDF draws the report on A4 pages: the figures of each series and its course over the period. The
// same content gives the same bytes. It fails with ErrNotDrawable rather than leave a character out.
func PDF(content *Content, letter Letter) ([]byte, error) {
	for _, f := range fonts {
		if pdf, err := f.draw(content, letter); !errors.Is(err, ErrNotDrawable) {
			return pdf, err
		}
	}
	return nil, ErrNotDrawable
}

func (f *font) draw(content *Content, letter Letter) (pdf []byte, err error) {
	// The library panics on some input. This service also delivers alarms, so it must not end here.
	defer func() {
		if p := recover(); p != nil {
			pdf, err = nil, fmt.Errorf("drawing a board report: panic: %v", p)
		}
	}()
	d := &drawing{Fpdf: fpdf.New("P", "mm", "A4", ""), font: f}
	d.SetCatalogSort(true)
	d.SetCreationDate(content.Window.To)
	d.SetModificationDate(content.Window.To)
	d.SetTitle(clean(letter.Report), true)
	d.SetLang("en")
	d.SetMargins(margin, margin, margin)
	d.SetAutoPageBreak(false, 0)
	d.AddUTF8FontFromBytes("body", "", f.data)
	d.AliasNbPages("{pages}")
	d.SetFooterFunc(func() {
		d.SetXY(margin, pageHeight-12)
		d.style(8, muted)
		d.CellFormat(textWidth, 4, fmt.Sprintf("%d / {pages}", d.PageNo()), "", 0, "R", false, 0, "")
	})
	d.AddPage()

	d.paragraph(18, ink, letter.Report)
	d.paragraph(10, muted, fmt.Sprintf("%s (version %d)", content.Title, content.Version))
	d.paragraph(10, muted, content.Window.From.Format(instant)+" to "+content.Window.To.Format(instant))
	if letter.Test {
		d.paragraph(10, ink, "This is a test, sent only to its owner.")
	}
	if letter.Late {
		d.paragraph(10, ink, "This report is late. It was due at "+content.Window.To.Format(instant)+".")
	}
	if len(content.Rows) == 0 {
		d.Ln(4)
		d.paragraph(10, ink, "This dashboard has no figures a report can show.")
	}
	for _, row := range content.Rows {
		d.series(row, content.Window)
	}
	d.Ln(6)
	if len(content.NotIncluded) > 0 {
		d.paragraph(9, muted, "Not included, open the dashboard to see them: "+strings.Join(content.NotIncluded, ", "))
	}
	if content.DetailViews {
		d.paragraph(9, muted, "The dashboard's detail views are not included.")
	}
	d.paragraph(9, muted, letter.Owner+" set up this report, and it shows what they may see.")

	if d.missing {
		return nil, ErrNotDrawable
	}
	var out bytes.Buffer
	if err := d.Output(&out); err != nil {
		return nil, fmt.Errorf("drawing a board report: %w", err)
	}
	return out.Bytes(), nil
}

func (d *drawing) style(size float64, c colour) {
	d.SetFont("body", "", size)
	d.SetTextColor(c.r, c.g, c.b)
}

// text is s as it can be drawn, or nothing once the report is known to be undrawable.
func (d *drawing) text(s string) string {
	if s = clean(s); !d.font.canDraw(s) {
		d.missing = true
		return ""
	}
	return s
}

// room starts a new page if less than height is left.
func (d *drawing) room(height float64) {
	if d.GetY()+height > bottom {
		d.AddPage()
	}
}

// paragraph writes s over as many lines as it needs, moving to a new page between lines.
func (d *drawing) paragraph(size float64, c colour, s string) {
	s = d.text(s)
	d.style(size, c)
	height := size * 0.5
	for _, l := range d.wrap(s, textWidth) {
		d.room(height)
		d.style(size, c)
		d.CellFormat(textWidth, height, l, "", 1, "L", false, 0, "")
	}
}

// wrap breaks s at spaces, and inside a word that is wider than a line.
func (d *drawing) wrap(s string, width float64) []string {
	width -= 2 * d.GetCellMargin()
	var lines []string
	var current string
	for _, word := range strings.Fields(s) {
		joined := strings.TrimPrefix(current+" "+word, " ")
		if d.GetStringWidth(joined) <= width {
			current = joined
			continue
		}
		if current != "" {
			lines = append(lines, current)
		}
		current = ""
		for _, r := range word {
			if d.GetStringWidth(current+string(r)) > width {
				lines, current = append(lines, current), ""
			}
			current += string(r)
		}
	}
	return append(lines, current)
}

// series draws one row: its name, its figures and its chart, kept together on a page.
func (d *drawing) series(row Row, window Window) {
	l := lineOf(row)
	d.style(11, ink)
	names := d.wrap(d.text(l.Name), textWidth)
	figures := l.Note
	if figures == "" {
		figures = fmt.Sprintf("Lowest %s, average %s, highest %s, %s. Average against the period before: %s",
			l.Min, l.Avg, l.Max, l.Readings, l.Change)
	}
	d.style(9, muted)
	height := 5 + 5.5*float64(len(names)) + 4.5*float64(len(d.wrap(d.text(figures), textWidth)))
	if l.Note == "" {
		height += 2 + chartHeight + 6
	}
	d.room(height)
	d.Ln(5)
	for _, name := range names {
		d.style(11, ink)
		d.CellFormat(textWidth, 5.5, name, "", 1, "L", false, 0, "")
	}
	d.paragraph(9, muted, figures)
	if l.Note == "" {
		d.chart(row, window)
	}
}

// chart draws the average of each interval as a line, over a band from its lowest to its highest
// value. The line breaks where there were no readings.
func (d *drawing) chart(row Row, window Window) {
	left, top := margin+axisWidth, d.GetY()+2
	width := textWidth - axisWidth
	low, high := row.Min, row.Max
	if low/2 == high/2 {
		// A constant is a line in the middle, and so is a span too small to divide by.
		pad := max(abs(low)*0.05, 1)
		low, high = max(low-pad, -math.MaxFloat64), min(high+pad, math.MaxFloat64)
	}
	x := func(at time.Time) float64 {
		share := float64(at.Sub(window.From)) / float64(window.To.Sub(window.From))
		return left + width*min(max(share, 0), 1)
	}
	// Halved first: the span of two very large values of opposite sign is not a number.
	y := func(v float64) float64 {
		return top + chartHeight*(1-(v/2-low/2)/(high/2-low/2))
	}

	d.style(8, muted)
	d.SetDrawColor(rule.r, rule.g, rule.b)
	d.SetLineWidth(0.2)
	for _, v := range []float64{high, low/2 + high/2, low} {
		d.Line(left, y(v), left+width, y(v))
		d.SetXY(margin, y(v)-2)
		d.CellFormat(axisWidth, 4, number(v, row.Decimals), "", 0, "R", false, 0, "")
	}
	const labels = 4
	layout := "2 Jan"
	if window.To.Sub(window.From) <= 48*time.Hour {
		layout = "15:04"
	}
	for i := range labels + 1 {
		at := window.From.Add(window.To.Sub(window.From) / labels * time.Duration(i))
		align, from := "C", x(at)-10
		if i == labels {
			align, from = "R", x(at)-20
		}
		d.SetXY(from, top+chartHeight+1)
		d.CellFormat(20, 4, at.Format(layout), "", 0, align, false, 0, "")
	}

	d.SetFillColor(band.r, band.g, band.b)
	for _, run := range runs(row.Points, intervalFor(window)) {
		outline := make([]fpdf.PointType, 0, 2*len(run))
		for _, p := range run {
			outline = append(outline, fpdf.PointType{X: x(p.At), Y: y(p.Max)})
		}
		for i := range run {
			p := run[len(run)-1-i]
			outline = append(outline, fpdf.PointType{X: x(p.At), Y: y(p.Min)})
		}
		if len(run) == 1 {
			d.SetDrawColor(band.r, band.g, band.b)
			d.SetLineWidth(1)
			d.Line(outline[0].X, outline[0].Y, outline[1].X, outline[1].Y)
			continue
		}
		d.Polygon(outline, "F")
	}
	d.SetDrawColor(trace.r, trace.g, trace.b)
	d.SetFillColor(trace.r, trace.g, trace.b)
	d.SetLineWidth(0.35)
	for _, run := range runs(row.Points, intervalFor(window)) {
		if len(run) == 1 {
			d.Circle(x(run[0].At), y(run[0].Avg), 0.5, "F")
		}
		for i := 1; i < len(run); i++ {
			d.Line(x(run[i-1].At), y(run[i-1].Avg), x(run[i].At), y(run[i].Avg))
		}
	}
	d.SetXY(margin, top+chartHeight+6)
}

// runs splits points where an interval without readings lies between them.
func runs(points []Point, interval time.Duration) [][]Point {
	var out [][]Point
	for i, p := range points {
		if i == 0 || p.At.Sub(points[i-1].At) > interval {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], p)
	}
	return out
}

func abs(v float64) float64 { return max(v, -v) }

// clean makes s one line without control characters.
func clean(s string) string {
	return oneLine(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s))
}
