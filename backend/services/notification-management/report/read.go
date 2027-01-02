// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package report turns a published dashboard into the figures of a scheduled board report
// (Preview), and those figures into the text of an email.
//
// 🔴 EVERYTHING IS READ WITH THE BEARER THE CALLER PASSES: a member's own token while a report is
// saved, and the owner's report token (core/boardreport) when it is sent. The service's own token
// is never used here, so the owning services decide what may be shown, as they do for a person.
//
// 🔴 ALL OR NOTHING. One series that cannot be read fails the whole report. A report that left
// it out without saying so would look complete.
package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boarddef"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/rs/zerolog/log"
)

const (
	// MaxSeries bounds the queries one report makes. A larger board's remaining widgets are named
	// as not included.
	MaxSeries = 50
	// maxSeriesPerWidget is far above what a chart can usefully show.
	maxSeriesPerWidget = 20

	maxBoardBytes = 8 << 20
	maxBoardID    = 64 << 10
	maxSeriesRead = 256 << 10
)

var (
	// ErrUnavailable is an outage, or a service of a release without the operation: not now.
	ErrUnavailable = errors.New("the dashboard could not be read; try again")
	// ErrBoardGone means the owner cannot open the board the report was made for: it was deleted,
	// is no longer published, was replaced by another of the same token, or is not shared with them.
	ErrBoardGone = integrity.NewRefusal(integrity.ClassInvalid, "the dashboard of the report no longer exists, is not published or may not be opened by its owner")
	// ErrBoardUnreadable means the stored definition is not a dashboard this release can read.
	ErrBoardUnreadable = integrity.NewRefusal(integrity.ClassInvalid, "the dashboard's definition could not be read")
)

// widgetTypes are the widgets whose readings a table of figures states truthfully: they show the
// values of named measurements of one device.
var widgetTypes = map[string]bool{"latest-card": true, "gauge": true, "timeseries-chart": true}

// Reader reads dashboards and readings for a report.
type Reader struct {
	dashboards, events string
	http               *http.Client
}

