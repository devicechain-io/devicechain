// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import "sort"

// The service-token authority ceiling: for each calling service, the authorities it may ask
// user-management to put in a service token.
//
// The callers are a small set fixed by the deployment. A new caller is a code change
// (a new svcclient.New call), so the table changes in the same review. The shared-secret
// mint endpoint counts these verdicts in both modes and refuses non-within verdicts in
// enforce mode.

// ServiceCeilingVerdict is the outcome of judging one mint request against the ceiling. The set
// is closed because the verdict is a metric label.
type ServiceCeilingVerdict string

const (
	// CeilingWithin: the caller is in the table and every requested authority is in its ceiling.
	CeilingWithin ServiceCeilingVerdict = "within_ceiling"
	// CeilingOver: the caller is in the table and asked for at least one authority outside its
	// ceiling (and did not ask for the wildcard).
	CeilingOver ServiceCeilingVerdict = "over_ceiling"
	// CeilingWildcard: the request names the super-authority. It outranks the other refusal
	// verdicts because no caller's ceiling may ever contain it.
	CeilingWildcard ServiceCeilingVerdict = "wildcard"
	// CeilingUnknownCaller: the claimed subject is not in the table.
	CeilingUnknownCaller ServiceCeilingVerdict = "unknown_caller"
)

// ServiceCeilingVerdicts lists every verdict, for pre-creating metric series.
var ServiceCeilingVerdicts = []ServiceCeilingVerdict{CeilingWithin, CeilingOver, CeilingWildcard, CeilingUnknownCaller}

// UnknownCallerLabel is the metric label for a subject that is not in the table. The subject is
// chosen by the sender, so it is never a label itself.
const UnknownCallerLabel = "other"

// serviceCallers is derived from, and checked against, every service-token mint site,
// including the dead-letter producer's lazy tenant-lifecycle gate. The repository AST
// guard in core/test requires exact agreement in both directions. It is unexported so
// no code can widen a ceiling at run time; read it through ServiceCallerNames,
// ServiceCeiling and CheckServiceCeiling.
//
// "fleet-manager" (FleetManagerCaller) is staged one release ahead of its first mint site, so
// a user-management one release older than the fleet manager that mints it already admits
// the grant. That mint site is not the shared-secret endpoint, which refuses this subject and
// its authority outright: every peer service holds that secret.
//
// "dispatch-reconciler" (DispatchReconcilerCaller) has no mint site yet. Like the fleet
// manager it is a bound service caller, and the shared-secret endpoint refuses its subject and
// its authority outright.
//
// "event-management" holds UsageRead one release ahead of its first mint site, for the same
// reason: the daily usage report will pull registered-device and accepted-command totals from
// device-management and command-delivery under it, and a user-management one release older
// than that event-management must already admit the grant, or every pull minted against it
// during the roll is refused and both figures stay unavailable.
//
// "board-report" (BoardReportCaller) has no mint site yet either, and is a bound service caller
// for the same reason: its authority reads as a report's owner.
var serviceCallers = map[string][]Authority{
	"ai-inference":            {TenantRead},
	"automation":              {DeviceRead, TenantRead},
	"board-report":            {ReportToken},
	"command-delivery":        {DeviceRead, TenantRead, StateRead, LocationInstalledRead},
	"dashboard-management":    {DeviceRead, TenantRead, MemberVerify, ShareLinkRead},
	"device-management":       {DeviceRead, TenantRead},
	"device-state":            {DeviceRead, TenantRead},
	"dispatch-reconciler":     {CommandReconcile},
	"event-management":        {DeviceRead, TenantRead, UsageRead},
	"event-processing":        {CommandWrite, TenantRead, DeviceRead, AIInfer},
	"event-sources":           {DeviceRead, TenantRead, StateRead, CommandWake, CommandClaim},
	"fleet-commands":          {CommandFleetHandoff},
	"fleet-manager":           {IdentitySessionStanding},
	"fleet-ota":               {OTAEligibilityRead, OTAFleetHandoff},
	"lwm2m-ingest":            {DeviceRead, DeviceWrite, StateRead, TenantRead, CommandRead, CommandClaim, CommandPark},
	"notification-management": {TenantRead, AlarmRead},
	"outbound-connectors":     {TenantRead, CommandClaim, DeviceRead},
	"sparkplug-ingest":        {TenantRead, DeviceRead, DeviceWrite, StateRead, CommandRead, CommandClaim, CommandPark},
	"update-management":       {DeviceRead, TenantRead},
	"user-management":         {TenantRead},
}

// ServiceCallerNames returns the callers in the table, sorted.
func ServiceCallerNames() []string {
	out := make([]string, 0, len(serviceCallers))
	for name := range serviceCallers {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ServiceCeiling returns a copy of one caller's ceiling and whether the caller is in the table.
func ServiceCeiling(caller string) ([]Authority, bool) {
	c, ok := serviceCallers[caller]
	if !ok {
		return nil, false
	}
	return append([]Authority(nil), c...), true
}

// ServiceCeilingResult is the judgement of one mint request.
type ServiceCeilingResult struct {
	// Caller is the table name when the subject is in the table, else UnknownCallerLabel. Safe as
	// a metric label.
	Caller  string
	Verdict ServiceCeilingVerdict
	// Offending lists the requested authorities that are outside the ceiling (the wildcard
	// included), in request order, de-duplicated. Empty when the verdict is CeilingWithin. For
	// an unknown caller it is every requested authority.
	Offending []string
}

// CheckServiceCeiling judges a mint request. The mint handler uses the result to record
// the check and decide whether to sign.
//
// Order matters and is fixed: the wildcard outranks everything, then an unknown caller, then an
// over-ceiling request. A request that is both unknown and a wildcard is a wildcard.
func CheckServiceCeiling(subject string, authorities []string) ServiceCeilingResult {
	ceiling, known := serviceCallers[subject]
	res := ServiceCeilingResult{Caller: UnknownCallerLabel}
	if known {
		res.Caller = subject
	}
	allowed := make(map[Authority]struct{}, len(ceiling))
	for _, a := range ceiling {
		allowed[a] = struct{}{}
	}
	seen := make(map[string]struct{}, len(authorities))
	wildcard := false
	for _, a := range authorities {
		if Authority(a) == AuthorityAll {
			wildcard = true
		}
		if _, ok := allowed[Authority(a)]; ok {
			continue
		}
		if _, dup := seen[a]; dup {
			continue
		}
		seen[a] = struct{}{}
		res.Offending = append(res.Offending, a)
	}
	switch {
	case wildcard:
		res.Verdict = CeilingWildcard
	case !known:
		res.Verdict = CeilingUnknownCaller
	case len(res.Offending) > 0:
		res.Verdict = CeilingOver
	default:
		res.Verdict = CeilingWithin
	}
	return res
}
