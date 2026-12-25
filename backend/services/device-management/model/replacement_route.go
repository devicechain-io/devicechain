// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/devicealias"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReplacementProof covers facts the device catalog cannot establish. A zero
// value, incomplete inventory or stale evidence must never authorize a swap.
// A normal external ID (e.g. a VIN) alone proves no adapter subscription.
type ReplacementProof struct {
	DirectMQTT, MQTT5ListenerAbsent, ExternalMQTTExcluded bool
	HTTPIngestExcluded, DelegatedWritersExcluded          bool
	LwM2MExcluded, SparkplugExcluded                      bool
	// Include former bindings, publisher logins and still deliverable work.
	// A terminal status alone cannot recall a previously delegated send.
	UntaggedEffectsSettled bool
}

func routeRefusal(route, remedy string) error {
	return fmt.Errorf("%w: %s. %s.", unitswap.ErrBlocked, route, remedy)
}

// requireUnitMQTT runs only inside replacement, after lockUnit. Re-read
// after the wait, never from the lookup or its DeviceType preload. Writers
// take profile/type before device, so take those earlier locks NOWAIT here.
func (api *Api) requireUnitMQTT(tx *gorm.DB, id uint) error {
	return api.checkUnitRoutes(tx, id, &unitRoutes{strict: true})
}

// unitRoutesInUse names the routes of the locked device that a confirmation covers in a tenant that
// does not enforce claims. The names are for people to read, so nothing is pinned.
func (api *Api) unitRoutesInUse(tx *gorm.DB, id uint) ([]string, error) {
	routes := unitRoutes{found: []string{}}
	err := api.checkUnitRoutes(tx, id, &routes)
	return routes.found, err
}

func (api *Api) unenforcedNotice(tx *gorm.DB, id uint) (string, error) {
	routes, err := api.unitRoutesInUse(tx, id)
	if err != nil {
		return "", err
	}
	var out string
	if len(routes) != 0 {
		out = "Your confirmation also covers what reaches this device outside its own MQTT session: " + strings.Join(routes, ", ") + ". "
	}
	if api.DeviceAuthMode != "" && api.DeviceAuthMode != "required" {
		out += fmt.Sprintf("Warning: device authentication is %q on this instance, so the old device can still send data as this device without a credential. ", api.DeviceAuthMode)
	}
	return out, nil
}

// unitRoutes refuses at the first route when strict, and else collects their names.
type unitRoutes struct {
	strict bool
	found  []string
}

func (r *unitRoutes) refuse(route, remedy string) error {
	if r.strict {
		return routeRefusal(route, remedy)
	}
	if !slices.Contains(r.found, route) {
		r.found = append(r.found, route)
	}
	return nil
}

func (r *unitRoutes) pin(tx *gorm.DB, lock clause.Locking) *gorm.DB {
	if r.strict {
		return tx.Clauses(lock)
	}
	return tx
}

// missing refuses for a row that must exist. A list is not cut short by a database error.
func (r *unitRoutes) missing(err error, route, remedy string) error {
	if !r.strict && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return r.refuse(route, remedy)
}

func (api *Api) checkUnitRoutes(tx *gorm.DB, id uint, r *unitRoutes) error {
	var d Device
	if err := tx.First(&d, id).Error; err != nil {
		return err
	}
	if d.GatewayId != nil {
		if err := r.refuse("gateway child", "Detach the device from its gateway and connect it directly over MQTT"); err != nil {
			return err
		}
	}
	share := clause.Locking{Strength: "SHARE", Options: "NOWAIT"}
	var dt DeviceType
	if d.DeviceTypeId == 0 {
		if err := r.refuse("missing device type", "Assign a device type with the PUBLISH command channel"); err != nil {
			return err
		}
	} else if err := r.pin(tx, share).Take(&dt, d.DeviceTypeId).Error; err != nil {
		if err := r.missing(err, "unknown device type", "Restore the device type and retry after any concurrent edits finish"); err != nil {
			return err
		}
	}
	if dt.CommandChannel.Valid {
		switch dt.CommandChannel.String {
		case CommandChannelHTTPPull:
			if err := r.refuse(RouteHTTPPull, "Change the device type's command channel to PUBLISH and retire outstanding polls"); err != nil {
				return err
			}
		case CommandChannelPublish:
		default:
			if err := r.refuse("unknown command channel", "Set the device type's command channel to PUBLISH"); err != nil {
				return err
			}
		}
	}
	if dt.ProfileId != nil {
		if err := checkUnitProfile(tx, *dt.ProfileId, share, r); err != nil {
			return err
		}
	}
	if err := checkUnitIntegrations(tx, &d, share, r); err != nil {
		return err
	}
	proof, err := api.Replacement.RouteProof(tx, &d)
	if err != nil {
		return fmt.Errorf("%w: route evidence unavailable. Restore the replacement owner's evidence and retry: %w", unitswap.ErrBlocked, err)
	}
	// Sync and re-enable resend the latest document by logical device.
	// Even an APPLIED report cannot prevent this send to the next unit.
	if r.strict {
		if err := lockDeviceConfiguration(tx.Statement.Context, tx, id); err != nil {
			return err
		}
	}
	latest, err := latestConfigurationRevision(tx, id)
	if err != nil {
		return err
	}
	// Presence is closure: excludedDeviceRoutes lists only CLOSED, bound, verified records.
	excluded := map[string]DeviceRouteExclusion{}
	if (!proof.MQTT5ListenerAbsent || latest != nil) && routeFenced(tx) {
		// Use the same incarnation-bound, drained closure as readiness. Pin
		// it through commit so the listener cannot reopen behind the read.
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		b, err := readRouteBinding(tx, d.TenantId, api.RDB.EvidencePlacementOf(tx.Statement.Context), now)
		if err != nil {
			return err
		}
		excluded, err = excludedDeviceRoutes(r.pin(tx, share).Session(&gorm.Session{}), b)
		if err != nil {
			return err
		}
	}
	_, configurationClosed := excluded[RouteDesiredConfiguration]
	_, mqtt5Closed := excluded[RouteMQTT5]
	if !r.strict {
		// The rest of the evidence says what is excluded, not what this device uses.
		if latest != nil && !configurationClosed {
			r.found = append(r.found, RouteDesiredConfiguration)
		}
		if !proof.MQTT5ListenerAbsent && !mqtt5Closed {
			r.found = append(r.found, RouteMQTT5)
		}
		return nil
	}
	switch {
	case !proof.LwM2MExcluded:
		return routeRefusal(RouteLwM2M, "Remove the endpoint binding and retire the adapter session")
	case !proof.SparkplugExcluded:
		return routeRefusal(RouteSparkplug, "Remove the node or device binding from the Sparkplug host")
	case !proof.ExternalMQTTExcluded:
		return routeRefusal("external MQTT bridge", "Remove the external broker mapping for this device")
	case !proof.HTTPIngestExcluded:
		return routeRefusal("HTTP ingest", "Exclude this device from HTTP event and report ingestion")
	case !proof.DelegatedWritersExcluded:
		return routeRefusal("delegated writer", "Revoke delegated telemetry, report, reply and downlink access for this device")
	case latest != nil && !configurationClosed:
		return routeRefusal(RouteDesiredConfiguration, "Close and settle desired configuration delivery before resuming")
	case !proof.MQTT5ListenerAbsent && !mqtt5Closed:
		return routeRefusal(RouteMQTT5, "Disable the MQTT 5 listener or close and settle the tenant's MQTT 5 route")
	case !proof.DirectMQTT:
		return routeRefusal("unclassified transport", "Verify that only the device's own broker MQTT session can carry its traffic")
	case !proof.UntaggedEffectsSettled:
		return routeRefusal("unqualified writer history", "Reconcile outstanding unbound commands, reports and broker writes before resuming")
	}
	return nil
}

