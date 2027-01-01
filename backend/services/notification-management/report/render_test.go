// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenderShowsTheSameInBothForms(t *testing.T) {
	before := 3.0
	content := &Content{Title: "Plant", Version: 3, Window: aWindow(t), DetailViews: true, NotIncluded: []string{"Site map"},
		Rows: []Row{
			{Widget: "Boiler", Device: "pump-1", Measurement: "temp", Unit: "C", Decimals: 1, Figures: Figures{Readings: 1200, Min: 1, Avg: 3.44, Max: 4, PreviousAvg: &before}},
			{Device: "pump-2", Measurement: "flow", Decimals: -1, Figures: Figures{Readings: 1, Min: 0.0004, Avg: 0.0004, Max: 0.0004}},
			{Device: "pump-3", Measurement: "flow", Decimals: -1},
			{Device: "pump-1", Measurement: "mode", Decimals: -1, Figures: Figures{Text: true}},
		}}
	got, err := Render(content, Letter{Report: "Plant week", Owner: "ana@x.io"})
	require.NoError(t, err)
	require.Equal(t, "Plant week: 7 Jun 2027", got.Subject)
	for _, want := range []string{"Plant week", "Plant (version 3)", "31 May 2027 07:00 CEST to 7 Jun 2027 07:00 CEST",
		"Boiler: temp (pump-1)", "1.0 C", "3.4 C", "4.0 C", "1200", "0.4 C", "flow (pump-2)", "0.0004", "no readings then",
		"No readings in this period.", "Its readings are text", "Site map", "detail views are not included", "ana@x.io", "stop it for yourself"} {
		require.Contains(t, got.Text, want)
		require.Contains(t, got.HTML, want)
	}
	require.Contains(t, got.Text, "+0.4 C")
	require.NotContains(t, got.Text, "This is a test")
	require.NotContains(t, got.HTML, "This is a test")

	test, err := Render(content, Letter{Report: "Plant week", Owner: "ana@x.io", Test: true})
	require.NoError(t, err)
	require.Equal(t, "Test: Plant week: 7 Jun 2027", test.Subject)
	require.Contains(t, test.Text, "This is a test, sent only to you.")
	require.Contains(t, test.HTML, "This is a test, sent only to you.")

	late, err := Render(content, Letter{Report: "Plant week", Owner: "ana@x.io", Late: true})
	require.NoError(t, err)
	require.Equal(t, got.Subject, late.Subject)
	for _, form := range []string{late.Text, late.HTML} {
		require.Contains(t, form, "This report is late. It was due at 7 Jun 2027 07:00 CEST.")
	}
	require.NotContains(t, got.Text+got.HTML, "is late")

	empty, err := Render(&Content{Title: "Plant", Window: aWindow(t)}, Letter{Report: "r", Owner: "o"})
	require.NoError(t, err)
	require.Contains(t, empty.Text, "no figures a report can show")
	require.Contains(t, empty.HTML, "no figures a report can show")
}

// Names come from people and devices. None becomes markup, a remote address or a header.
func TestRenderEscapesWhatPeopleTyped(t *testing.T) {
	const bad = `<img src="https://x.example/p.gif">`
	got, err := Render(&Content{Title: bad, Window: aWindow(t), NotIncluded: []string{bad},
		Rows: []Row{{Widget: bad, Device: bad, Measurement: bad, Unit: bad, Decimals: -1, Figures: Figures{Readings: 1}}}},
		Letter{Report: "a\r\nBcc: b@y.io " + bad, Owner: bad})
	require.NoError(t, err)
	require.NotContains(t, got.HTML, "<img")
	require.NotContains(t, got.HTML, `src="`)
	require.NotContains(t, got.HTML, `href="`)
	require.Contains(t, got.HTML, "&lt;img")
	require.NotContains(t, got.Subject, "\n")
	require.NotContains(t, got.Subject, "\r")
}

