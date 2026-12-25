// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// deviceGuardTriggers are the triggers schema.CheckControlGuardV20 requires.
var deviceGuardTriggers = []string{"dc_enforce_control_write", "dc_enforce_attr_protocol", "dc_enforce_attr_protocol_origin",
	schema.ControlConfigurationGuardTrigger}

func (api *Api) ControlReadiness(ctx context.Context, tenant string) (controljournal.ReadinessEvidence, error) {
	placement := api.RDB.EvidencePlacementOf(ctx)
	guard := schema.DeviceGuardV118()
	var incarnation rdb.TenantIncarnation
	out, err := api.ControlJournal.ReadReadiness(ctx, tenant, guard,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
			out.CanEnforce = control.Enforced
			var err error
			out.Guard, err = controljournal.SuccessorGuardState(tx, controljournal.DeviceManagement,
				deviceGuardTriggers, schema.CheckControlGuardV20(tx))
			if err != nil {
				return err
			}
			incarnation, err = controljournal.EvidenceIncarnation(tx, tenant, now)
			if err != nil {
				return err
			}
			for _, path := range []struct {
				kind control.Kind
				name string
			}{{control.KindDirect, controljournal.SharedAttribute}, {control.KindBulk, controljournal.BulkAttribute}} {
				found, err := controljournal.ObservedPath(tx, tenant, now, controljournal.StageAttributeObservation, path.kind, controljournal.BaselineCommitted)
				if err != nil {
					return err
				}
				if found {
					out.Paths = append(out.Paths, path.name)
				}
			}
			b := bindingOf(tenant, placement, incarnation)
			if attributeClaimsEnabled {
				route, err := controljournal.FloorRoute(ctx, controljournal.DeviceManagement, tenant, b.epoch, placement, now)
				if err != nil {
					return err
				}
				b.placement = controljournal.StoredPlacement(placement, route.Pin)
			}
			return deviceRouteEvidence(tx, out, b)
		})
	if err != nil {
		return out, readinessFailure("journal", err)
	}
	return api.finishControlReadiness(ctx, out, placement, incarnation)
}

// CheckRelease proves this store's part of a release before it is renewed.
func (api *Api) CheckRelease(ctx context.Context) error {
	placement := api.RDB.EvidencePlacementOf(ctx)
	return api.ControlJournal.CheckRelease(ctx, controljournal.DeviceManagement, deviceGuardTriggers, schema.CheckReleaseCatalog,
		func(tx *gorm.DB, now time.Time, out *controljournal.ReadinessEvidence) error {
			tx = tx.WithContext(schema.WithCheckedCatalog(tx.Statement.Context))
			out.CanEnforce = control.Enforced
			incarnation, err := controljournal.EvidenceIncarnation(tx, out.Tenant, now)
			if err != nil {
				return err
			}
			b := bindingOf(out.Tenant, placement, incarnation)
			route, err := controljournal.FloorRoute(ctx, controljournal.DeviceManagement, out.Tenant, b.epoch, placement, now)
			if err != nil {
				return err
			}
			b.placement = controljournal.StoredPlacement(placement, route.Pin)
			return deviceRouteEvidence(tx, out, b)
		})
}

