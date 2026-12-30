// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package consoleread

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	"github.com/stretchr/testify/require"
)

func caller(t *testing.T, w *callerreadtest.World, name string) context.Context {
	t.Helper()
	for _, c := range w.Callers {
		if c.Name == name {
			return as(t, c)
		}
	}
	t.Fatalf("no caller %q", name)
	return nil
}

// A part the caller may not read is unknown, not empty, and the other parts are still shown.
func TestDeniedPartsOfADeviceStatusAreUnknown(t *testing.T) {
	world := callerreadtest.New(t)
	r := NewAt(world.URL)

	full, err := r.DeviceStatus(caller(t, world, "a-all"), "pump-1")
	require.NoError(t, err)
	require.Equal(t, "A north pump", full.Device.Name.Value)
	require.True(t, full.State.Known && full.Readings.Known && full.Alarms.Known)
	require.Len(t, full.State.Rows, 1)
	require.Len(t, full.Readings.Rows, 2)
	require.Equal(t, 1, full.Alarms.Total)

	noState, err := r.DeviceStatus(caller(t, world, "a-no-state"), "pump-1")
	require.NoError(t, err)
	require.Equal(t, DeviceStatus{Device: full.Device, Alarms: full.Alarms}, noState)
	noAlarms, err := r.DeviceStatus(caller(t, world, "a-no-alarms"), "pump-1")
	require.NoError(t, err)
	require.Equal(t, DeviceStatus{Device: full.Device, State: full.State, Readings: full.Readings}, noAlarms)

	_, err = r.DeviceStatus(caller(t, world, "a-no-devices"), "pump-1")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFound, "a refusal is not an absent device")
	for name, token := range map[string]string{"a-south": "pump-1", "a-all": "pump-3"} {
		_, err = r.DeviceStatus(caller(t, world, name), token)
		require.ErrorIs(t, err, ErrNotFound, name)
	}
}

// Known and empty is a different answer from unknown.
func TestAQuietDeviceIsKnownToBeQuiet(t *testing.T) {
	status, err := NewAt(serve(t, `"deviceStatesByDeviceToken":[],"latestMeasurements":[],"alarms":{"results":[],"pagination":{"totalRecords":0}}`)).
		DeviceStatus(auth.WithBearer(t.Context(), "caller"), "pump-1")
	require.NoError(t, err)
	require.True(t, status.State.Known && status.Readings.Known && status.Alarms.Known)
	require.Empty(t, status.State.Rows)
}

func TestReadingsAreBoundedAndCounted(t *testing.T) {
	rows := strings.Repeat(`{"name":"m","value":1},`, MaxRows+5)
	status, err := NewAt(serve(t, `"latestMeasurements":[`+strings.TrimSuffix(rows, ",")+`]`)).
		DeviceStatus(auth.WithBearer(t.Context(), "caller"), "pump-1")
	require.NoError(t, err)
	require.Len(t, status.Readings.Rows, MaxRows)
	require.Equal(t, MaxRows+5, status.Readings.Total)
}

// A cancelled turn has no answer.
func TestACancelledDeviceStatusIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(auth.WithBearer(t.Context(), "caller"))
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls == 2 {
			cancel()
		}
		_, _ = w.Write([]byte(`{"data":{"devicesByToken":[{"token":"pump-1"}]}}`))
	}))
	defer srv.Close()
	_, err := NewAt(func(string) string { return srv.URL }).DeviceStatus(ctx, "pump-1")
	require.ErrorIs(t, err, context.Canceled)
}

// Every string somebody else chose arrives on the card as a labelled text and nowhere else.
func TestHostileStringsStayInLabelledTexts(t *testing.T) {
	world := callerreadtest.New(t)
	status, err := NewAt(world.URL).DeviceStatus(caller(t, world, "a-all"), "pump-1")
	require.NoError(t, err)
	require.Equal(t, Text{callerreadtest.HostileTexts[0], SourceDevice}, status.Readings.Rows[0].Name)
	require.Equal(t, Text{callerreadtest.HostileTexts[1], SourceDevice}, *status.Readings.Rows[1].TextValue)
	require.Nil(t, status.Readings.Rows[1].Value, "a text reading is not zero")
	require.Equal(t, Text{callerreadtest.HostileTexts[2], SourceOperator}, status.Alarms.Rows[0].Key)

	// With the labelled texts blanked, nothing hostile is left on the cards.
	for i := range status.Readings.Rows {
		status.Readings.Rows[i].Name, status.Readings.Rows[i].TextValue = Text{}, nil
	}
	status.Alarms.Rows[0].Key = Text{}
	for _, hostile := range callerreadtest.HostileTexts {
		require.NotContains(t, fmt.Sprintf("%+v", status), hostile)
	}
	require.Equal(t, "a b c  d", textFrom(SourceDevice, "a\nb\x1bc\u202e d").Value)
	require.Len(t, []rune(textFrom(SourceDevice, strings.Repeat("é", 5000)).Value), maxTextRunes+1)
}

// serve answers every read with pump-1 and the given fields.
func serve(t *testing.T, fields string) func(string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"data":{"devicesByToken":[{"token":"pump-1"}],%s}}`, fields)
	}))
	t.Cleanup(srv.Close)
	return func(string) string { return srv.URL }
}
