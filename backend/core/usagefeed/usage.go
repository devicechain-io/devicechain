// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usagefeed carries sealed, tenant-scoped daily usage from the area that measured it.
package usagefeed

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"gorm.io/gorm"
)

const (
	InventoryPath = "/internal/usage/registered-devices"
	CommandsPath  = "/internal/usage/commands-accepted"
	DayLayout     = "2006-01-02"
	MaxDays       = 366
	document      = "dailyUsage"
)

type Day struct {
	Day   string `json:"day"`
	Count *int64 `json:"count"`
}

type Report struct {
	Tenant string     `json:"tenant"`
	Epoch  *time.Time `json:"epoch"`
	Days   []Day      `json:"days"`
}

type Reader func(context.Context, string, time.Time, time.Time) (Report, error)

func Floor(t time.Time) time.Time {
	return t.UTC().Truncate(24 * time.Hour)
}

// FirstFullDay excludes a partial admission day or a day overlapping a purged incarnation.
func FirstFullDay(t time.Time) time.Time {
	return Floor(t).AddDate(0, 0, 1)
}

// Kind says how a daily figure is measured, which decides the first day a tenant
// incarnation may own after the purge of the previous one.
type Kind int

const (
	// Balance is measured at the day's END (registered devices). The day a purge completes
	// belongs to the successor: by its cutoff the previous incarnation's rows are gone.
	Balance Kind = iota
	// Flow is summed over the day (commands accepted). The day a purge completes is shared
	// with the previous incarnation, so the successor's first day is the next one.
	Flow
)

// FirstDay is the first day a figure of this kind may be served for an incarnation whose
// predecessor's purge completed (or, as a coarser bound, began) at t.
func FirstDay(kind Kind, t time.Time) time.Time {
	if kind == Balance {
		return Floor(t)
	}
	return FirstFullDay(t)
}

func ValidRange(from, to time.Time) bool {
	return !from.IsZero() && !to.Before(from) && !to.After(from.AddDate(0, 0, MaxDays-1))
}

// Incarnation reads the source's local erasure fence on the same transaction as its totals.
func Incarnation(tx *gorm.DB, tenant string) (rdb.PurgedTenant, error) {
	var latest rdb.PurgedTenant
	result := tx.Where("token = ?", tenant).Order("(completed_at IS NULL) DESC").
		Order("epoch DESC").Limit(1).Find(&latest)
	if result.Error != nil {
		return latest, result.Error
	}
	if result.RowsAffected != 0 && latest.CompletedAt == nil {
		return latest, rdb.ErrTenantPurged
	}
	return latest, nil
}

// Validate checks the whole report before any of its days can be imported. Missing days
// mean unavailable. A present day may contain a measured zero.
func (r Report) Validate(tenant string, kind Kind, from, to time.Time) error {
	if r.Tenant != tenant || r.Epoch == nil {
		return fmt.Errorf("usage report is missing the expected tenant incarnation")
	}
	seen := make(map[string]bool, len(r.Days))
	for _, d := range r.Days {
		day, err := time.Parse(DayLayout, d.Day)
		if err != nil || day.Before(from) || day.After(to) || (!r.Epoch.IsZero() && day.Before(FirstDay(kind, *r.Epoch))) ||
			!day.Before(Floor(time.Now())) || d.Count == nil || *d.Count < 0 || *d.Count > 1<<53 || seen[d.Day] {
			return fmt.Errorf("invalid sealed usage day")
		}
		seen[d.Day] = true
	}
	return nil
}

// Pull uses the same service token mint and transport as other area peers.
func Pull(peer svcclient.Seam, path string) Reader {
	url := strings.TrimSuffix(peer.URL, "/graphql") + path
	return func(ctx context.Context, tenant string, from, to time.Time) (Report, error) {
		var result struct{ DailyUsage *Report }
		err := peer.Client.Query(ctx, url, tenant, document, map[string]any{
			"from": from.Format(DayLayout), "to": to.Format(DayLayout),
		}, &result)
		if err != nil {
			return Report{}, err
		}
		if result.DailyUsage == nil {
			return Report{}, fmt.Errorf("usage source returned no report")
		}
		return *result.DailyUsage, nil
	}
}

// Handler answers only event-management's service token with the named usage grant.
// Its fixed document gives the caller neither arbitrary GraphQL nor a cross-tenant scan.
func Handler(gate *core.ReadinessGate, read Reader) http.Handler {
	return handler(func(token string) (*auth.Claims, error) {
		if v := gate.Validator(); v != nil {
			return v.ValidateService(token)
		}
		return nil, auth.ErrUnauthenticated
	}, read)
}

func handler(validate func(string) (*auth.Claims, error), read Reader) http.Handler {
	inflight := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := auth.BearerToken(r.Header)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		claims, err := validate(token)
		if err != nil || !admits(claims) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		tenant := r.Header.Get(auth.ServiceTenantHeader)
		if core.ValidateToken(tenant) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case inflight <- struct{}{}:
			defer func() { <-inflight }()
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		ctx, cancel := context.WithTimeout(core.WithTenant(r.Context(), tenant), 3*time.Second)
		defer cancel()
		controller := http.NewResponseController(w)
		deadline, _ := ctx.Deadline()
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		var request struct {
			Query     string
			Variables struct{ From, To string }
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		if err := dec.Decode(&request); err != nil || request.Query != document {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		from, fromErr := time.Parse(DayLayout, request.Variables.From)
		to, toErr := time.Parse(DayLayout, request.Variables.To)
		if fromErr != nil || toErr != nil || !ValidRange(from, to) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		report, err := read(ctx, tenant, from, to)
		if err != nil || ctx.Err() != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Data map[string]Report `json:"data"`
		}{map[string]Report{document: report}})
	})
}

func admits(claims *auth.Claims) bool {
	return claims != nil && claims.TokenType == auth.TokenTypeService && claims.Subject == "event-management" &&
		slices.Contains(claims.Authorities, string(auth.UsageRead))
}