func (api *Api) finishControlReadiness(ctx context.Context, out controljournal.ReadinessEvidence,
	placement rdb.EvidencePlacement, incarnation rdb.TenantIncarnation,
) (controljournal.ReadinessEvidence, error) {
	// The relay and command-delivery's corrective sync can occupy both slots.
	// Retry only a refusal before SQL starts. Allow 100ms for contention within
	// the 900ms probe (500ms journal budget and 250ms for the floor transaction).
	floor, err := api.floorObservation(ctx, api.RDB.EvidencePlacementOf(ctx), true)
	for retry := 0; errors.Is(err, errCommandEvidenceBusy) && retry < 10; retry++ {
		select {
		case <-ctx.Done():
			return out, readinessFailure("floor", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
		floor, err = api.floorObservation(ctx, api.RDB.EvidencePlacementOf(ctx), true)
	}
	if err != nil {
		return out, readinessFailure("floor", err)
	}
	logical := placement
	if attributeClaimsEnabled {
		route, err := controljournal.FloorRoute(ctx, controljournal.DeviceManagement, out.Tenant, floor.Incarnation, placement, time.Now())
		if err != nil {
			return out, readinessFailure("placement_changed", err)
		}
		logical.Generation = route.Live
	}
	if !matchesReadinessFloor(floor, out.Tenant, logical, incarnation) {
		return out, readinessFailure("floor_mismatch", controljournal.ErrStoreUnavailable)
	}
	if api.RDB.EvidencePlacementOf(ctx) != placement {
		return out, readinessFailure("placement_changed", controljournal.ErrStoreUnavailable)
	}
	out.Floor = controljournal.FloorVersion(floor)
	return out, nil
}

// Keep database details out of the drill output and preserve the resolver error.
func readinessFailure(stage string, err error) error {
	class := "other"
	switch {
	case errors.Is(err, errCommandEvidenceBusy):
		class = "command_evidence_busy"
	case errors.Is(err, controljournal.ErrReadinessBusy):
		class = "journal_busy"
	case errors.Is(err, context.DeadlineExceeded):
		class = "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		class = "canceled"
	case errors.Is(err, controljournal.ErrStoreUnavailable):
		class = "store_unavailable"
	default:
		if state := rdb.SQLState(err); state != "" {
			class = "postgres_" + state
		}
	}
	log.Warn().Str("stage", stage).Str("readiness_error", class).Msg("Claim readiness evidence unavailable")
	return err
}

// The primary floor and the journal use separate transactions. A purge or
// placement change between them invalidates the combined observation.
func matchesReadinessFloor(f control.ClaimFloor, tenant string, p rdb.EvidencePlacement, incarnation rdb.TenantIncarnation) bool {
	var epoch int64
	if !incarnation.Epoch.IsZero() {
		epoch = incarnation.Epoch.UnixMicro()
	}
	return p.Known && incarnation.Known && f.Valid() && f.Tenant == tenant &&
		f.Group == p.Group && f.Placement == p.Generation && f.Incarnation == epoch
}

// ReadReadiness supplies one tenant-routed, repeatable-read transaction.
// Include disabled devices and dormant definitions: re-enabling either is
// not a new boot. Report settings and counts, never a token, a credential
// or document contents. Empty results do not establish prior wire drain,
// including sessions, PSK bindings and issuers outside this store.
//
// A route is reported excluded only by a CLOSED record bound to b, and for a counted route only
// while nothing in this same read opens it: a write by a pod that ignores the record shows here.
func deviceRouteEvidence(tx *gorm.DB, out *controljournal.ReadinessEvidence, b routeBinding) error {
	tenant := out.Tenant
	var excluded map[string]DeviceRouteExclusion
	if b.known && b.tenant == tenant {
		var err error
		if excluded, err = excludedDeviceRoutes(tx, b); err != nil {
			return err
		}
	}
	closed := func(route string) bool { _, ok := excluded[route]; return ok }
	var proven []controljournal.RouteComponentEvidence
	report := func(route, subject string) {
		switch {
		case subject != "":
			out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: route, Subject: subject})
		case closed(route):
			out.Routes = append(out.Routes, controljournal.RouteEvidence{Route: route, Excluded: true})
			if part := deviceRouteParts[route]; part != "" {
				proven = append(proven, excluded[route].component(part))
			}
		}
	}
	for _, route := range []struct{ route, setting string }{
		{RouteHTTPPull, "device types with commandChannel HTTP_PULL"},
		{RouteLwM2M, "LwM2M command definitions"},
		{RouteSparkplug, "Sparkplug command definitions"},
	} {
		subject, err := controljournal.RouteSubject(route.setting, routeOpeners(tx, route.route, tenant))
		if err != nil {
			return err
		}
		report(route.route, subject)
	}
	// Every delivery of a stored revision passes the fence, so a closed route needs no count.
	if closed(RouteDesiredConfiguration) {
		report(RouteDesiredConfiguration, "")
		// Settling needed no unfinished publish. One recorded since, by a pod that
		// ignores the closure, takes the clearance away again.
		pending, err := listPendingDesiredPublishObligations(tx, tenant, "", 1)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			proven = append(proven, excluded[RouteDesiredConfiguration].component("PUBLISHERS_CLEAR"))
		}
	} else {
		revisions := tx.Model(&DeviceConfigurationRevision{}).Select("device_id").Where("tenant_id = ?", tenant)
		subject, err := controljournal.RouteSubject("devices with stored desired configuration",
			tx.Model(&Device{}).Where("id IN (?)", revisions).Where("tenant_id = ?", tenant))
		if err != nil {
			return err
		}
		report(RouteDesiredConfiguration, subject)
	}
	// A webhook lorawan_downlink connector may name an integration of any type, and the connectors
	// live in another service's store. So every type present counts as a route.
	var integrations []struct {
		Type  string
		Count int64
	}
	if err := tx.Model(&Integration{}).Select("type, COUNT(*) AS count").Where("tenant_id = ?", tenant).
		Group("type").Order("type").Scan(&integrations).Error; err != nil {
		return err
	}
	subject := ""
	if len(integrations) > 0 {
		names := make([]string, len(integrations))
		for i, v := range integrations {
			names[i] = fmt.Sprintf("%s: %d", v.Type, v.Count)
		}
		subject = "inbound integrations a lorawan_downlink connector can send through: " + strings.Join(names, ", ")
	}
	report(RouteLoRaWAN, subject)
	// Neither OTA nor MQTT 5 requires a dedicated device type. A device
	// can receive an assignment or connect without changing its profile.
	// OTA cannot be closed here. A closed MQTT5 route needs no count: every
	// downlink asks DownlinkMode, which passes the fence, before it is written.
	devices, err := controljournal.RouteSubject("devices", tx.Model(&Device{}).Where("tenant_id = ?", tenant))
	if err != nil {
		return err
	}
	if devices != "" {
		out.Routes = append(out.Routes,
			controljournal.RouteEvidence{Route: RouteOTA, Subject: "OTA assignments and download grants possible for " + devices})
	}
	mqtt5 := ""
	if devices != "" && !closed(RouteMQTT5) {
		mqtt5 = "MQTT 5 sessions and queued downlinks not excluded for " + devices
	}
	report(RouteMQTT5, mqtt5)
	return out.ProveComponents(tx, controljournal.DeviceManagement, proven...)
}

// deviceRouteParts names the manifest part each closed route establishes by itself.
var deviceRouteParts = map[string]string{
	RouteDesiredConfiguration: "CLOSED", RouteHTTPPull: "TYPES_CLOSED", RouteMQTT5: "LEASE_CLOSED",
}

// component identifies the closure by its generation and digest. Callers verified it.
func (e DeviceRouteExclusion) component(part string) controljournal.RouteComponentEvidence {
	return controljournal.RouteComponentEvidence{Route: e.Route, Part: part, Generation: e.Generation, Digest: e.EvidenceDigest}
}
