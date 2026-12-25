// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/devicealias"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
	// An adapter finds a device by its external ID. Nothing here shows that for a device a person
	// created, only for one the adapter registered itself.
	for _, adapter := range []struct{ route, prefix string }{{RouteLwM2M, core.LwM2MTokenPrefix}, {RouteSparkplug, core.SparkplugTokenPrefix}} {
		if d.ExternalId.Valid && d.Token == core.DeriveDeviceToken(d.ExternalId.String, adapter.prefix) {
			if err := r.refuse(adapter.route, "Remove the device from the adapter, then clear its external ID"); err != nil {
				return err
			}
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
	configurationClosed, mqtt5Closed, err := api.Replacement.ClosedRoutes(tx, d.TenantId, r.strict)
	if err != nil {
		return fmt.Errorf("%w: the closed routes cannot be read now. Try again: %w", unitswap.ErrBlocked, err)
	}
	if latest != nil && !configurationClosed {
		if err := r.refuse(RouteDesiredConfiguration, "Close and settle desired configuration delivery before resuming"); err != nil {
			return err
		}
	}
	if !mqtt5Closed {
		return r.refuse(RouteMQTT5, "Close and settle the tenant's MQTT 5 route")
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
