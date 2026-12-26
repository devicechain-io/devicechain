// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// aggregateUpstream answers the trend and the unit read separately; an empty units body fails it.
func aggregateUpstream(t *testing.T, buckets, units string) *Tools {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, _ := io.ReadAll(r.Body); strings.Contains(string(raw), "bucketedMeasurements") {
			_, _ = w.Write([]byte(`{"data":{"bucketedMeasurements":` + buckets + `}}`))
			return
		}
		if units == "" {
			_, _ = w.Write([]byte(`{"errors":[{"message":"forbidden"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"latestMeasurements":` + units + `}}`))
	}))
	t.Cleanup(srv.Close)
	return NewTools(testClient(srv.URL))
}

func TestAggregateSaysItsWindowAndUnits(t *testing.T) {
	const buckets = `[{"bucketStart":"2026-12-24T00:00:00Z","name":"<b>temp</b>","avg":20.5,"count":6}]`
	in := AggregateMeasurementsInput{DeviceToken: "d1", StartTime: "2026-12-24T00:00:00Z", IntervalSeconds: 3600}
	call := func(tools *Tools) AggregateMeasurementsOutput {
		_, out, err := tools.AggregateMeasurements(context.Background(), authedReq("t"), in)
		require.NoError(t, err)
		return out
	}
	out := call(aggregateUpstream(t, buckets, `[{"name":"<b>temp</b>","unit":"Cel"},{"name":"other","unit":"V"},{"name":"bare","unit":""}]`))
	require.Len(t, out.Units, 1, "only units of metrics in the answer")
	require.Equal(t, &Marked{Value: "Cel", Source: SourceOperator}, out.Units[0].Untrusted.Unit)
	require.Equal(t, "d1", out.Window.DeviceToken)
	require.NotEmpty(t, out.Window.EndTime, "an omitted end is said, as the time of the answer")
	require.False(t, out.UnitsUnavailable)

	out = call(aggregateUpstream(t, buckets, ""))
	require.Len(t, out.Buckets, 1, "a failed unit read must not fail the trend")
	require.True(t, out.UnitsUnavailable)

	out = call(aggregateUpstream(t, `[]`, ""))
	require.False(t, out.UnitsUnavailable, "no readings, so no unit was looked for")
}
