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
	{"LORAWAN", cj.CommandDelivery, cj.CommandDelivery, "LoRaWAN integration downlink connector"},
	{"LWM2M", cj.CommandDelivery, cj.CommandDelivery, "LwM2M security.identities tenant binding"},
	{"SPARKPLUG", cj.CommandDelivery, cj.CommandDelivery, "Sparkplug source commands for the tenant"},
	{"OTA", cj.DeviceManagement, "update-management", "update assignments and outstanding download grants"},
	{"MQTT5", cj.DeviceManagement, "event-sources", "MQTT 5 device sessions and queued downlinks"},
	{"DESIRED_CONFIGURATION", cj.DeviceManagement, cj.DeviceManagement, "profile configuration and stored desired revisions"},
}

// Device-management still supplies the operator's inventory counts. Only
// command-delivery can attest an adapter exclusion. Never accept a positive
// assertion or an empty report from the former owner as a diagnostic.
func adapterDiagnostic(owner string, v cj.RouteEvidence) bool {
	return owner == cj.DeviceManagement && !v.Excluded && v.Subject != "" &&
		(v.Route == "LORAWAN" || v.Route == "LWM2M" || v.Route == "SPARKPLUG")
}

func (c Census) RouteBlockers(tenant string) []cj.ReadinessBlocker {
	var out []cj.ReadinessBlocker
	for _, r := range excludedRoutes {
		e := c.Evidence[r.owner]
		subject := r.setting
		if dm := c.Evidence[cj.DeviceManagement]; tenant != "" && dm.Tenant == tenant {
			for _, v := range dm.Routes {
				if v.Route == r.route && adapterDiagnostic(cj.DeviceManagement, v) {
					subject = v.Subject
				}
			}
		}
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
			known := adapterDiagnostic(owner, v)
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

// ReadinessBlockers adds what only an activation needs. A route owner's exclusion of MQTT 5 accounts
// for the database and the policy lease, not for a listener's sockets, queued packets and cached
// answers, so a tenant whose listeners have not all drained it keeps the MQTT 5 blocker. That is
// not a loss to detect once a decision is committed, so RouteBlockers leaves it out.
func (c Census) ReadinessBlockers(tenant string) []cj.ReadinessBlocker {
	out := append(slices.Clone(c.Blockers), c.RouteBlockers(tenant)...)
	const code = "MQTT5_EXCLUSION_UNPROVEN"
	if c.mqtt5Drained(tenant) || slices.ContainsFunc(out, func(b cj.ReadinessBlocker) bool { return b.Code == code }) {
		return out
	}
	for _, r := range excludedRoutes {
		if r.route == "MQTT5" {
			out = append(out, cj.ReadinessBlocker{Area: r.area, Code: code, Subject: r.setting})
		}
	}
	return out
}
