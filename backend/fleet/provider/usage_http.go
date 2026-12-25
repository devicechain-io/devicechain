// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/csv"
	"errors"
	"net/http"

	"github.com/devicechain-io/dc-fleet/usage"
)

// UsageReader adds up the usage collected for a provider project.
type UsageReader interface {
	Month(ctx context.Context, project, month string) (usage.Month, error)
	Tenants(ctx context.Context, project, month, cluster, instance, after string, limit int) ([]usage.TenantMonth, error)
	Tenant(ctx context.Context, project, month, cluster, instance, tenant, epoch string) (usage.TenantDetail, error)
	Export(ctx context.Context, project, month string, daily bool, write func([]string) error) error
}

// Usage reads what the cluster observers collected into the same database.
func (s *PostgresStore) Usage() UsageReader { return usage.NewStore(s.db) }

func usageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, usage.ErrMonth):
		fail(w, http.StatusBadRequest, "InvalidMonth")
	case errors.Is(err, usage.ErrNotFound):
		fail(w, http.StatusNotFound, CodeNotFound)
	default:
		storeError(w, err)
	}
}

func (h *handler) usageMonth(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	month, err := h.store.Usage().Month(r.Context(), project, r.URL.Query().Get("month"))
	if err != nil {
		usageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, month)
}

func (h *handler) usageTenants(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	query := r.URL.Query()
	limit, ok := pageLimit(w, query)
	if !ok {
		return
	}
	items, err := h.store.Usage().Tenants(r.Context(), project, query.Get("month"), query.Get("cluster"),
		query.Get("instance"), query.Get("after"), limit+1)
	if err != nil {
		usageError(w, err)
		return
	}
	page := struct {
		Items     []usage.TenantMonth `json:"items"`
		NextAfter string              `json:"nextAfter,omitempty"`
	}{Items: items}
	if len(items) > limit {
		page.Items, page.NextAfter = items[:limit], items[limit-1].Cursor()
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *handler) usageTenant(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	query := r.URL.Query()
	detail, err := h.store.Usage().Tenant(r.Context(), project, query.Get("month"), query.Get("cluster"),
		query.Get("instance"), query.Get("tenant"), query.Get("epoch"))
	if err != nil {
		usageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *handler) usageExport(w http.ResponseWriter, r *http.Request, project string, _ Actor) {
	query := r.URL.Query()
	rows := query.Get("rows")
	if rows != "" && rows != "month" && rows != "day" {
		fail(w, http.StatusBadRequest, "InvalidRows")
		return
	}
	file := csv.NewWriter(w)
	started := false
	err := h.store.Usage().Export(r.Context(), project, query.Get("month"), rows == "day", func(line []string) error {
		if !started {
			started = true
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="usage-`+query.Get("month")+`.csv"`)
		}
		return file.Write(line)
	})
	if err != nil && !started {
		usageError(w, err)
		return
	}
	file.Flush()
	if err != nil || file.Error() != nil {
		// The status is already sent. A cut connection is the only honest sign that the file is short.
		panic(http.ErrAbortHandler)
	}
}
