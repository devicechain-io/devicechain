// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usage collects and publishes validated tenant usage.
package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const registryQuery = `query {
  tenants { id token purgeState tier { token } }
}`

const usageQueryFields = `query($tenant: String!, $from: String!, $to: String!) {
  tenantEventUsage(tenant: $tenant, from: $from, to: $to) {
    tenant day eventsIngested devicesActive devicesPeak devicesAvg complete
`
const usageQuery = usageQueryFields + "  }\n}"
const usageQueryWithDimensions = usageQueryFields + "    registeredDevices commandsAccepted\n  }\n}"

const inferenceQuery = `query($tenant: String!, $from: String!, $to: String!) {
  tenantInferenceUsage(tenant: $tenant, from: $from, to: $to) {
    tenant day count quality
  }
}`

const connectorQuery = `query($tenant: String!, $from: String!, $to: String!) {
  tenantConnectorUsage(tenant: $tenant, from: $from, to: $to) {
    tenant day count quality
  }
}`

const dayLayout = "2006-01-02"

type Range struct {
	from, to time.Time
}

// ParseRange validates the inclusive UTC date range before any session is opened.
func ParseRange(from, to string) (Range, error) {
	start, err := time.Parse(dayLayout, from)
	if err != nil || start.Format(dayLayout) != from {
		return Range{}, fmt.Errorf("--from must be a UTC date written YYYY-MM-DD")
	}
	if start.Year() < 1970 {
		return Range{}, fmt.Errorf("--from must be on or after 1970-01-01")
	}
	end, err := time.Parse(dayLayout, to)
	if err != nil || end.Format(dayLayout) != to {
		return Range{}, fmt.Errorf("--to must be a UTC date written YYYY-MM-DD")
	}
	if end.Before(start) {
		return Range{}, fmt.Errorf("--to must be on or after --from")
	}
	if end.After(start.AddDate(0, 0, 365)) {
		return Range{}, fmt.Errorf("date range may include at most 366 days")
	}
	return Range{from: start, to: end}, nil
}

type Client interface {
	Query(ctx context.Context, endpoint, query string, variables map[string]any, out any) error
}

// Endpoints holds admin URLs. Empty AI or Connectors URLs omit those dimensions.
type Endpoints struct {
	Registry, Events string
	AI, Connectors   string
}

type tenantEntry struct {
	ID         string
	Token      string
	PurgeState string
	Tier       struct{ Token string }
}

// Nullable wire fields distinguish missing and null values from measured zeroes and false.
type usageDay struct {
	Tenant            string
	Day               string
	EventsIngested    *int64
	DevicesActive     *int32
	DevicesPeak       *int32
	DevicesAvg        *float64
	Complete          *bool
	RegisteredDevices json.RawMessage
	CommandsAccepted  json.RawMessage
}

type admissionDay struct {
	Tenant  string
	Day     string
	Count   *int64
	Quality string
}

