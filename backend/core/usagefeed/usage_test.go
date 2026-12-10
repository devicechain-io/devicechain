// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagefeed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestUsageFeedAdmitsOnlyItsServiceCallerAndBindsTenant(t *testing.T) {
	for _, tc := range []struct {
		name, subject, tokenType, authority string
		status                              int
	}{
		{"event management", "event-management", auth.TokenTypeService, "usage:read", http.StatusOK},
		{"other service", "command-delivery", auth.TokenTypeService, "usage:read", http.StatusForbidden},
		{"identity", "event-management", auth.TokenTypeIdentity, "usage:read", http.StatusForbidden},
		{"wildcard", "event-management", auth.TokenTypeService, "*", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := handler(func(string) (*auth.Claims, error) {
				claims := &auth.Claims{TokenType: tc.tokenType, Authorities: []string{tc.authority}}
				claims.Subject = tc.subject
				return claims, nil
			}, func(ctx context.Context, tenant string, from, to time.Time) (Report, error) {
				called = true
				require.Equal(t, "acme", tenant)
				scoped, ok := core.TenantFromContext(ctx)
				require.True(t, ok)
				require.Equal(t, "acme", scoped)
				require.Equal(t, "2026-11-01", from.Format(DayLayout))
				require.Equal(t, from, to)
				return Report{Tenant: tenant, Epoch: new(time.Time)}, nil
			})
			r := httptest.NewRequest(http.MethodPost, InventoryPath, strings.NewReader(`{"query":"dailyUsage","variables":{"from":"2026-11-01","to":"2026-11-01"}}`))
			r.Header.Set("Authorization", "Bearer fixture")
			r.Header.Set(auth.ServiceTenantHeader, "acme")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.status == http.StatusOK, called)
			if called {
				var response struct{ Data map[string]Report }
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
				require.Equal(t, "acme", response.Data[document].Tenant)
			}
		})
	}
}

func TestUsageReportFailsClosedOnMissingOrUnsealedFigures(t *testing.T) {
	from, err := time.Parse(DayLayout, "2026-11-01")
	require.NoError(t, err)
	today := Floor(time.Now())
	epoch := time.Time{}
	zero := int64(0)
	valid := Day{Day: from.Format(DayLayout), Count: &zero}
	for _, tc := range []struct {
		name   string
		report Report
		ok     bool
	}{
		{"measured zero", Report{"acme", &epoch, []Day{valid}}, true},
		{"no proof", Report{"acme", &epoch, nil}, true},
		{"missing count", Report{"acme", &epoch, []Day{{Day: valid.Day}}}, false},
		{"wrong tenant", Report{"beta", &epoch, []Day{valid}}, false},
		{"missing epoch", Report{"acme", nil, []Day{valid}}, false},
		{"duplicate", Report{"acme", &epoch, []Day{valid, valid}}, false},
		{"current day", Report{"acme", &epoch, []Day{{Day: today.Format(DayLayout), Count: &zero}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []Kind{Balance, Flow} {
				err := tc.report.Validate("acme", kind, from, today)
				if tc.ok {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
			}
		})
	}
}

// A purge whose cut falls on a day splits that day between two incarnations for a FLOW
// (commands accepted that day may be either's), so the successor's first day is the next
// one. A BALANCE is taken at the day's end, after the predecessor's rows were erased, so
// the cut day itself is the successor's.
func TestUsageReportBoundsTheCutDayByKind(t *testing.T) {
	cutDay, err := time.Parse(DayLayout, "2026-11-01")
	require.NoError(t, err)
	cut := cutDay.Add(12 * time.Hour)
	zero := int64(0)
	onCut := Report{"acme", &cut, []Day{{Day: "2026-11-01", Count: &zero}}}
	before := Report{"acme", &cut, []Day{{Day: "2026-10-31", Count: &zero}}}
	after := Report{"acme", &cut, []Day{{Day: "2026-11-02", Count: &zero}}}
	to := cutDay.AddDate(0, 0, 5)
	from := cutDay.AddDate(0, 0, -5)

	require.NoError(t, onCut.Validate("acme", Balance, from, to))
	require.Error(t, onCut.Validate("acme", Flow, from, to))
	require.Error(t, before.Validate("acme", Balance, from, to))
	require.Error(t, before.Validate("acme", Flow, from, to))
	require.NoError(t, after.Validate("acme", Balance, from, to))
	require.NoError(t, after.Validate("acme", Flow, from, to))
	require.Equal(t, cutDay, FirstDay(Balance, cut))
	require.Equal(t, cutDay.AddDate(0, 0, 1), FirstDay(Flow, cut))
}
