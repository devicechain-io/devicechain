// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/google/uuid"
)

// The public endpoint's three operations. They are GraphQL-shaped so a GraphQL client can send
// them, but the endpoint executes no GraphQL: a request names one of these documents (or its id)
// exactly, or it is refused. There is nothing else to ask for: no introspection, no aliases, no
// batching, no mutation, no field the documents do not select.
const (
	sharedDashboardOp = "sharedDashboard"
	sharedLatestOp    = "sharedLatest"
	sharedHistoryOp   = "sharedHistory"

	SharedDashboardDocument = "query sharedDashboard { sharedDashboard { payload expiresAt series { id available } } }"
	SharedLatestDocument    = "query sharedLatest($seriesIds: [ID!]!) { sharedLatest(seriesIds: $seriesIds) { seriesId sample { time value } } }"
	SharedHistoryDocument   = "query sharedHistory($seriesIds: [ID!]!, $preset: SharePreset!) { sharedHistory(seriesIds: $seriesIds, preset: $preset) { seriesId buckets { time value } } }"
)

const (
	// publicBodyBytes bounds a public request body; the largest legitimate one is well under it.
	publicBodyBytes = 4096
	// publicBodyTimeout bounds reading that body, BEFORE any work slot is taken.
	publicBodyTimeout = time.Second
	// publicRequestTimeout bounds a public request end to end.
	publicRequestTimeout = 6 * time.Second
	// publicConcurrency bounds the opened-link requests one replica serves at once.
	publicConcurrency = 16
)

// publicSourceLimits ration how often one source address may reach the endpoint at all, per
// replica, before its body is read: 5 requests a second with a burst of 60, enough for a room
// of viewers behind one address. There is no global bucket: one a stranger can drain from
// enough addresses would stop every tenant's viewers.
//
// Share links require infrastructure.http.trustedProxies at startup. It must name the ingress
// controller so viewers are rationed by their own addresses.
var publicSourceLimits = sourcelimit.Limits{Burst: 60, Every: 200 * time.Millisecond, MaxKeys: 16384}

type publicRequest struct {
	ID            string          `json:"id"`
	Query         string          `json:"query"`
	OperationName string          `json:"operationName"`
	Variables     json.RawMessage `json:"variables"`
}

type publicVariables struct {
	SeriesIDs []string         `json:"seriesIds"`
	Preset    sharelink.Preset `json:"preset"`
}

type publicSeries struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
}

type publicBoard struct {
	Payload   json.RawMessage `json:"payload"`
	ExpiresAt time.Time       `json:"expiresAt"`
	Series    []publicSeries  `json:"series"`
}

type publicLatest struct {
	SeriesID string           `json:"seriesId"`
	Sample   *sharelink.Point `json:"sample"`
}

type publicHistory struct {
	SeriesID string            `json:"seriesId"`
	Buckets  []sharelink.Point `json:"buckets"`
}

// PublicShareHandler serves the anonymous viewer of public share links (Preview), at
// sharelink.PublicPath on the public listener. trusted are the proxies whose X-Forwarded-For is
// believed when rationing by source; with none, the connection peer is the source.
//
// The order of the steps is the defence, and each one is cheaper than the next:
//  1. Per-source rate limit, in memory, before anything is read (no store write per request).
//  2. The body, at most 4 KiB within one second, parsed against the three documents.
//  3. The credential's shape: anything that is not a well-formed credential stops here.
//  4. This replica's per-link budget, in memory, for a link that has opened here before: a
//     spent link is refused before it takes a work slot or reaches the grant check.
//  5. A work slot: only now, so a slow or malformed request never holds one.
//  6. The grant (OpenShareLink), checked live on every admitted request: unknown, expired,
//     revoked and no-longer-backed links all get the same 404. Nothing caches a verdict, so a
//     revocation takes effect on the next request.
//  7. The link's budget, then the tenant's, shared by every replica. The link goes first so a
//     link refused for its own spend never charges the allowance its tenant's other links share.
//  8. The read, through device-management and event-management, of exactly the manifest's series.
func (api *Api) PublicShareHandler(trusted []netip.Prefix) http.Handler {
	return api.publicShareHandler(trusted, newShareOpenBudget(shareOpenMaxKeys))
}

