// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/rs/zerolog/log"
)

// Letter is what surrounds the figures in an email.
type Letter struct {
	Report    string // the report's name
	Owner     string // whose rights it was read with, and who can take a recipient off it
	Test      bool   // sent to its sender by hand, not on its schedule
	Late      bool   // sent well after it was due
	AttachCSV bool   // include the numeric intervals for each widget
	NoPDF     string // why no PDF is attached, for a report that should have one
}

// Email is a rendered report.
type Email = model.ReportEmail

const instant = "2 Jan 2006 15:04 MST"

// maxPDFBytes is far below what mail servers take, and far above what a report comes to.
const maxPDFBytes = 5 << 20

// Compose writes the email with the requested attachments. A report whose PDF cannot be made goes out
// without it, and says so: the figures matter more than the drawing.
func Compose(content *Content, letter Letter) (Email, error) {
	out, err := composePDF(content, letter)
	if err != nil || !letter.AttachCSV {
		return out, err
	}
	files, err := EncodeCSV(content)
	switch {
	case err != nil:
		out.OmitCSV(err.Error())
	case len(files) == 0:
		out.OmitCSV("there are no numeric intervals in this period")
	default:
		out.CSV = files
	}
	return out, nil
}

func composePDF(content *Content, letter Letter) (Email, error) {
	if len(content.Rows) == 0 {
		return Render(content, letter)
	}
	pdf, err := PDF(content, letter)
	switch {
	case errors.Is(err, ErrNotDrawable):
		letter.NoPDF = "No PDF with charts is attached, because this report has characters its fonts cannot draw."
	case err != nil || len(pdf) > maxPDFBytes:
		log.Error().Err(err).Int("bytes", len(pdf)).Msg("The PDF of a board report could not be made; the report is sent without it.")
		letter.NoPDF = "No PDF with charts is attached, because it could not be made."
	}
	out, err := Render(content, letter)
	if err == nil && letter.NoPDF == "" {
		out.PDF, out.PDFName = pdf, "board-report-"+content.Window.To.Format(time.DateOnly)+".pdf"
	}
	return out, err
}

// Render writes the email. Everything that came from a person or a device is escaped, and no
// image, script or remote address is included, so opening the mail tells nobody anything.
func Render(content *Content, letter Letter) (Email, error) {
	period := content.Window.From.Format(instant) + " to " + content.Window.To.Format(instant)
	out := Email{Subject: oneLine(letter.Report) + ": " + content.Window.To.Format("2 Jan 2006")}
	if letter.Test {
		out.Subject = "Test: " + out.Subject
	}
	view := struct {
		*Content
		Letter
		Period, Due, Included string
		Lines                 []line
	}{Content: content, Letter: letter, Period: period, Due: content.Window.To.Format(instant), Included: strings.Join(content.NotIncluded, ", ")}
	for _, row := range content.Rows {
		view.Lines = append(view.Lines, lineOf(row))
	}

	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s (version %d)\n%s\n\n", letter.Report, content.Title, content.Version, period)
	if letter.Test {
		text.WriteString("This is a test, sent only to you.\n\n")
	}
	if letter.Late {
		fmt.Fprintf(&text, "This report is late. It was due at %s.\n\n", content.Window.To.Format(instant))
	}
	if len(view.Lines) == 0 {
		text.WriteString("This dashboard has no figures a report can show.\n\n")
	}
	for _, l := range view.Lines {
		fmt.Fprintf(&text, "%s\n", l.Name)
		if l.Note != "" {
			fmt.Fprintf(&text, "  %s\n\n", l.Note)
			continue
		}
		fmt.Fprintf(&text, "  Lowest %s, average %s, highest %s, %s\n", l.Min, l.Avg, l.Max, l.Readings)
		fmt.Fprintf(&text, "  Average against the period before: %s\n\n", l.Change)
	}
	if view.Included != "" {
		fmt.Fprintf(&text, "Not included, open the dashboard to see them: %s\n", view.Included)
	}
	if content.DetailViews {
		text.WriteString("The dashboard's detail views are not included.\n")
	}
	if letter.NoPDF != "" {
		text.WriteString(letter.NoPDF + "\n")
	}
	fmt.Fprintf(&text, "\n%s", footer(letter))
	out.Text = text.String()

	var html bytes.Buffer
	if err := page.Execute(&html, view); err != nil {
		return Email{}, err
	}
	out.HTML = html.String()
	return out, nil
}

