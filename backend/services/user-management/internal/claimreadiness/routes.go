// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"maps"
	"slices"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

// The capability probe says what code a writer runs. Only a full read
// from the corresponding owner can establish a tenant exclusion.
var excludedRoutes = []struct{ route, owner, area, setting string }{
	{"MARK_COMMAND_SENT", cj.CommandDelivery, cj.CommandDelivery, "command:claim (markCommandSent)"},
	{"CONFIRM_COMMAND_DISPATCH", cj.CommandDelivery, cj.CommandDelivery, "command:claim (confirmCommandDispatch)"},
	{"HTTP_PULL", cj.DeviceManagement, cj.CommandDelivery, "device type commandChannel HTTP_PULL and pullCommands claims"},
	{"LORAWAN", cj.DeviceManagement, cj.CommandDelivery, "LoRaWAN integration downlink connector"},
	{"LWM2M", cj.DeviceManagement, cj.CommandDelivery, "LwM2M security.identities tenant binding"},
	{"SPARKPLUG", cj.DeviceManagement, cj.CommandDelivery, "Sparkplug source commands for the tenant"},
	{"OTA", cj.DeviceManagement, "update-management", "update assignments and outstanding download grants"},
	{"MQTT5", cj.DeviceManagement, "event-sources", "MQTT 5 device sessions and queued downlinks"},
	{"DESIRED_CONFIGURATION", cj.DeviceManagement, cj.DeviceManagement, "profile configuration and stored desired revisions"},
}

func (c Census) RouteBlockers(tenant string) []cj.ReadinessBlocker {
	var out []cj.ReadinessBlocker
	for _, r := range excludedRoutes {
		e := c.Evidence[r.owner]
		subject := r.setting
		matches := 0
		clear := false
		if tenant != "" && e.Tenant == tenant {
			for _, v := range e.Routes {
				if v.Route != r.route {
					continue
				}
				matches++
				clear = v.Excluded && v.Subject == ""
				if v.Subject != "" {
					subject = v.Subject
				}
			}
		}
		if matches != 1 || !clear {
			out = append(out, cj.ReadinessBlocker{Area: r.area, Code: r.route + "_EXCLUSION_UNPROVEN", Subject: subject})
		}
	}
	return append(out, c.unrecognizedRoutes()...)
}

// An owner can report a route this build does not know, or one that is another owner's to judge.
// Whatever it says about that route, nothing here has judged it, so it blocks.
func (c Census) unrecognizedRoutes() []cj.ReadinessBlocker {
	var out []cj.ReadinessBlocker
	for _, owner := range slices.Sorted(maps.Keys(c.Evidence)) {
		for _, v := range c.Evidence[owner].Routes {
			known := false
			for _, r := range excludedRoutes {
				known = known || (r.owner == owner && r.route == v.Route)
			}
			if !known {
				out = append(out, cj.ReadinessBlocker{Area: owner, Code: "ROUTE_UNRECOGNIZED", Subject: v.Route})
			}
		}
	}
	return out
}

func (c Census) ReadinessBlockers(tenant string) []cj.ReadinessBlocker {
	return append(slices.Clone(c.Blockers), c.RouteBlockers(tenant)...)
}
