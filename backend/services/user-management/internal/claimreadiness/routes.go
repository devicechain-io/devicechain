// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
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
	{"OTA", cj.UpdateManagement, "update-management", "update assignments and outstanding download grants"},
	{"MQTT5", cj.DeviceManagement, "event-sources", "MQTT 5 device sessions and queued downlinks"},
	{"DESIRED_CONFIGURATION", cj.DeviceManagement, cj.DeviceManagement, "profile configuration and stored desired revisions"},
}

// Device-management still supplies the operator's inventory counts. Only
// command-delivery can attest an adapter exclusion, and only update-management
// the firmware one. Never accept a positive
// assertion or an empty report from the former owner as a diagnostic.
func adapterDiagnostic(owner string, v cj.RouteEvidence) bool {
	if owner == cj.CommandDelivery && v.Route == "HTTP_PULL" {
		// Its claim fence, reported in words. Only the manifest parts can clear it.
		return !v.Excluded
	}
	return owner == cj.DeviceManagement && !v.Excluded && v.Subject != "" &&
		(v.Route == "LORAWAN" || v.Route == "LWM2M" || v.Route == "SPARKPLUG" || v.Route == "OTA")
}

func (c Census) RouteBlockers(tenant string) []cj.ReadinessBlocker {
	var out []cj.ReadinessBlocker
	for _, r := range excludedRoutes {
		e := c.Evidence[r.owner]
		// Where other owners answered, silence from the optional area is not a lost
		// exclusion: a recovery census never asks it. An activation still needs its
		// manifest part, which ReadinessBlockers names.
		if _, answered := c.Evidence[r.owner]; r.owner == cj.UpdateManagement && !answered && len(c.Evidence) != 0 {
			continue
		}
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
		if matches == 1 && clear && r.route == "HTTP_PULL" {
			// Two owners close this route. Command-delivery never excludes it as a
			// whole, so its parts of the manifest are its answer.
			for _, need := range cj.RouteRequirements() {
				if !clear || need.Route != r.route || need.Owner != cj.CommandDelivery {
					continue
				}
				// Only the store's answer counts here. A pod that is still starting
				// leaves the roster without a digest, and that opens no route.
				part, _ := c.routeComponent(tenant, need)
				part.QualifiedRosterDigest = part.Digest
				if !part.Valid() {
					clear, subject = false, need.Part+" evidence from "+need.Owner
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

// LostPart names a part of the pinned manifest that device-management or
// command-delivery proved and no longer reports as it was. The route can still
// read excluded: it may have opened and closed again. An owner that has not
// finished the activation refuses its next step over the same difference, so
// admission says whether it still has one. A pin that cannot be read is an error.
func (c Census) LostPart(tenant string, admission bool) (string, error) {
	m, err := cj.DecodeRouteManifest(c.Routes.Manifest)
	if err != nil || c.RoutePin == nil || m.RoutePin != *c.RoutePin || m.TenantId != tenant {
		return "", cj.ErrOwnerProof
	}
	for _, owner := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		e := c.Evidence[owner]
		if e.Tenant != tenant {
			return owner, nil
		}
		if lost := m.Lost(owner, e.RouteComponents, admission); lost != nil {
			return lost.Route + " " + lost.Part, nil
		}
	}
	return "", nil
}

// ReadinessBlockers adds what only an activation needs: every part of the route manifest, proven
// for this tenant. An owner's exclusion of MQTT 5, for one, accounts for the database and the
// policy lease, not for a listener's sockets, queued packets and cached answers. Without the
// complete manifest no owner can be asked for a receipt, so an activation must not open. Losing a
// part is not a loss to detect once a decision is committed, so RouteBlockers leaves it out, except
// command-delivery's half of HTTP_PULL, which it reports in no other way.
func (c Census) ReadinessBlockers(tenant string) []cj.ReadinessBlocker {
	out := append(slices.Clone(c.Blockers), c.RouteBlockers(tenant)...)
	_, missing := c.routeComponents(tenant)
	for _, b := range missing {
		if !slices.ContainsFunc(out, func(o cj.ReadinessBlocker) bool { return o.Code == b.Code }) {
			out = append(out, b)
		}
	}
	return out
}

// routeComponents assembles the manifest's parts from this census, or names each one missing.
func (c Census) routeComponents(tenant string) (parts []cj.RouteComponent, missing []cj.ReadinessBlocker) {
	for _, need := range cj.RouteRequirements() {
		part, ok := c.routeComponent(tenant, need)
		if !ok {
			subject := need.Part + " evidence from " + need.Owner
			if need.Owner == mqtt5Owner && c.mqtt5Refused != "" {
				subject += ": " + c.mqtt5Refused
			}
			missing = append(missing, cj.ReadinessBlocker{Area: need.Owner, Code: need.Route + "_EXCLUSION_UNPROVEN", Subject: subject})
		}
		parts = append(parts, part)
	}
	// Parts that contradict each other fit no manifest under any pin, so the
	// activation must not open either.
	probe := cj.RouteManifest{Version: 1, RoutePin: cj.RoutePin{Instance: "-", TenantId: "-", Incarnation: 1}, Components: parts}
	if _, err := probe.Encode(); len(missing) == 0 && err != nil {
		missing = append(missing, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "READINESS_EVIDENCE_UNAVAILABLE", Subject: "route evidence disagrees"})
	}
	return parts, missing
}

// reportedPart is the one report of a part by its owner for this tenant. Two reports are none.
func (c Census) reportedPart(tenant, owner, route, part string) (cj.RouteComponentEvidence, bool) {
	var found []cj.RouteComponentEvidence
	if e := c.Evidence[owner]; tenant != "" && e.Tenant == tenant {
		for _, v := range e.RouteComponents {
			if v.Route == route && v.Part == part {
				found = append(found, v)
			}
		}
	}
	if len(found) != 1 {
		return cj.RouteComponentEvidence{}, false
	}
	return found[0], true
}

func (c Census) routeComponent(tenant string, need cj.RouteRequirement) (cj.RouteComponent, bool) {
	out := cj.RouteComponent{RouteRequirement: need}
	if need.Owner == mqtt5Owner {
		// The listeners answered for one closure. It must be the one that still stands.
		lease, ok := c.reportedPart(tenant, cj.DeviceManagement, need.Route, "LEASE_CLOSED")
		closure := c.mqtt5.closure
		if !ok || !c.mqtt5Drained(tenant) || lease.Generation != closure.Generation || !bytes.Equal(lease.Digest, closure.Digest[:]) {
			return out, false
		}
		out.Generation, out.Digest = closure.Generation, lease.Digest
		out.AdmissionGeneration, out.QualifiedRosterDigest = c.mqtt5.admission, c.mqtt5.roster
	} else {
		v, ok := c.reportedPart(tenant, need.Owner, need.Route, need.Part)
		if !ok || need.Owner == cj.UpdateManagement && c.IssuerFloor == nil {
			return out, false
		}
		out.Generation, out.Digest, out.AdmissionGeneration = v.Generation, v.Digest, v.AdmissionGeneration
		out.QualifiedRosterDigest = c.rosterHash(need.Owner)
	}
	return out, out.Valid()
}

const mqtt5Owner = "event-sources"
