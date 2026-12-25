// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/usage"
)

// fakeUsage answers one month and knows a fixed list of tenants.
type fakeUsage struct {
	tenants []usage.TenantMonth
	err     error
}

func (f *fakeUsage) Month(_ context.Context, _, month string) (usage.Month, error) {
	return usage.Month{Month: month}, f.check(month)
}

func (f *fakeUsage) Tenants(_ context.Context, _, month, _, _, _ string, limit int) ([]usage.TenantMonth, error) {
	return f.tenants[:min(limit, len(f.tenants))], f.check(month)
}

func (f *fakeUsage) Tenant(_ context.Context, _, month, _, _, _, _ string) (usage.TenantDetail, error) {
	return usage.TenantDetail{}, f.check(month)
}

func (f *fakeUsage) Export(_ context.Context, _, month string, _ bool, write func([]string) error) error {
	if err := f.check(month); err != nil {
		return err
	}
	return errors.Join(write([]string{"month"}), f.err)
}

func (f *fakeUsage) check(month string) error {
	if month != "2026-12" {
		return usage.ErrMonth
	}
	return nil
}

type usageOnlyStore struct {
	oneInstanceStore
	usage *fakeUsage
	asked []string
}

func (s *usageOnlyStore) Usage() UsageReader { return s.usage }

func (s *usageOnlyStore) Authorized(_ context.Context, _ string, _ Actor, permission string) (bool, error) {
	s.asked = append(s.asked, permission)
	return permission == PermissionUsage, nil
}

func TestUsageRoutes(t *testing.T) {
	store := &usageOnlyStore{usage: &fakeUsage{tenants: []usage.TenantMonth{{Tenant: "a"}, {Tenant: "b", Epoch: "e"}, {Tenant: "c"}}}}
	h, err := NewHandler(store, previewActor, BuildCatalog("v1.14.0"), time.Minute)
	require.NoError(t, err)

	var page struct {
		Items     []usage.TenantMonth
		NextAfter string
	}
	require.NoError(t, json.Unmarshal(previewRequest(t, h, http.MethodGet, "/usage/tenants?month=2026-12&limit=2", nil, 200), &page))
	require.Len(t, page.Items, 2)
	require.Equal(t, "b~e", page.NextAfter)
	page.NextAfter = ""
	require.NoError(t, json.Unmarshal(previewRequest(t, h, http.MethodGet, "/usage/tenants?month=2026-12&limit=3", nil, 200), &page))
	require.Len(t, page.Items, 3)
	require.Empty(t, page.NextAfter)
	previewRequest(t, h, http.MethodGet, "/usage/tenants?month=2026-12&limit=0", nil, 400)
	previewRequest(t, h, http.MethodGet, "/usage/export?month=2026-12&rows=hour", nil, 400)
	require.Equal(t, "month\n", string(previewRequest(t, h, http.MethodGet, "/usage/export?month=2026-12&rows=day", nil, 200)))
	previewRequest(t, h, http.MethodGet, "/instances", nil, 404)
	require.Equal(t, PermissionRead, store.asked[len(store.asked)-1], "usage does not open the inventory")

	store.usage.err = errors.New("database went away")
	r := httptest.NewRequest(http.MethodGet, "/provider/v1/projects/project-a/usage/export?month=2026-12", nil)
	r.Header.Set("Authorization", "Bearer test")
	require.PanicsWithValue(t, http.ErrAbortHandler, func() { h.ServeHTTP(httptest.NewRecorder(), r) }, "a short file must not look complete")
}