func footer(letter Letter) string {
	return fmt.Sprintf("%s set up this report, and it shows what they may see. You can stop it for yourself "+
		"in DeviceChain, in your list of board reports, or ask them to take you off it.\n", letter.Owner)
}

// line is a row as text.
type line struct{ Name, Min, Avg, Max, Readings, Change, Note string }

func lineOf(row Row) line {
	out := line{Name: row.Measurement + " (" + row.Device + ")"}
	if row.Widget != "" && row.Widget != row.Measurement {
		out.Name = row.Widget + ": " + out.Name
	}
	switch {
	case row.Text:
		out.Note = "Its readings are text, so there are no figures."
		return out
	case row.Readings == 0:
		out.Note = "No readings in this period."
		return out
	}
	show := func(v float64) string {
		return strings.TrimSpace(number(v, row.Decimals) + " " + row.Unit)
	}
	out.Min, out.Avg, out.Max = show(row.Min), show(row.Avg), show(row.Max)
	out.Readings = strconv.FormatInt(row.Readings, 10) + " readings"
	if row.Readings == 1 {
		out.Readings = "1 reading"
	}
	out.Change = "no readings then"
	if row.PreviousAvg != nil {
		change := row.Avg - *row.PreviousAvg
		out.Change = show(change)
		if change > 0 {
			out.Change = "+" + out.Change
		}
	}
	return out
}

// number shows v with the widget's own decimals, or else with at most two and never as a zero
// that is not one.
func number(v float64, decimals int) string {
	if decimals >= 0 {
		if rounded, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', decimals, 64), 64); err == nil && rounded == 0 {
			v = 0 // never "-0.0"
		}
		return strconv.FormatFloat(v, 'f', decimals, 64)
	}
	if v != 0 && math.Abs(v) < 0.01 || math.Abs(v) >= 1e15 {
		return strconv.FormatFloat(v, 'g', 3, 64)
	}
	s := strconv.FormatFloat(v, 'f', 2, 64)
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var page = template.Must(template.New("report").Funcs(template.FuncMap{"footer": footer}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>{{.Report}}</title></head>
<body style="margin:0;padding:24px;font-family:Arial,Helvetica,sans-serif;font-size:14px;line-height:1.5;color:#1c2430;background:#ffffff">
<h1 style="margin:0;font-size:20px">{{.Report}}</h1>
<p style="margin:4px 0 16px;color:#566072">{{.Title}} (version {{.Version}})<br>{{.Period}}</p>
{{if .Test}}<p><strong>This is a test, sent only to you.</strong></p>{{end}}
{{if .Late}}<p><strong>This report is late. It was due at {{.Due}}.</strong></p>{{end}}
{{if .Lines}}<table role="table" style="border-collapse:collapse;width:100%;max-width:760px">
<tr>{{range $i, $h := .Headings}}<th scope="col" style="padding:6px 8px;border-bottom:2px solid #c5ccd6;text-align:{{if $i}}right{{else}}left{{end}}">{{$h}}</th>{{end}}</tr>
{{range .Lines}}<tr><th scope="row" style="padding:6px 8px;border-bottom:1px solid #e1e5eb;text-align:left;font-weight:normal">{{.Name}}</th>
{{if .Note}}<td colspan="5" style="padding:6px 8px;border-bottom:1px solid #e1e5eb;color:#566072">{{.Note}}</td>{{else}}{{range .Cells}}<td style="padding:6px 8px;border-bottom:1px solid #e1e5eb;text-align:right">{{.}}</td>{{end}}{{end}}</tr>
{{end}}</table>{{else}}<p>This dashboard has no figures a report can show.</p>{{end}}
{{if .Included}}<p>Not included, open the dashboard to see them: {{.Included}}</p>{{end}}
{{if .DetailViews}}<p>The dashboard's detail views are not included.</p>{{end}}
{{if .NoPDF}}<p>{{.NoPDF}}</p>{{end}}
<p style="margin-top:24px;color:#566072;font-size:12px">{{footer .Letter}}</p>
</body></html>
`))

// Headings names the table's columns.
func (*Content) Headings() []string {
	return []string{"Series", "Lowest", "Average", "Highest", "Readings", "Against the period before"}
}

// Cells are the figures under Headings, after the name.
func (l line) Cells() []string {
	return []string{l.Min, l.Avg, l.Max, strings.TrimSuffix(strings.TrimSuffix(l.Readings, " readings"), " reading"), l.Change}
}
