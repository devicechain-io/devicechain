// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// statusUpstream answers each of the four reads by the field it asks for. An empty body
// refuses that read, as an area does for a caller without its permission.
func statusUpstream(t *testing.T, bodies map[string]string) *Tools {
	t.Helper()
	return statusUpstreamWith(t, bodies, http.NotFoundHandler())
}

// statusUpstreamWith hands a read bodies does not name to rest.
func statusUpstreamWith(t *testing.T, bodies map[string]string, rest http.Handler) *Tools {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer caller", r.Header.Get("Authorization"), "every part is read as the caller")
		raw, _ := io.ReadAll(r.Body)
		for field, body := range bodies {
			if strings.Contains(string(raw), field+"(") {
				if body == "" {
					_, _ = io.WriteString(w, `{"errors":[{"message":"missing authority"}]}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"data":{%q:%s}}`, field, body)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewTools(testClient(srv.URL))
}

func statusBodies() map[string]string {
	return map[string]string{
		"devicesByToken":            `[{"token":"d1","name":"<b>Freezer</b>","deviceType":{"token":"freezer"}}]`,
		"deviceStatesByDeviceToken": `[{"deviceToken":"d1","active":false,"inactivityTimeout":600,"presenceSource":"INFERRED"}]`,
		"latestMeasurements":        `[{"name":"temp","value":-18.5,"unit":"Cel","dataType":"DOUBLE","occurredTime":"2026-12-24T10:00:00Z"}]`,
		"alarms":                    `{"results":[{"token":"a1","originatorToken":"d1","alarmKey":"door","state":"ACTIVE","severity":"MAJOR"}],"pagination":{"totalRecords":7}}`,
		"alarmSuppressionStatus":    `[]`,
	}
}

func TestDeviceStatusPutsTheFourReadsTogether(t *testing.T) {
	bodies := statusBodies()
	_, out, err := statusUpstream(t, bodies).GetDeviceStatus(context.Background(), authedReq("caller"), GetDeviceStatusInput{DeviceToken: "d1"})
	require.NoError(t, err)
	require.Equal(t, "INFERRED", out.State.PresenceSource)
	require.Equal(t, 1, out.MeasurementsTotal)
	require.Len(t, out.OpenAlarms, 1)
	require.Equal(t, 7, out.OpenAlarmsTotal)
	require.True(t, out.SuppressionUnavailable, "the hold read had no answer for the alarm, so holds are unknown")
	require.Empty(t, out.Unavailable)
	require.NotEmpty(t, out.ReadAt)

	// Never reported is not "could not be read".
	bodies["deviceStatesByDeviceToken"] = `[]`
	bodies["latestMeasurements"] = `[` + strings.TrimSuffix(strings.Repeat(`{"name":"m","value":1,"dataType":"DOUBLE"},`, 60), ",") + `]`
	_, out, err = statusUpstream(t, bodies).GetDeviceStatus(context.Background(), authedReq("caller"), GetDeviceStatusInput{DeviceToken: "d1"})
	require.NoError(t, err)
	require.Nil(t, out.State)
	require.Empty(t, out.Unavailable)
	require.Len(t, out.Measurements, maxStatusMeasurements)
	require.Equal(t, 60, out.MeasurementsTotal)
}

func TestDeviceStatusNamesWhatItCouldNotRead(t *testing.T) {
	for field, section := range map[string]StatusSection{
		"deviceStatesByDeviceToken": StatusState, "latestMeasurements": StatusMeasurements, "alarms": StatusAlarms,
	} {
		bodies := statusBodies()
		bodies[field] = ""
		_, out, err := statusUpstream(t, bodies).GetDeviceStatus(context.Background(), authedReq("caller"), GetDeviceStatusInput{DeviceToken: "d1"})
		require.NoError(t, err, field)
		require.Equal(t, []StatusSection{section}, out.Unavailable, field)
	}
	// The device itself is not optional: no device:read, or no such device, is a refusal.
	for _, body := range []string{"", `[]`} {
		bodies := statusBodies()
		bodies["devicesByToken"] = body
		_, _, err := statusUpstream(t, bodies).GetDeviceStatus(context.Background(), authedReq("caller"), GetDeviceStatusInput{DeviceToken: "d1"})
		require.Error(t, err, body)
	}
}

// An older device-state refuses the document that asks for text: the card still works, and says
// text is unknown.
func TestDeviceStatusAgainstADeviceStateWithoutText(t *testing.T) {
	var calls atomic.Int32
	old := deviceStateServer(t, deviceStateBeforeText(t), &calls)
	defer old.Close()
	target, err := url.Parse(old.URL)
	require.NoError(t, err)
	bodies := statusBodies()
	delete(bodies, "latestMeasurements")
	tools := statusUpstreamWith(t, bodies, httputil.NewSingleHostReverseProxy(target))
	_, out, err := tools.GetDeviceStatus(context.Background(), authedReq("caller"), GetDeviceStatusInput{DeviceToken: "d1"})
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
	require.True(t, out.TextUnavailable)
	require.Len(t, out.Measurements, 2)
	require.Empty(t, out.Unavailable)
}
