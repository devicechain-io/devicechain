// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package report

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

func TestPublishedBoardReaderUsesTheMembersOwnToken(t *testing.T) {
	status, answer := http.StatusOK, ""
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":{"publishedDashboard":{"id":"42"}}}`)
	}))
	defer elsewhere.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Query     string
			Variables struct{ Token string }
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Query != publishedBoardQuery ||
			body.Variables.Token != "plant" || req.Header.Get("Authorization") != "Bearer a-member-token" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Location", elsewhere.URL)
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer peer.Close()
	reader := NewReader(peer.URL, "")
	for _, c := range []struct {
		name, answer string
		status       int
		want         *model.PublishedBoard
		err          error
	}{
		{name: "published", answer: `{"data":{"publishedDashboard":{"id":"42"}}}`, want: &model.PublishedBoard{ID: 42}},
		{name: "none they may open", answer: `{"data":{"publishedDashboard":null}}`},
		{name: "not published", answer: `{"data":{"publishedDashboard":null},"errors":[{"message":"m","extensions":{"code":"NOT_PUBLISHED"}}]}`},
		{name: "no right", answer: `{"data":null,"errors":[{"message":"m","extensions":{"code":"FORBIDDEN"}}]}`, err: auth.ErrForbidden},
		{name: "an older service without the field", answer: `{"errors":[{"message":"Cannot query field \"id\""}]}`, err: ErrUnavailable},
		{name: "no id", answer: `{"data":{"publishedDashboard":{}}}`, err: ErrUnavailable},
		{name: "not json", answer: `<html>`, err: ErrUnavailable},
		{name: "outage", status: http.StatusBadGateway, err: ErrUnavailable},
		{name: "redirect", status: http.StatusTemporaryRedirect, err: ErrUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, answer = max(c.status, http.StatusOK), c.answer
			got, err := reader.Published(t.Context(), "a-member-token", "plant")
			require.ErrorIs(t, err, c.err)
			require.Equal(t, c.want, got)
		})
	}
}

// peers serves a board and its readings to the bearer "owner" alone, and records what was asked.
type peers struct {
	*httptest.Server
	board  string            // the publishedDashboard answer's data
	series map[string]string // by "device/measurement"; a missing one holds no readings
	asked  []map[string]map[string]any
}

func newPeers(t *testing.T) *peers {
	p := &peers{series: map[string]string{}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Query     string
			Variables map[string]any
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil || req.Header.Get("Authorization") != "Bearer owner" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if body.Query == reportBoardQuery {
			fmt.Fprint(w, p.board)
			return
		}
		current := body.Variables["current"].(map[string]any)
		p.asked = append(p.asked, map[string]map[string]any{"current": current, "previous": body.Variables["previous"].(map[string]any)})
		answer, ok := p.series[fmt.Sprintf("%v/%v", current["deviceToken"], current["name"])]
		if !ok {
			answer = `{"data":{"current":[],"previous":[]}}`
		}
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *peers) serve(t *testing.T, id, definition string) {
	t.Helper()
	encoded, err := json.Marshal(definition)
	require.NoError(t, err)
	p.board = `{"data":{"publishedDashboard":{"id":"` + id + `","name":"Plant","version":3,"definition":` + string(encoded) + `}}}`
}

const plantBoard = `{"title":"old title","states":[{"id":"d","name":"Detail","widgets":[]}],
	"slots":{"main":{"type":"device","defaultBinding":{"kind":"device","deviceToken":"pump-2"}}},
	"widgets":[
	{"id":"l","type":"label","options":{"text":"Hello"}},
	{"id":"a","type":"latest-card","options":{"title":"Boiler","unit":"C","precision":1},"datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp"]}},
	{"id":"b","type":"timeseries-chart","datasource":{"kind":"device","deviceToken":"pump-1","measurements":["temp","mode"]}},
	{"id":"c","type":"gauge","datasource":{"kind":"slot","slot":"main","measurements":["flow"]}},
	{"id":"m","type":"compass","options":{"title":"Wind"},"datasource":{"kind":"device","deviceToken":"mast","measurements":["heading"]}},
	{"id":"f","type":"latest-card","options":{"title":"All pumps"},"datasource":{"kind":"fleet","measurements":["temp"]}}]}`

func aWindow(t *testing.T) Window {
	t.Helper()
	zone, err := time.LoadLocation("Europe/Madrid")
	require.NoError(t, err)
	return WindowEnding(time.Date(2027, 6, 7, 7, 0, 42, 5, zone), 7)
}

func TestReadSummarisesTheBoardsSeries(t *testing.T) {
	p := newPeers(t)
	p.serve(t, "42", plantBoard)
	p.series["pump-1/temp"] = `{"data":{"current":[{"bucketStart":"2027-06-01T04:00:00Z","min":2,"max":4,"sum":30,"count":10},{"bucketStart":"2027-06-01T02:00:00Z","min":null,"max":null,"sum":null,"count":0},{"bucketStart":"2027-06-01T06:00:00Z","min":null,"max":null,"sum":null,"count":7},{"bucketStart":"2027-06-01T00:00:00Z","min":1,"max":3,"sum":20,"count":10}],
		"previous":[{"min":1,"max":2,"sum":6,"count":4}]}}`
	p.series["pump-1/mode"] = `{"data":null,"errors":[{"message":"text","extensions":{"code":"NOT_AGGREGATABLE"}}]}`

	got, err := NewReader(p.URL, p.URL).Read(t.Context(), "owner", "plant", 42, aWindow(t))
	require.NoError(t, err)
	require.Equal(t, "Plant", got.Title)
	require.Equal(t, 3, got.Version)
	require.True(t, got.DetailViews)
	require.Equal(t, []string{"Wind", "All pumps"}, got.NotIncluded, "named, never silently missing")
	before := 1.5
	temp := Figures{Readings: 20, Min: 1, Avg: 2.5, Max: 4, PreviousAvg: &before, Points: []Point{
		{Start: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC), Count: 10, At: time.Date(2027, 6, 1, 1, 0, 0, 0, time.UTC), Min: 1, Avg: 2, Max: 3},
		{Start: time.Date(2027, 6, 1, 4, 0, 0, 0, time.UTC), Count: 10, At: time.Date(2027, 6, 1, 5, 0, 0, 0, time.UTC), Min: 2, Avg: 3, Max: 4},
	}}
	require.Equal(t, []Row{
		{Ordinal: 2, Widget: "Boiler", Device: "pump-1", Measurement: "temp", Unit: "C", Decimals: 1, Figures: temp},
		{Ordinal: 3, Device: "pump-1", Measurement: "temp", Decimals: -1, Figures: temp},
		{Ordinal: 3, Device: "pump-1", Measurement: "mode", Decimals: -1, Figures: Figures{Text: true}},
		{Ordinal: 4, Device: "pump-2", Measurement: "flow", Decimals: -1},
	}, got.Rows)

	require.Len(t, p.asked, 3, "a series two widgets show is read once")
	require.Equal(t, "2027-05-31T05:00:00Z", p.asked[0]["current"]["startTime"])
	require.Equal(t, "2027-06-07T04:59:59.999Z", p.asked[0]["current"]["endTime"])
	require.EqualValues(t, 7200, p.asked[0]["current"]["intervalSeconds"])
	require.EqualValues(t, 86400, p.asked[0]["previous"]["intervalSeconds"])
	require.Equal(t, "2027-05-24T05:00:00Z", p.asked[0]["previous"]["startTime"])
	require.Equal(t, "2027-05-31T04:59:59.999Z", p.asked[0]["previous"]["endTime"], "no minute is counted in both periods")
}