func (api *Api) publicShareHandler(trusted []netip.Prefix, openBudget *shareOpenBudget) http.Handler {
	limiter := sourcelimit.Must(publicSourceLimits)
	slots := make(chan struct{}, publicConcurrency)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Pragma", "no-cache")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Robots-Tag", "noindex")
		if r.Method != http.MethodPost {
			h.Set("Allow", http.MethodPost)
			writePublicError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !limiter.Allow(sourcelimit.SourceKey(graphql.TrustedSourceAddr(r, trusted))) {
			writePublicError(w, http.StatusTooManyRequests, "request limit exceeded")
			return
		}
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now().Add(publicBodyTimeout))
		r.Body = http.MaxBytesReader(w, r.Body, publicBodyBytes)
		op, vars, ok := parsePublicRequest(r)
		if !ok {
			writePublicError(w, http.StatusBadRequest, "not a share link request")
			return
		}
		presented, ok := auth.BearerToken(r.Header)
		policy := api.ShareLinks
		if !ok || policy == nil {
			writePublicError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		digest, ok := policy.Key.ShareLinkDigest(presented)
		if !ok {
			writePublicError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		cost := publicCost(op, len(vars.SeriesIDs))
		if !openBudget.allow(string(digest), cost, policy.now()) {
			writePublicError(w, http.StatusTooManyRequests, "request limit exceeded")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writePublicError(w, http.StatusTooManyRequests, "request limit exceeded")
			return
		}
		deadline := time.Now().Add(publicRequestTimeout)
		_ = controller.SetWriteDeadline(deadline)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()

		link, err := api.OpenShareLink(ctx, presented)
		if err != nil {
			writePublicError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		now := policy.now()
		openBudget.spend(string(digest), cost, now)
		for _, budget := range []struct {
			bucket string
			limit  int
		}{{"link:" + link.ID, shareLinkBudget}, {"tenant:" + link.TenantId, shareTenantBudget}} {
			if err := api.chargeShareBudget(ctx, budget.bucket, cost, budget.limit, now); err != nil {
				if errors.Is(err, errShareThrottled) {
					writePublicError(w, http.StatusTooManyRequests, "request limit exceeded")
				} else {
					writePublicError(w, http.StatusServiceUnavailable, "temporarily unavailable")
				}
				return
			}
		}
		value, err := api.readPublicShare(ctx, link, op, vars)
		if errors.Is(err, ErrShareLinkUnavailable) {
			writePublicError(w, http.StatusNotFound, ErrShareLinkUnavailable.Error())
			return
		}
		if err != nil || ctx.Err() != nil {
			writePublicError(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
		body, err := json.Marshal(map[string]any{"data": map[string]any{op: value}})
		if err != nil || len(body) > sharelink.MaxResponseBytes {
			writePublicError(w, http.StatusServiceUnavailable, "temporarily unavailable")
			return
		}
		h.Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
}

// publicCost weighs a request against the budgets: history reads cost more than latest ones.
func publicCost(op string, series int) int {
	switch op {
	case sharedHistoryOp:
		return 4 + 4*series
	case sharedLatestOp:
		return 1 + series
	default:
		return 1
	}
}

// parsePublicRequest accepts exactly one of the three documents (by text or by its operation
// name as a persisted id), with exactly its variables.
func parsePublicRequest(r *http.Request) (string, publicVariables, bool) {
	var req publicRequest
	var vars publicVariables
	if r.URL.RawQuery != "" || sharelink.Decode(r.Body, &req) != nil {
		return "", vars, false
	}
	op := ""
	switch {
	case req.ID != "" && req.Query != "":
		return "", vars, false
	case req.ID == sharedDashboardOp, req.Query == SharedDashboardDocument:
		op = sharedDashboardOp
	case req.ID == sharedLatestOp, req.Query == SharedLatestDocument:
		op = sharedLatestOp
	case req.ID == sharedHistoryOp, req.Query == SharedHistoryDocument:
		op = sharedHistoryOp
	default:
		return "", vars, false
	}
	if req.OperationName != "" && req.OperationName != op {
		return "", vars, false
	}
	hasVars := len(req.Variables) > 0 && string(req.Variables) != "null"
	switch op {
	case sharedDashboardOp:
		if hasVars && sharelink.Decode(bytes.NewReader(req.Variables), &struct{}{}) != nil {
			return "", vars, false
		}
		return op, vars, true
	case sharedLatestOp:
		var latest struct {
			SeriesIDs []string `json:"seriesIds"`
		}
		if !hasVars || sharelink.Decode(bytes.NewReader(req.Variables), &latest) != nil {
			return "", vars, false
		}
		vars.SeriesIDs = latest.SeriesIDs
	case sharedHistoryOp:
		if !hasVars || sharelink.Decode(bytes.NewReader(req.Variables), &vars) != nil || vars.Preset == sharelink.Latest {
			return "", vars, false
		}
		if _, _, ok := vars.Preset.Window(); !ok {
			return "", vars, false
		}
	}
	if len(vars.SeriesIDs) == 0 || len(vars.SeriesIDs) > sharelink.MaxRequestSeries {
		return "", vars, false
	}
	seen := make(map[string]bool, len(vars.SeriesIDs))
	for _, id := range vars.SeriesIDs {
		if uuid.Validate(id) != nil || len(id) != 36 || seen[id] {
			return "", vars, false
		}
		seen[id] = true
	}
	return op, vars, true
}

// readPublicShare answers one operation for an opened link. Every device, measurement and time
// bound comes from the link's manifest and from device-management's answer about it today; the
// request contributes only which of the manifest's series ids to read, and the preset.
func (api *Api) readPublicShare(ctx context.Context, link *DashboardShareLink, op string, vars publicVariables) (any, error) {
	var manifest []shareSeries
	if err := json.Unmarshal(link.Manifest, &manifest); err != nil || len(manifest) == 0 || len(manifest) > sharelink.MaxManifestSeries {
		return nil, ErrShareLinkUnavailable
	}
	byID := make(map[string]shareSeries, len(manifest))
	for _, s := range manifest {
		byID[s.ID] = s
	}
	wanted := manifest
	if op != sharedDashboardOp {
		wanted = make([]shareSeries, 0, len(vars.SeriesIDs))
		for _, id := range vars.SeriesIDs {
			s, ok := byID[id]
			if !ok {
				return nil, ErrShareLinkUnavailable
			}
			wanted = append(wanted, s)
		}
	}
	owned, err := api.ShareLinks.Owners.Eligibility(ctx, link.TenantId,
		eligibilityQuestion(sharelink.Ref{ID: link.CustomerID, Token: link.CustomerToken}, wanted))
	if err != nil {
		return nil, err
	}
	if owned.CustomerID != link.CustomerID {
		return nil, ErrShareLinkUnavailable
	}
	readable := make(map[int64]time.Time, len(owned.Devices))
	for _, d := range owned.Devices {
		readable[d.ID] = d.ReadableFrom
	}
	if op == sharedDashboardOp {
		board := publicBoard{Payload: json.RawMessage(link.Payload), ExpiresAt: link.ExpiresAt.UTC(),
			Series: make([]publicSeries, 0, len(manifest))}
		for _, s := range manifest {
			_, ok := readable[s.DeviceID]
			board.Series = append(board.Series, publicSeries{ID: s.ID, Available: ok})
		}
		return board, nil
	}
	in := sharelink.ReadingsInput{Preset: vars.Preset}
	if op == sharedLatestOp {
		in.Preset = sharelink.Latest
	}
	index := make([]int, 0, len(wanted))
	for i, s := range wanted {
		from, ok := readable[s.DeviceID]
		if !ok {
			continue
		}
		in.Series = append(in.Series, sharelink.SeriesRead{DeviceToken: s.DeviceToken, Measurement: s.Measurement, ReadableFrom: from})
		index = append(index, i)
	}
	points := make([][]sharelink.Point, len(wanted))
	if len(in.Series) > 0 {
		read, err := api.ShareLinks.Readings.Readings(ctx, link.TenantId, in)
		if err != nil {
			return nil, err
		}
		if len(read) != len(in.Series) {
			return nil, errors.New("share readings: answer does not match the question")
		}
		for j, i := range index {
			points[i] = read[j]
		}
	}
	if op == sharedLatestOp {
		out := make([]publicLatest, len(wanted))
		for i, s := range wanted {
			out[i].SeriesID = s.ID
			if len(points[i]) > 1 {
				return nil, errors.New("share readings: more than one latest reading")
			}
			if len(points[i]) == 1 {
				p := points[i][0]
				out[i].Sample = &p
			}
		}
		return out, nil
	}
	out := make([]publicHistory, len(wanted))
	for i, s := range wanted {
		if len(points[i]) > sharelink.MaxBuckets {
			return nil, errors.New("share readings: more buckets than the preset allows")
		}
		out[i] = publicHistory{SeriesID: s.ID, Buckets: points[i]}
		if out[i].Buckets == nil {
			out[i].Buckets = []sharelink.Point{}
		}
	}
	return out, nil
}

func writePublicError(w http.ResponseWriter, status int, message string) {
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "30")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"message": message}}})
}
