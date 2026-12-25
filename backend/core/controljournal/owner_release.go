// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// releaseCatalogFor is how long one clean guard inspection serves renewals. The
// guard belongs to the store, not to a tenant, and a release outlives this many times.
const releaseCatalogFor = time.Second

var releaseRefusals = log.Sample(&zerolog.BurstSampler{Burst: 5, Period: time.Minute})

// ownerRoutes are the routes each owner alone proves excluded for a tenant.
// User-management's readiness table is held to the same list by a test.
var ownerRoutes = map[string][]string{
	CommandDelivery:  {"MARK_COMMAND_SENT", "CONFIRM_COMMAND_DISPATCH", "LORAWAN", "LWM2M", "SPARKPLUG"},
	DeviceManagement: {"HTTP_PULL", "MQTT5", "DESIRED_CONFIGURATION"},
}

// OpenRoutes names the routes this owner's evidence does not prove excluded, once
// each. Two areas also describe a route the other one judges. Device-management
// counts what an adapter could use, which proves nothing either way.
// Command-delivery names the state of its own pull closure, which must be closed.
func (e ReadinessEvidence) OpenRoutes(owner string) []string {
	required, ok := ownerRoutes[owner]
	if !ok {
		return []string{"unknown owner " + owner}
	}
	seen := make(map[string]int, len(e.Routes))
	var open []string
	for _, r := range e.Routes {
		if owner == DeviceManagement && (r.Route == "LORAWAN" || r.Route == "LWM2M" || r.Route == "SPARKPLUG" || r.Route == "OTA") {
			continue
		}
		closed := r.Excluded && r.Subject == "" || owner == CommandDelivery && r.Route == "HTTP_PULL" && r.Subject == "CLOSED"
		if closed {
			seen[r.Route]++
		}
		if !closed && !slices.Contains(required, r.Route) {
			open = append(open, r.Route)
		} else if !closed {
			seen[r.Route] = -len(e.Routes)
		}
	}
	for _, route := range required {
		if seen[route] != 1 {
			open = append(open, route)
		}
	}
	slices.Sort(open)
	return slices.Compact(open)
}

// CheckRelease is an owner's own test before it accepts a renewed release: its
// guard is armed and every route it proves is still excluded for the tenant.
// Unlike ReadReadiness it is not spaced and does not look at open sends, because
// every released tenant needs it on every renewal while commands are flowing.
// A failed read refuses the renewal as unavailable. Nothing here records a loss.
func (j *Journal) CheckRelease(ctx context.Context, owner string, triggers []string, inspect func(*gorm.DB) error,
	routes func(*gorm.DB, time.Time, *ReadinessEvidence) error,
) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	ctx, cancel := context.WithTimeout(ctx, readinessBudget)
	defer cancel()
	db := j.EvidenceDB(ctx)
	if db == nil || db.Dialector.Name() != "postgres" {
		return ErrStoreUnavailable
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Read the pool's only connection first: whoever held it may have just inspected.
		started := time.Now()
		var now time.Time
		if err := tx.Raw(`SELECT statement_timestamp() FROM (SELECT set_config('statement_timeout','450',true),
 set_config('lock_timeout','100',true)) limits`).Scan(&now).Error; err != nil {
			return err
		}
		if started.UnixNano() >= j.releaseCatalogUntil.Load() {
			state, err := SuccessorGuardState(tx, owner, triggers, inspect(tx))
			if err != nil {
				return err
			}
			if state != GuardArmed {
				return fmt.Errorf("%w: guard %s", ErrOwnerProof, state)
			}
			j.releaseCatalogUntil.Store(started.Add(releaseCatalogFor).UnixNano())
		}
		out := ReadinessProbe(tenant)
		if err := routes(tx, now, &out); err != nil {
			return err
		}
		if open := out.OpenRoutes(owner); len(open) != 0 {
			return fmt.Errorf("%w: not excluded: %s", ErrOwnerProof, strings.Join(open, " "))
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrOwnerProof) {
		err = errors.Join(ErrStoreUnavailable, err)
	}
	releaseRefusals.Warn().Err(err).Str("tenant", tenant).Msg("Claim release renewal refused by its owner")
	return err
}
