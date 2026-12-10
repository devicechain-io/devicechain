// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usage collects and publishes validated tenant event usage.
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

// Export stages a validated export. An empty tenant filter selects the initial registry.
func Export(ctx context.Context, c Client, adminURL, eventURL, tenant string, days Range, format, output string, stdout io.Writer, dimensions bool) error {
	roster, err := readRegistry(ctx, c, adminURL)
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
		if err := writeRows(w, format, dimensions, func(write func(row) error) error {
			for _, entry := range selected {
				if err := collectDays(ctx, c, eventURL, entry, days, dimensions, write); err != nil {
					return fmt.Errorf("tenant %q: %w", entry.Token, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if err := verifyRegistry(ctx, c, adminURL, selected); err != nil {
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

func collectDays(ctx context.Context, c Client, url string, entry tenantEntry, days Range, dimensions bool, write func(row) error) error {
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
	if err := c.Query(ctx, url, query, variables, &result); err != nil {
		return fmt.Errorf("read daily event usage (requires usage:read): %w", err)
	}
	wantDays := int(days.to.Sub(days.from)/(24*time.Hour)) + 1
	if len(result.TenantEventUsage) != wantDays {
		return fmt.Errorf("expected %d usage days, got %d", wantDays, len(result.TenantEventUsage))
	}
	slices.SortFunc(result.TenantEventUsage, func(a, b usageDay) int { return strings.Compare(a.Day, b.Day) })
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