func checkUnitProfile(tx *gorm.DB, id uint, share clause.Locking, r *unitRoutes) error {
	var profile DeviceProfile
	if err := r.pin(tx, share).Take(&profile, id).Error; err != nil {
		return r.missing(err, "unclassified profile", "Restore the device profile and retry after any concurrent edits finish")
	}
	if !profile.ActiveVersion.Valid {
		return nil
	}
	var version DeviceProfileVersion
	if err := tx.Where("device_profile_id = ? AND version = ?", id, profile.ActiveVersion.Int32).Take(&version).Error; err != nil {
		return r.missing(err, "unknown profile version", "Restore the active device profile version")
	}
	snapshot, err := parseProfileSnapshot(version.Snapshot)
	if err != nil || len(version.Snapshot) == 0 || string(version.Snapshot) == "null" {
		return r.refuse("unreadable profile", "Publish a valid command vocabulary")
	}
	for _, cmd := range snapshot.Commands {
		if cmd == nil || cmd.CommandKey == "" {
			if err := r.refuse("unknown command", "Publish a valid command vocabulary"); err != nil {
				return err
			}
			continue
		}
		for _, route := range []string{RouteSparkplug, RouteLwM2M} {
			if strings.HasPrefix(cmd.CommandKey, strings.ToLower(route)+".") {
				if err := r.refuse(route, "Publish a profile without this adapter's commands"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ResolveIntegrationDevice requires both a held alias and a matching type
// scope. Device writes serialize alias changes. Pin integration creates and
// updates before reading scopes so even an absent scope stays absent.
func checkUnitIntegrations(tx *gorm.DB, d *Device, share clause.Locking, r *unitRoutes) error {
	var aliases []DeviceAlias
	if err := tx.Where("tenant_id = ? AND device_id = ?", d.TenantId, d.ID).Find(&aliases).Error; err != nil || len(aliases) == 0 {
		return err
	}
	// Outbound connectors resolve these two aliases independently of the
	// inbound sender's scope or enabled bit.
	for _, a := range aliases {
		if a.Scheme == devicealias.SchemeDevEUI || a.Scheme == devicealias.SchemeTTSDeviceID {
			if err := r.refuse(RouteLoRaWAN, "Remove the network server mapping and settle outstanding downlinks"); err != nil {
				return err
			}
		} else if !devicealias.IsCustomScheme(a.Scheme) {
			if err := r.refuse("unknown alias", "Identify and retire the sender that uses this alias"); err != nil {
				return err
			}
		}
	}
	var sources []Integration
	if r.strict {
		if err := lockIntegrationCreates(tx, d.TenantId); err != nil {
			return err
		}
		if err := routeOpeners(tx, RouteLoRaWAN, d.TenantId).Clauses(share).Order("id").Find(&sources).Error; err != nil {
			return err
		}
	}
	scope := tx.Model(&IntegrationDeviceType{}).Select("integration_id").Where("tenant_id = ? AND device_type_id = ?", d.TenantId, d.DeviceTypeId)
	if err := routeOpeners(tx, RouteLoRaWAN, d.TenantId).Where("enabled AND id IN (?)", scope).Find(&sources).Error; err != nil {
		return err
	}
	for _, source := range sources {
		kind := IntegrationType(source.Type)
		if !kind.Valid() || source.AliasScheme() == "" {
			if err := r.refuse("unknown integration", "Repair the integration identity or remove this device type from its scope"); err != nil {
				return err
			}
		}
		for _, alias := range aliases {
			if source.AliasScheme() == alias.Scheme {
				if err := r.refuse("HTTP webhook integration", "Remove the matching alias or exclude this device type from the webhook"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