// NewReader reads from the GraphQL endpoints of dashboard-management and event-management.
func NewReader(dashboards, events string) *Reader {
	return &Reader{dashboards: dashboards, events: events, http: &http.Client{
		Timeout:       10 * time.Second,
		Transport:     httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Window is the period a report covers, and the one of the same length before it.
type Window struct{ Previous, From, To time.Time }

// WindowEnding is the window of days calendar days that ends at end, in end's time zone, so a
// report sent at seven each morning runs from seven to seven also when the clocks change. It is
// cut to the minute, which is how readings are summarised.
func WindowEnding(end time.Time, days int) Window {
	end = end.Truncate(time.Minute)
	return Window{Previous: end.AddDate(0, 0, -2*days), From: end.AddDate(0, 0, -days), To: end}
}

// Content is what a report shows.
type Content struct {
	Title       string
	Version     int
	Window      Window
	Rows        []Row
	NotIncluded []string // names of widgets a report cannot show
	// DetailViews is true when the board has views that open from a widget. They are not included.
	DetailViews bool
}

// Row is one measurement of one device over the window.
type Row struct {
	Ordinal                           int // one-based position on the board, including skipped widgets
	Widget, Device, Measurement, Unit string
	Decimals                          int // -1 when the widget sets none
	Figures
}

// Figures summarises one series. Readings is 0 when there were none.
type Figures struct {
	Text          bool // its readings are text, which has no average
	Readings      int64
	Min, Avg, Max float64
	PreviousAvg   *float64 // of the period before; nil when it held no reading
	// Points are the intervals that hold readings, oldest first.
	Points []Point
}

// Point is one interval of a series. Start is the original bucket boundary. At is its middle for the PDF.
type Point struct {
	At, Start     time.Time
	Count         int64
	Min, Avg, Max float64
}

const publishedBoardQuery = `query BoardReportDashboard($token: String!) { publishedDashboard(token: $token) { id } }`

// Published reads which dashboard the token names, for the member holding bearer. Nil means there
// is none they may open.
func (r *Reader) Published(ctx context.Context, bearer, dashboard string) (*model.PublishedBoard, error) {
	var answer struct {
		Board *struct{ ID string } `json:"publishedDashboard"`
	}
	code, err := r.query(ctx, r.dashboards, bearer, publishedBoardQuery, map[string]any{"token": dashboard}, maxBoardID, &answer)
	if err != nil || code == "NOT_PUBLISHED" || answer.Board == nil {
		return nil, err
	}
	id, err := strconv.ParseInt(answer.Board.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, unavailable(errors.New("the answer carries no dashboard id"))
	}
	return &model.PublishedBoard{ID: id}, nil
}

const reportBoardQuery = `query BoardReportDefinition($token: String!) {
	publishedDashboard(token: $token) { id name version definition }
}`

// Read reads the board and its figures over window. id is the dashboard the report was made for:
// another one that has since taken its token is ErrBoardGone.
func (r *Reader) Read(ctx context.Context, bearer, dashboard string, id int64, window Window) (*Content, error) {
	var answer struct {
		Board *struct {
			ID, Definition string
			Name           *string
			Version        int
		} `json:"publishedDashboard"`
	}
	_, err := r.query(ctx, r.dashboards, bearer, reportBoardQuery, map[string]any{"token": dashboard}, maxBoardBytes, &answer)
	if err != nil {
		return nil, err
	}
	if answer.Board == nil || answer.Board.ID != strconv.FormatInt(id, 10) {
		return nil, ErrBoardGone
	}
	def, err := boarddef.Parse([]byte(answer.Board.Definition))
	if err != nil {
		return nil, ErrBoardUnreadable
	}
	content := &Content{Title: def.Title, Version: answer.Board.Version, Window: window, DetailViews: len(def.States) > 0}
	if answer.Board.Name != nil && *answer.Board.Name != "" {
		content.Title = *answer.Board.Name
	}
	if content.Title == "" {
		content.Title = dashboard
	}
	known := map[[2]string]Figures{}
	for i, w := range def.Widgets {
		if w.Type == "label" {
			continue // text of the board's layout, not a figure
		}
		device, measurements, problem := w.Device(def.Slots, "", "", maxSeriesPerWidget)
		more := 0
		for _, m := range measurements {
			if _, ok := known[[2]string{device, m}]; !ok {
				more++
			}
		}
		if !widgetTypes[w.Type] || problem != "" || len(known)+more > MaxSeries {
			content.NotIncluded = append(content.NotIncluded, widgetName(w))
			continue
		}
		for _, m := range measurements {
			pair := [2]string{device, m}
			figures, ok := known[pair]
			if !ok {
				if figures, err = r.figures(ctx, bearer, device, m, window); err != nil {
					return nil, err
				}
				known[pair] = figures
			}
			content.Rows = append(content.Rows, Row{Ordinal: i + 1, Widget: textOption(w, "title"), Device: device, Measurement: m,
				Unit: textOption(w, "unit"), Decimals: decimalsOption(w), Figures: figures})
		}
	}
	return content, nil
}

const reportSeriesQuery = `query BoardReportSeries($current: MeasurementAggregationCriteria!, $previous: MeasurementAggregationCriteria!) {
	current: bucketedMeasurements(criteria: $current) { bucketStart min max sum count }
	previous: bucketedMeasurements(criteria: $previous) { min max sum count }
}`

type bucket struct {
	BucketStart   time.Time
	Min, Max, Sum *float64
	Count         int64
}

// intervalFor divides a window into about a hundred parts, as many as a chart on paper can show.
// Each is a whole number of minutes, so the readings come from the one-minute summaries.
func intervalFor(window Window) time.Duration {
	switch days := window.To.Sub(window.From).Hours() / 24; {
	case days < 2:
		return 15 * time.Minute
	case days < 8:
		return 2 * time.Hour
	default:
		return 6 * time.Hour
	}
}

// figures summarises one series over both periods.
func (r *Reader) figures(ctx context.Context, bearer, device, measurement string, window Window) (Figures, error) {
	interval := intervalFor(window)
	between := func(from, to time.Time, interval time.Duration) map[string]any {
		return map[string]any{"deviceToken": device, "name": measurement, "intervalSeconds": int(interval.Seconds()),
			"startTime": from.UTC().Format(time.RFC3339Nano),
			// The end is inclusive, and served in whole minutes: the instant itself belongs to the
			// next period, or its minute would be counted in both.
			"endTime": to.Add(-time.Millisecond).UTC().Format(time.RFC3339Nano)}
	}
	var answer struct{ Current, Previous []bucket }
	code, err := r.query(ctx, r.events, bearer, reportSeriesQuery, map[string]any{
		"current": between(window.From, window.To, interval), "previous": between(window.Previous, window.From, 24*time.Hour)}, maxSeriesRead, &answer)
	if err != nil {
		return Figures{}, err
	}
	if code == "NOT_AGGREGATABLE" {
		return Figures{Text: true}, nil
	}
	out := summarise(answer.Current)
	out.Points = points(answer.Current, interval)
	if before := summarise(answer.Previous); before.Readings > 0 {
		out.PreviousAvg = &before.Avg
	}
	return out, nil
}

// points are the buckets that hold readings.
func points(buckets []bucket, interval time.Duration) []Point {
	var out []Point
	for _, b := range buckets {
		if b.holds() {
			out = append(out, Point{At: b.BucketStart.Add(interval / 2), Start: b.BucketStart, Count: b.Count,
				Min: *b.Min, Avg: *b.Sum / float64(b.Count), Max: *b.Max})
		}
	}
	slices.SortFunc(out, func(a, b Point) int { return a.At.Compare(b.At) })
	return out
}

func (b bucket) holds() bool { return b.Count > 0 && b.Min != nil && b.Max != nil && b.Sum != nil }

// summarise folds buckets into one. The average weighs every reading alike.
func summarise(buckets []bucket) Figures {
	out := Figures{Min: math.Inf(1), Max: math.Inf(-1)}
	var sum float64
	for _, b := range buckets {
		if !b.holds() {
			continue
		}
		out.Readings += b.Count
		out.Min, out.Max, sum = min(out.Min, *b.Min), max(out.Max, *b.Max), sum+*b.Sum
	}
	if out.Readings == 0 {
		return Figures{}
	}
	out.Avg = sum / float64(out.Readings)
	return out
}

// query posts one document and decodes its data. The codes that are an answer rather than a
// failure (a board that is not published, text readings) are returned; everything else is an error.
func (r *Reader) query(ctx context.Context, url, bearer, document string, variables map[string]any, limit int64, out any) (string, error) {
	body, err := json.Marshal(map[string]any{"query": document, "variables": variables})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return "", unavailable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", unavailable(fmt.Errorf("status %d", resp.StatusCode))
	}
	var answer struct {
		Data   json.RawMessage
		Errors []struct {
			Message    string
			Extensions struct{ Code string }
		}
	}
	// A longer answer is cut, and then does not decode.
	if err := json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(&answer); err != nil {
		return "", unavailable(err)
	}
	if len(answer.Errors) > 0 {
		switch code := answer.Errors[0].Extensions.Code; code {
		case "NOT_PUBLISHED", "NOT_AGGREGATABLE":
			return code, nil
		case "FORBIDDEN":
			return "", auth.ErrForbidden
		}
		return "", unavailable(errors.New(answer.Errors[0].Message))
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return "", unavailable(err)
	}
	return "", nil
}

func unavailable(cause error) error {
	log.Warn().Err(cause).Msg("A board report could not read its dashboard or readings.")
	return ErrUnavailable
}

// widgetName is what a person would recognise a widget by.
func widgetName(w boarddef.Widget) string {
	if title := textOption(w, "title"); title != "" {
		return title
	}
	return w.Type
}

func textOption(w boarddef.Widget, name string) string {
	var s string
	if json.Unmarshal(w.Options[name], &s) != nil {
		return ""
	}
	return s
}

func decimalsOption(w boarddef.Widget) int {
	for _, name := range []string{"precision", "decimals"} {
		var n float64
		if raw := w.Options[name]; boarddef.Present(raw) && json.Unmarshal(raw, &n) == nil && n >= 0 && n <= 12 && n == math.Trunc(n) {
			return int(n)
		}
	}
	return -1
}