func TestNumbers(t *testing.T) {
	for want, in := range map[string]struct {
		v        float64
		decimals int
	}{"0": {0, -1}, "12": {12, -1}, "12.35": {12.345678, -1}, "100": {100, -1}, "0.0004": {0.0004, -1}, "-0.004": {-0.004, -1},
		"1e+16": {1e16, -1}, "0.0": {-0.04, 1}, "3.40": {3.4, 2}, "-3": {-3.2, 0}} {
		require.Equal(t, want, number(in.v, in.decimals))
	}
}

func TestComposeAttachesThePDFOrSaysWhyNot(t *testing.T) {
	letter := Letter{Report: "Plant week", Owner: "ana@x.io"}
	got, err := Compose(aReport(t), letter)
	require.NoError(t, err)
	require.Equal(t, "board-report-2027-06-07.pdf", got.PDFName)
	require.Equal(t, "%PDF-", string(got.PDF[:5]))
	require.NotContains(t, got.Text+got.HTML, "No PDF")

	foreign := aReport(t)
	foreign.Rows[0].Device = "펌프"
	got, err = Compose(foreign, letter)
	require.NoError(t, err)
	require.Empty(t, got.PDF)
	require.Empty(t, got.PDFName)
	for _, form := range []string{got.Text, got.HTML} {
		require.Contains(t, form, "펌프")
		require.Contains(t, form, "characters its fonts cannot draw")
	}

	got, err = Compose(&Content{Title: "Plant", Window: aWindow(t)}, letter)
	require.NoError(t, err)
	require.Empty(t, got.PDF, "there is nothing to draw")
	require.NotContains(t, got.Text, "No PDF")
}

func TestReportCSVOffPreservesBothBodies(t *testing.T) {
	content := csvExample(t)
	letter := Letter{Report: "Plant", Owner: "ana@x.io"}
	want, err := Render(content, letter)
	require.NoError(t, err)
	got, err := Compose(content, letter)
	require.NoError(t, err)
	require.NotEmpty(t, got.PDF)
	got.PDF, got.PDFName = nil, ""
	require.Equal(t, want, got)
	require.NotContains(t, got.Text+got.HTML, "CSV")
}

func TestComposeCSVWithAndWithoutPDF(t *testing.T) {
	content := csvExample(t)
	for _, device := range []string{"pump", "펌프"} {
		content.Rows[0].Device = device
		want, err := EncodeCSV(content)
		require.NoError(t, err)
		got, err := Compose(content, Letter{AttachCSV: true})
		require.NoError(t, err)
		require.Equal(t, want, got.CSV)
		require.Equal(t, device == "pump", len(got.PDF) > 0)
		require.NotContains(t, got.Text+got.HTML, "No CSV")
	}
}

func TestComposeCSVRefusalInBothBodies(t *testing.T) {
	content := csvExample(t)
	last := content.Rows[0]
	last.Ordinal++
	last.Points = []Point{{Start: content.Window.From, Count: 0}}
	content.Rows = append(content.Rows, last)
	got, err := Compose(content, Letter{AttachCSV: true})
	require.NoError(t, err)
	require.Empty(t, got.CSV)
	require.NotEmpty(t, got.PDF)
	for _, form := range []string{got.Text, got.HTML} {
		require.Contains(t, form, "No CSV files")
		require.Contains(t, form, ErrCSVInterval.Error())
	}

	content.Rows = nil
	got, err = Compose(content, Letter{AttachCSV: true})
	require.NoError(t, err)
	require.Empty(t, got.CSV)
	for _, form := range []string{got.Text, got.HTML} {
		require.Contains(t, form, "no numeric intervals")
	}
}

// The drawing runs in the service that delivers alarms.
func TestAPanicWhileDrawingIsAnError(t *testing.T) {
	_, err := PDF(nil, Letter{})
	require.ErrorContains(t, err, "panic")
}
