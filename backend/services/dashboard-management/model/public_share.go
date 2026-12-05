// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/google/uuid"
)

const (
	sharedDashboard  = "sharedDashboard"
	sharedLatest     = "sharedLatest"
	sharedHistory    = "sharedHistory"
	shareBodyTimeout = time.Second

	sharedDashboardDocument = "query sharedDashboard { sharedDashboard { payload series { id } } }"
	sharedLatestDocument    = "query sharedLatest($seriesIds: [ID!]!) { sharedLatest(seriesIds: $seriesIds) { seriesId sample { time value } } }"
	sharedHistoryDocument   = "query sharedHistory($seriesIds: [ID!]!, $preset: SharePreset!) { sharedHistory(seriesIds: $seriesIds, preset: $preset) { seriesId buckets { time value } } }"
)

type PublicShareReader interface {
	Eligible(context.Context, string, sharelink.Eligibility) (bool, error)
	Measurements(context.Context, string, sharelink.Read) ([][]sharelink.Point, error)
}

type publicShareRequest struct {
	ID            string          `json:"id"`
	Query         string          `json:"query"`
	OperationName string          `json:"operationName"`
	Variables     json.RawMessage `json:"variables"`
}

type publicShareVariables struct {
	SeriesIDs []string         `json:"seriesIds"`
	Preset    sharelink.Preset `json:"preset"`
}

type publicSeries struct {
	ID string `json:"id"`
}

type publicBoard struct {
	Payload json.RawMessage `json:"payload"`
	Series  []publicSeries  `json:"series"`
}

type publicLatest struct {
	SeriesID string           `json:"seriesId"`
	Sample   *sharelink.Point `json:"sample"`
}

type publicHistory struct {
	SeriesID string            `json:"seriesId"`
	Buckets  []sharelink.Point `json:"buckets"`
}

