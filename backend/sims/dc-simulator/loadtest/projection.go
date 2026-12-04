// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ProjectionMetrics optionally reads the instance-wide device-state counters from Prometheus.
type ProjectionMetrics struct {
	Prometheus string
	Namespace  string
}

func (p ProjectionMetrics) validate() error {
	if p == (ProjectionMetrics{}) {
		return nil
	}
	u, err := url.Parse(p.Prometheus)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || p.Namespace == "" {
		return fmt.Errorf("projection metrics require an HTTP(S) --projection-prometheus URL and --projection-namespace")
	}
	return nil
}

// parentWritesPerEvent uses the same definition as r39. Apply increase to each
// time series before summing so a reset in one replica cannot hide another's writes.
func (p ProjectionMetrics) parentWritesPerEvent(ctx context.Context, start, end time.Time) (float64, error) {
	windowMS := end.Sub(start).Milliseconds()
	if windowMS <= 0 {
		return 0, fmt.Errorf("projection metrics require a positive measurement window")
	}
	endpoint, err := url.Parse(p.Prometheus)
	if err != nil {
		return 0, err
	}
	endpoint = endpoint.JoinPath("api/v1/query")
	sumIncrease := func(metric string) string {
		return fmt.Sprintf("sum(increase(devicechain_devicestate_%s{namespace=%s}[%dms]))",
			metric, strconv.Quote(p.Namespace), windowMS)
	}
	params := endpoint.Query()
	params.Set("query", sumIncrease("state_parent_writes_total")+" / ("+sumIncrease("state_admitted_events_total")+" > 0)")
	params.Set("time", strconv.FormatFloat(float64(end.UnixMilli())/1000, 'f', -1, 64))
	endpoint.RawQuery = params.Encode()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Prometheus query returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Status string `json:"status"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Value []json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return 0, err
	}
	if result.Status != "success" || result.Data.ResultType != "vector" ||
		len(result.Data.Result) != 1 || len(result.Data.Result[0].Value) != 2 {
		return 0, fmt.Errorf("Prometheus returned no projection ratio for namespace %q and window %s", p.Namespace, end.Sub(start))
	}
	var value string
	if err := json.Unmarshal(result.Data.Result[0].Value[1], &value); err != nil {
		return 0, err
	}
	ratio, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 {
		return 0, fmt.Errorf("invalid projection ratio %q", value)
	}
	return ratio, nil
}