func TestPDFKeepsPartialBuckets(t *testing.T) {
	p := newPeers(t)
	p.serve(t, "42", plantBoard)
	p.series["pump-1/temp"] = `{"data":{"current":[
		{"bucketStart":"2027-05-31T04:00:00Z","min":1,"max":3,"sum":4,"count":2},
		{"bucketStart":"2027-06-07T04:00:00Z","min":5,"max":5,"sum":5,"count":1}]}}`
	w := aWindow(t)
	got, err := NewReader(p.URL, p.URL).Read(t.Context(), "owner", "plant", 42, w)
	require.NoError(t, err)
	pts := got.Rows[0].Points
	require.Len(t, pts, 2)
	require.True(t, pts[0].At.Equal(w.From))
	require.True(t, pts[1].At.Equal(w.To))
	require.Equal(t, pts, got.Rows[1].Points)
	pdf, err := PDF(got, Letter{})
	require.NoError(t, err)
	require.NotEmpty(t, pdf)
}

func TestReadFailsRatherThanShowingPart(t *testing.T) {
	p := newPeers(t)
	read := func(bearer string) error {
		_, err := NewReader(p.URL, p.URL).Read(t.Context(), bearer, "plant", 42, aWindow(t))
		return err
	}
	p.serve(t, "42", plantBoard)
	require.NoError(t, read("owner"), "control")
	require.ErrorIs(t, read("somebody"), ErrUnavailable)

	p.series["pump-2/flow"] = `{"data":null,"errors":[{"message":"down"}]}`
	require.ErrorIs(t, read("owner"), ErrUnavailable, "the last series failed")
	p.series["pump-2/flow"] = `{"data":null,"errors":[{"message":"no","extensions":{"code":"FORBIDDEN"}}]}`
	require.ErrorIs(t, read("owner"), auth.ErrForbidden)
	delete(p.series, "pump-2/flow")

	p.serve(t, "43", plantBoard)
	require.ErrorIs(t, read("owner"), ErrBoardGone, "another board took the token")
	p.board = `{"data":{"publishedDashboard":null}}`
	require.ErrorIs(t, read("owner"), ErrBoardGone)
	p.board = `{"data":{"publishedDashboard":null},"errors":[{"message":"m","extensions":{"code":"NOT_PUBLISHED"}}]}`
	require.ErrorIs(t, read("owner"), ErrBoardGone)
	p.serve(t, "42", `not a board`)
	require.ErrorIs(t, read("owner"), ErrBoardUnreadable)
}

func TestReadBoundsTheSeries(t *testing.T) {
	p := newPeers(t)
	var widgets []string
	for i := range MaxSeries + 2 {
		widgets = append(widgets, fmt.Sprintf(`{"id":"w%d","type":"gauge","options":{"title":"W%d"},"datasource":{"kind":"device","deviceToken":"d%d","measurements":["temp"]}}`, i, i, i))
	}
	p.serve(t, "42", `{"widgets":[`+strings.Join(widgets, ",")+`]}`)
	got, err := NewReader(p.URL, p.URL).Read(t.Context(), "owner", "plant", 42, aWindow(t))
	require.NoError(t, err)
	require.Len(t, got.Rows, MaxSeries)
	require.Len(t, p.asked, MaxSeries)
	require.Equal(t, []string{"W50", "W51"}, got.NotIncluded)
}

// A daily report sent at seven covers seven to seven on the days the clocks change too.
func TestWindowFollowsTheClockOfItsZone(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Madrid")
	require.NoError(t, err)
	w := WindowEnding(time.Date(2027, 3, 28, 7, 0, 0, 0, zone), 1) // the clocks went forward at two
	require.Equal(t, 23*time.Hour, w.To.Sub(w.From))
	require.Equal(t, 24*time.Hour, w.From.Sub(w.Previous))
}