// Export stages a validated export. An empty tenant filter selects the initial registry.
// Export stages a validated export. An empty tenant filter selects the initial registry.
func Export(ctx context.Context, c Client, urls Endpoints, tenant string, days Range, format, output string, stdout io.Writer, dimensions bool) error {
	roster, err := readRegistry(ctx, c, urls.Registry)
	if err != nil {
		return err
	}
	var selected []tenantEntry
	if tenant != "" {
		entry, ok := roster[tenant]
		if !ok {
			return fmt.Errorf("tenant %q was not found in the registry", tenant)
		}
		selected = append(selected, entry)
	} else {
		for _, entry := range roster {
			selected = append(selected, entry)
		}
		slices.SortFunc(selected, func(a, b tenantEntry) int { return strings.Compare(a.Token, b.Token) })
	}
	for _, entry := range selected {
		if err := checkActive(entry); err != nil {
			return err
		}
	}

	return publish(output, stdout, func(w io.Writer) error {
		if err := writeRows(w, format, urls, dimensions, func(write func(row) error) error {
			for _, entry := range selected {
				if err := collectDays(ctx, c, urls, entry, days, dimensions, write); err != nil {
					return fmt.Errorf("tenant %q: %w", entry.Token, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if err := verifyRegistry(ctx, c, urls.Registry, selected); err != nil {
			return err
		}
		return ctx.Err()
	})
}

func readRegistry(ctx context.Context, c Client, url string) (map[string]tenantEntry, error) {
	var result struct{ Tenants []tenantEntry }
	if err := c.Query(ctx, url, registryQuery, nil, &result); err != nil {
		return nil, fmt.Errorf("read tenant registry (requires tenant:read): %w", err)
	}
	if result.Tenants == nil {
		return nil, fmt.Errorf("tenant registry response is missing the tenants list")
	}
	byToken := make(map[string]tenantEntry, len(result.Tenants))
	for _, entry := range result.Tenants {
		if entry.ID == "" || entry.Token == "" || entry.Tier.Token == "" || entry.PurgeState == "" {
			return nil, fmt.Errorf("tenant %q: registry entry is missing id, token, tier token, or purge state", entry.Token)
		}
		if _, ok := byToken[entry.Token]; ok {
			return nil, fmt.Errorf("tenant %q appears more than once in the registry", entry.Token)
		}
		byToken[entry.Token] = entry
	}
	return byToken, nil
}

func checkActive(entry tenantEntry) error {
	if entry.PurgeState != "active" {
		return fmt.Errorf("tenant %q has purge state %q, expected active", entry.Token, entry.PurgeState)
	}
	return nil
}

func verifyRegistry(ctx context.Context, c Client, url string, selected []tenantEntry) error {
	current, err := readRegistry(ctx, c, url)
	if err != nil {
		return fmt.Errorf("recheck registry before publication: %w", err)
	}
	for _, entry := range selected {
		now, ok := current[entry.Token]
		if !ok {
			return fmt.Errorf("tenant %q vanished from the registry during export", entry.Token)
		}
		if now.ID != entry.ID {
			return fmt.Errorf("tenant token %q was reused during export", entry.Token)
		}
		if err := checkActive(now); err != nil {
			return err
		}
	}
	return nil
}

func collectDays(ctx context.Context, c Client, urls Endpoints, entry tenantEntry, days Range, dimensions bool, write func(row) error) error {
	variables := map[string]any{
		"tenant": entry.Token,
		"from":   days.from.Format(dayLayout),
		"to":     days.to.Format(dayLayout),
	}
	var result struct{ TenantEventUsage []usageDay }
	query := usageQuery
	if dimensions {
		query = usageQueryWithDimensions
	}
	if err := c.Query(ctx, urls.Events, query, variables, &result); err != nil {
		return fmt.Errorf("read daily event usage (requires usage:read): %w", err)
	}
	wantDays := int(days.to.Sub(days.from)/(24*time.Hour)) + 1
	if len(result.TenantEventUsage) != wantDays {
		return fmt.Errorf("expected %d usage days, got %d", wantDays, len(result.TenantEventUsage))
	}
	slices.SortFunc(result.TenantEventUsage, func(a, b usageDay) int { return strings.Compare(a.Day, b.Day) })
	var ai struct{ TenantInferenceUsage []admissionDay }
	if urls.AI != "" {
		if err := c.Query(ctx, urls.AI, inferenceQuery, variables, &ai); err != nil {
			return fmt.Errorf("read AI admissions (requires usage:read): %w", err)
		}
		if err := validateAdmissions(ai.TenantInferenceUsage, entry.Token, days, wantDays); err != nil {
			return fmt.Errorf("AI admissions: %w", err)
		}
	}
	var connectors struct{ TenantConnectorUsage []admissionDay }
	if urls.Connectors != "" {
		if err := c.Query(ctx, urls.Connectors, connectorQuery, variables, &connectors); err != nil {
			return fmt.Errorf("read connector admissions (requires usage:read): %w", err)
		}
		if err := validateAdmissions(connectors.TenantConnectorUsage, entry.Token, days, wantDays); err != nil {
			return fmt.Errorf("connector admissions: %w", err)
		}
	}
	for i, day := range result.TenantEventUsage {
		wantDay := days.from.AddDate(0, 0, i).Format(dayLayout)
		if day.Day != wantDay {
			return fmt.Errorf("expected one usage row for %s, got day %q", wantDay, day.Day)
		}
		if day.Tenant != entry.Token {
			return fmt.Errorf("usage row for %s returned unexpected tenant %q", wantDay, day.Tenant)
		}
		if day.Complete == nil {
			return fmt.Errorf("usage row for %s is missing complete", wantDay)
		}
		if day.EventsIngested == nil || day.DevicesActive == nil || day.DevicesPeak == nil || day.DevicesAvg == nil {
			return fmt.Errorf("usage row for %s is missing one or more usage figures", wantDay)
		}
		r := row{
			Tenant: day.Tenant, Tier: entry.Tier.Token, Day: day.Day,
			EventsIngested: *day.EventsIngested, DevicesActive: *day.DevicesActive,
			DevicesPeak: *day.DevicesPeak, DevicesAvg: *day.DevicesAvg, Complete: *day.Complete,
		}
		if urls.AI != "" {
			d := ai.TenantInferenceUsage[i]
			r.AIAdmissions, r.AIQuality = d.Count, d.Quality
		}
		if urls.Connectors != "" {
			d := connectors.TenantConnectorUsage[i]
			r.ConnectorAdmissions, r.ConnectorQuality = d.Count, d.Quality
		}
		if dimensions {
			if !readCount(day.RegisteredDevices, &r.dimensions.RegisteredDevices) ||
				!readCount(day.CommandsAccepted, &r.dimensions.CommandsAccepted) {
				return fmt.Errorf("usage row for %s is missing or has an invalid registeredDevices or commandsAccepted figure", day.Day)
			}
		}
		if err := write(r); err != nil {
			return err
		}
	}
	return nil
}

func readCount(value json.RawMessage, out **int64) bool {
	return json.Unmarshal(value, out) == nil && (*out == nil || **out >= 0)
}

// Sort each response independently before joining by day. A missing receipt
// day is unavailable coverage, even when the corresponding event day is complete.
func validateAdmissions(rows []admissionDay, tenant string, days Range, wantDays int) error {
	if len(rows) != wantDays {
		return fmt.Errorf("expected %d admission days, got %d", wantDays, len(rows))
	}
	slices.SortFunc(rows, func(a, b admissionDay) int { return strings.Compare(a.Day, b.Day) })
	for i, d := range rows {
		want := days.from.AddDate(0, 0, i).Format(dayLayout)
		if d.Day != want {
			return fmt.Errorf("expected one admission row for %s, got day %q", want, d.Day)
		}
		if d.Tenant != tenant {
			return fmt.Errorf("admission row for %s returned unexpected tenant %q", want, d.Tenant)
		}
		if d.Count == nil || *d.Count < 0 {
			return fmt.Errorf("missing or invalid admission count for %s", want)
		}
		if d.Quality != "LOWER_BOUND" {
			return fmt.Errorf("expected LOWER_BOUND quality for %s, got %q", want, d.Quality)
		}
	}
	return nil
}
