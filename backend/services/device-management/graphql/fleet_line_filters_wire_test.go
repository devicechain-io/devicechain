// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// A line filter names a closed vocabulary: a value outside it is refused, never answered with an
// empty page that reads as "there are none". The values the served enums list are accepted.
func TestBulkChangeFiltersRefuseAnUnknownStateOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, _ := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1", "ghost", "d2"))
	require.Empty(t, errs)

	lines := func(filter string) (int, []string) {
		data, errs := execFleet(t, ctx, `{ bulkChangeLines(token: "op1", criteria: {pageNumber: 1, pageSize: 10, `+filter+`}) { pagination { totalRecords } } }`, nil)
		if len(errs) > 0 {
			return 0, errs
		}
		var out struct {
			L struct{ Pagination struct{ TotalRecords int } } `json:"bulkChangeLines"`
		}
		require.NoError(t, json.Unmarshal(data, &out))
		return out.L.Pagination.TotalRecords, nil
	}
	for _, filter := range []string{`posting: "POSTD"`, `posting: "planned"`, `settlement: "ambiguous"`, `settlement: ""`} {
		_, errs := lines(filter)
		require.Len(t, errs, 1, filter)
		require.True(t, strings.HasPrefix(errs[0], model.FleetCodeInvalidRequest+"|"), errs[0])
	}
	for filter, want := range map[string]int{`posting: "PLANNED"`: 2, `posting: "REFUSED"`: 1, `posting: "DISPATCHING"`: 0, `settlement: "AMBIGUOUS"`: 0} {
		n, errs := lines(filter)
		require.Empty(t, errs, filter)
		require.Equal(t, want, n, filter)
	}

	ops := func(filter string) []string {
		_, errs := execFleet(t, ctx, `{ bulkChanges(criteria: {pageNumber: 1, pageSize: 10, `+filter+`}) { pagination { totalRecords } } }`, nil)
		return errs
	}
	for _, filter := range []string{`dispatch: "ready"`, `dispatch: "DONE"`, `evidence: "open"`} {
		errs := ops(filter)
		require.Len(t, errs, 1, filter)
		require.True(t, strings.HasPrefix(errs[0], model.FleetCodeInvalidRequest+"|"), errs[0])
	}
	for _, filter := range []string{`dispatch: "READY"`, `dispatch: "DRAFT"`, `evidence: "OPEN"`, `kind: "anything.else"`} {
		require.Empty(t, ops(filter), filter)
	}
}

// afterOrdinal pages on the last ordinal read, so a line leaving the filter cannot shift another past
// the reader.
func TestBulkChangeLinesPageAfterAnOrdinalOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, _ := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1", "ghost", "d2"))
	require.Empty(t, errs)
	page := func(after int) ([]int, int) {
		data, errs := execFleet(t, ctx, `query($after: Int) { bulkChangeLines(token: "op1", criteria: {pageNumber: 1, pageSize: 1, afterOrdinal: $after}) { results { ordinal } pagination { totalRecords } } }`,
			map[string]any{"after": after})
		require.Empty(t, errs)
		var out struct {
			L struct {
				Results    []struct{ Ordinal int }
				Pagination struct{ TotalRecords int }
			} `json:"bulkChangeLines"`
		}
		require.NoError(t, json.Unmarshal(data, &out))
		got := []int{}
		for _, r := range out.L.Results {
			got = append(got, r.Ordinal)
		}
		return got, out.L.Pagination.TotalRecords
	}
	for after, want := range map[int][]int{0: {1}, 1: {2}, 2: {3}, 3: {}} {
		got, remaining := page(after)
		require.Equal(t, want, got, "after %d", after)
		require.Equal(t, 3-after, remaining, "the total counts what is left after the cursor")
	}
}

func TestBulkChangeRetryDiagnosticsOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1", "d2"))
	require.Empty(t, errs)
	assertDiagnostics := func(code, at, dispatch string, retrying int) {
		t.Helper()
		data, errs := execFleet(t, ctx, `{ bulkChange(token: "op1") { dispatch lastErrorCode lastErrorAt progress { retrying } } }`, nil)
		require.Empty(t, errs)
		var out struct {
			Op struct {
				Dispatch                   string
				LastErrorCode, LastErrorAt *string
				Progress                   struct{ Retrying int }
			} `json:"bulkChange"`
		}
		require.NoError(t, json.Unmarshal(data, &out))
		require.Equal(t, dispatch, out.Op.Dispatch)
		require.Equal(t, retrying, out.Op.Progress.Retrying)
		if code == "" {
			require.Nil(t, out.Op.LastErrorCode)
			require.Nil(t, out.Op.LastErrorAt)
			return
		}
		require.Equal(t, &code, out.Op.LastErrorCode)
		require.Equal(t, &at, out.Op.LastErrorAt)
	}
	assertDiagnostics("", "", "READY", 0)

	planned := model.FleetPostingPlanned
	res, err := api.FleetOperationLines(ctx, "op1", model.FleetLineSearchCriteria{Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}, Posting: &planned})
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	at := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	require.NoError(t, api.RecordFleetLineRetry(ctx, res.Results[0].ID, "CONNECTION_LOST", at))
	assertDiagnostics("CONNECTION_LOST", at.Format(time.RFC3339Nano), "READY", 1)
	op, err := api.FleetOperationByToken(ctx, "op1")
	require.NoError(t, err)
	resolver := &FleetOperationResolver{M: *op, S: &SchemaResolver{}, C: ctx}
	code, err := resolver.LastErrorCode()
	require.NoError(t, err)
	require.Equal(t, "CONNECTION_LOST", *code)

	latest := at.Add(time.Second)
	require.NoError(t, api.RecordFleetLineRetry(ctx, res.Results[1].ID, "FUTURE_RETRY_CODE", latest))
	stamp, err := resolver.LastErrorAt()
	require.NoError(t, err)
	require.Equal(t, at.Format(time.RFC3339Nano), *stamp, "sibling fields use the same runtime read")
	assertDiagnostics("FUTURE_RETRY_CODE", latest.Format(time.RFC3339Nano), "READY", 2)

	// Apply the lines while preserving their retry history, as posting does.
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&res.Results[1]).Update("posting", model.FleetPostingPosted).Error)
	assertDiagnostics("FUTURE_RETRY_CODE", latest.Format(time.RFC3339Nano), "READY", 1)
	require.NoError(t, db.Model(&res.Results[0]).Update("posting", model.FleetPostingPosted).Error)
	require.NoError(t, db.Model(op).Update("dispatch", model.FleetDispatchDispatched).Error)
	assertDiagnostics("FUTURE_RETRY_CODE", latest.Format(time.RFC3339Nano), "DISPATCHED", 0)
}

func TestBulkChangeLineRetryHistoryOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1", "d2"))
	require.Empty(t, errs)
	lines, err := api.FleetOperationLines(ctx, "op1", model.FleetLineSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10},
	})
	require.NoError(t, err)
	require.Len(t, lines.Results, 2)
	assertLine := func(ordinal int, posting, code, at string) {
		t.Helper()
		data, errs := execFleet(t, ctx, `{ bulkChangeLines(token: "op1", criteria: {pageNumber: 1, pageSize: 10}) {
			results { ordinal posting lastErrorCode lastErrorAt }
		} }`, nil)
		require.Empty(t, errs)
		var out struct {
			Lines struct {
				Results []struct {
					Ordinal                    int
					Posting                    string
					LastErrorCode, LastErrorAt *string
				}
			} `json:"bulkChangeLines"`
		}
		require.NoError(t, json.Unmarshal(data, &out))
		require.Len(t, out.Lines.Results, 2)
		line := out.Lines.Results[ordinal-1]
		require.Equal(t, ordinal, line.Ordinal)
		require.Equal(t, posting, line.Posting)
		if code == "" {
			require.Nil(t, line.LastErrorCode)
		} else {
			require.Equal(t, &code, line.LastErrorCode)
		}
		if at == "" {
			require.Nil(t, line.LastErrorAt)
		} else {
			require.Equal(t, &at, line.LastErrorAt)
		}
	}
	assertLine(1, "PLANNED", "", "")

	first := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	second := first.Add(time.Second)
	require.NoError(t, api.RecordFleetLineRetry(ctx, lines.Results[0].ID, "DEVICE_BUSY", first))
	require.NoError(t, api.RecordFleetLineRetry(ctx, lines.Results[1].ID, "LOCK_TIMEOUT", second))
	assertLine(1, "PLANNED", "DEVICE_BUSY", first.Format(time.RFC3339Nano))
	assertLine(2, "PLANNED", "LOCK_TIMEOUT", second.Format(time.RFC3339Nano))

	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&lines.Results[0]).Update("posting", model.FleetPostingPosted).Error)
	assertLine(1, "POSTED", "DEVICE_BUSY", first.Format(time.RFC3339Nano))

	// An older writer can retry the same line with the same code without writing a new stamp.
	require.NoError(t, db.Model(&lines.Results[1]).Updates(map[string]any{
		"attempts": 2, "last_error_code": "LOCK_TIMEOUT", "next_attempt_at": second.Add(time.Minute),
	}).Error)
	assertLine(2, "PLANNED", "LOCK_TIMEOUT", "")

	third := second.Add(2 * time.Minute)
	require.NoError(t, api.RecordFleetLineRetry(ctx, lines.Results[1].ID, "LOCK_TIMEOUT", third))
	require.NoError(t, db.Model(&lines.Results[1]).Update("posting", model.FleetPostingCancelled).Error)
	assertLine(2, "CANCELLED", "LOCK_TIMEOUT", third.Format(time.RFC3339Nano))
}