// PublicShareHandler serves only the registered selections using the public
// share credential. Its mux is independent of authenticated GraphQL.
func (api *Api) PublicShareHandler(reader PublicShareReader, trustedProxies []netip.Prefix) http.Handler {
	inflight := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		start := time.Now()
		deadline := start.Add(sharelink.RequestTimeout)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(start.Add(shareBodyTimeout))
		_ = controller.SetWriteDeadline(deadline)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()

		client := graphql.TrustedSourceAddr(r, trustedProxies)
		if err := api.chargeShareBudget(ctx, shareIPBucket(client), 1, 120); err != nil {
			writeShareBudgetError(w, err)
			return
		}
		if err := api.chargeShareBudget(ctx, "ingress", 1, 600); err != nil {
			writeShareBudgetError(w, err)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		op, vars, ok := parsePublicShare(r)
		if !ok {
			writeShareError(w, http.StatusBadRequest, "invalid share operation")
			return
		}
		_ = controller.SetReadDeadline(time.Time{})
		credential, ok := auth.BearerToken(r.Header)
		if !ok {
			writeShareError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		select {
		case inflight <- struct{}{}:
			defer func() { <-inflight }()
		default:
			writeShareError(w, http.StatusTooManyRequests, "request limit exceeded")
			return
		}
		link, err := api.ValidateDashboardShareLink(ctx, credential)
		if err != nil {
			writeShareError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		cost := shareRequestCost(op, len(vars.SeriesIDs))
		if err := api.chargeShareBudget(ctx, "tenant:"+link.TenantId, cost, 1200); err != nil {
			writeShareBudgetError(w, err)
			return
		}
		if err := api.chargeShareBudget(ctx, "link:"+link.ID, cost, 300); err != nil {
			writeShareBudgetError(w, err)
			return
		}
		value, err := readPublicShare(ctx, reader, link, op, vars)
		if err != nil || ctx.Err() != nil {
			writeShareError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		data, err := json.Marshal(map[string]any{"data": map[string]any{op: value}})
		if err != nil || len(data) > sharelink.MaxResponseBytes {
			writeShareError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
}

func shareIPBucket(address string) string {
	ip := net.ParseIP(address)
	// A fixed set of buckets bounds storage, including under address rotation.
	sum := sha256.Sum256(ip)
	bucket := binary.BigEndian.Uint16(sum[:2]) % 4096
	return "ip:" + strconv.Itoa(int(bucket))
}

func shareRequestCost(op string, count int) int {
	if op == sharedHistory {
		return 4 + 4*count
	}
	return 1 + count
}

func parsePublicShare(r *http.Request) (string, publicShareVariables, bool) {
	var request publicShareRequest
	var vars publicShareVariables
	if r.URL.RawQuery != "" || sharelink.Decode(r.Body, &request) != nil {
		return "", vars, false
	}
	op := request.ID
	if op == "" {
		switch request.Query {
		case sharedDashboardDocument:
			op = sharedDashboard
		case sharedLatestDocument:
			op = sharedLatest
		case sharedHistoryDocument:
			op = sharedHistory
		}
	} else if request.Query != "" {
		return "", vars, false
	}
	if request.OperationName != "" && request.OperationName != op {
		return "", vars, false
	}
	switch op {
	case sharedDashboard:
		return op, vars, len(request.Variables) == 0 || sharelink.Decode(bytes.NewReader(request.Variables), &struct{}{}) == nil
	case sharedLatest:
		var latest struct {
			SeriesIDs []string `json:"seriesIds"`
		}
		if err := sharelink.Decode(bytes.NewReader(request.Variables), &latest); err != nil {
			return "", vars, false
		}
		vars.SeriesIDs = latest.SeriesIDs
	case sharedHistory:
		if err := sharelink.Decode(bytes.NewReader(request.Variables), &vars); err != nil {
			return "", vars, false
		}
		_, _, presetOK := vars.Preset.Window()
		if !presetOK || vars.Preset == sharelink.Latest {
			return "", vars, false
		}
	default:
		return "", vars, false
	}
	if len(vars.SeriesIDs) == 0 || len(vars.SeriesIDs) > sharelink.MaxSeries {
		return "", vars, false
	}
	seen := make(map[string]bool, len(vars.SeriesIDs))
	for _, id := range vars.SeriesIDs {
		if len(id) != 36 || uuid.Validate(id) != nil || seen[id] {
			return "", vars, false
		}
		seen[id] = true
	}
	return op, vars, true
}

func readPublicShare(ctx context.Context, reader PublicShareReader, link *DashboardShareLink, op string,
	vars publicShareVariables) (any, error) {
	customerID, err := strconv.ParseInt(link.CustomerID, 10, 64)
	customer := sharelink.Identity{ID: customerID, Token: link.CustomerToken}
	var manifest []shareSeries
	if err != nil || json.Unmarshal(link.Manifest, &manifest) != nil ||
		len(manifest) > sharelink.MaxSeries || !customer.Valid() {
		return nil, ErrShareLinkUnavailable
	}
	devices := make(map[int64]string)
	eligibility := sharelink.Eligibility{Customer: customer, Devices: make([]sharelink.Identity, 0)}
	board := publicBoard{Payload: json.RawMessage(link.Payload), Series: make([]publicSeries, 0, len(manifest))}
	pairs := make(map[string]sharelink.Series, len(manifest))
	for _, item := range manifest {
		id, err := strconv.ParseInt(item.DeviceID, 10, 64)
		device := sharelink.Identity{ID: id, Token: item.DeviceToken}
		if err != nil || !device.Valid() || uuid.Validate(item.ID) != nil {
			return nil, ErrShareLinkUnavailable
		}
		if token, seen := devices[id]; !seen {
			devices[id] = device.Token
			eligibility.Devices = append(eligibility.Devices, device)
		} else if token != device.Token {
			return nil, ErrShareLinkUnavailable
		}
		if _, exists := pairs[item.ID]; exists {
			return nil, ErrShareLinkUnavailable
		}
		pairs[item.ID] = sharelink.Series{Device: device, Measurement: item.Measurement}
		board.Series = append(board.Series, publicSeries{ID: item.ID})
	}
	input := sharelink.Read{Customer: customer, Preset: vars.Preset}
	for _, id := range vars.SeriesIDs {
		pair, ok := pairs[id]
		if !ok {
			return nil, ErrShareLinkUnavailable
		}
		input.Series = append(input.Series, pair)
	}
	eligible, err := reader.Eligible(ctx, link.TenantId, eligibility)
	if err != nil || !eligible {
		return nil, ErrShareLinkUnavailable
	}
	if op == sharedDashboard {
		return board, nil
	}
	points, err := reader.Measurements(ctx, link.TenantId, input)
	if err != nil || len(points) != len(vars.SeriesIDs) {
		return nil, ErrShareLinkUnavailable
	}
	if op == sharedLatest {
		results := make([]publicLatest, len(points))
		for i, group := range points {
			if len(group) > 1 {
				return nil, ErrShareLinkUnavailable
			}
			results[i].SeriesID = vars.SeriesIDs[i]
			if len(group) == 1 {
				results[i].Sample = &group[0]
			}
		}
		return results, nil
	}
	results := make([]publicHistory, len(points))
	for i, group := range points {
		if len(group) > sharelink.MaxBuckets {
			return nil, ErrShareLinkUnavailable
		}
		results[i] = publicHistory{SeriesID: vars.SeriesIDs[i], Buckets: group}
		if group == nil {
			results[i].Buckets = []sharelink.Point{}
		}
	}
	return results, nil
}

func writeShareBudgetError(w http.ResponseWriter, err error) {
	if errors.Is(err, errShareThrottled) {
		writeShareError(w, http.StatusTooManyRequests, "request limit exceeded")
		return
	}
	writeShareError(w, http.StatusServiceUnavailable, "share service unavailable")
}

func writeShareError(w http.ResponseWriter, status int, message string) {
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "60")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"message": message}}})
}
