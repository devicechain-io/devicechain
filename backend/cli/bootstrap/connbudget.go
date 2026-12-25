// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
)

// relationalAreas are the functional areas whose services open a pool on the shared
// relational store. Every other area uses the instance's event store or no database.
//
// Held against the services' own source by TestTheRelationalAreasAreTheServicesThatOpenTheRelationalStore,
// so an area that starts or stops using the store cannot leave its instance's budget
// wrong without failing the build.
var relationalAreas = map[functionalarea.FunctionalArea]bool{
	functionalarea.UserManagement:   true,
	functionalarea.DeviceManagement: true,
	functionalarea.DeviceState:      true,
	functionalarea.DashboardMgmt:    true,
	functionalarea.CommandDelivery:  true,
	functionalarea.NotificationMgmt: true,
	functionalarea.EventProcessing:  true,
	functionalarea.OutboundConn:     true,
	functionalarea.AiInference:      true,
	functionalarea.UpdateMgmt:       true,
	functionalarea.Automation:       true,
}

const (
	// servicePoolSize mirrors defaultMaxOpenConnections in backend/core/rdb, which no
	// service overrides; held to it by the same test.
	servicePoolSize = 20
	// receiptPoolSize mirrors PoolConnections in backend/core/usagereceipt.
	receiptPoolSize = 1
	// journalPoolSize is the control journal's two pools of one connection each
	// (backend/core/controljournal), in every service that opens the journal's stores.
	journalPoolSize = 2
	// evidencePoolSize mirrors commandEvidenceSlots in device-management's model package.
	evidencePoolSize = 2
	// rolloutSurge sizes the limit for a rollout rather than the steady state: with
	// maxSurge 1 a new pod holds a full pool before the old one lets go of its own.
	rolloutSurge = 2
)

// instanceAreas is the set of functional areas an instance runs: the explicit set when
// --enable-area expanded one, otherwise the profile's. The one reading of it for the
// sizing that depends on it (instanceConnectionLimit, persistenceFor).
func instanceAreas(st *State) ([]functionalarea.FunctionalArea, error) {
	areas := make([]functionalarea.FunctionalArea, 0, len(st.EnabledAreas))
	for _, a := range st.EnabledAreas {
		areas = append(areas, functionalarea.FunctionalArea(a))
	}
	if len(areas) > 0 {
		return areas, nil
	}
	return functionalarea.ResolveEnabled(st.Profile, nil)
}

// instanceConnectionLimit is how many connections an instance's login may hold on the
// shared relational store: every pod of every relational area it runs, at full pools,
// mid-rollout.
//
// 🔴 THE OPERATOR'S OVERLAY IS PART OF THE SIZING, NOT A FOOTNOTE TO IT. An overlay may raise
// an area's replicas (its own, or the top-level count every area without one inherits) and
// its pool (config.rdbConfiguration.maxOpenConnections). Sized from dcctl's topology alone,
// the login's CONNECTION LIMIT would then be below what the pods open: the store keeps
// reporting healthy, pools open lazily, and the failure is "too many connections for role"
// under load, long after the run that caused it went green. Read from the overlay, a raise
// goes through the same admission as everything else, so the store's budget refuses it
// before anything is written.
func instanceConnectionLimit(st *State) (int, error) {
	need, err := instanceConnectionNeed(st)
	if err != nil {
		return 0, err
	}
	return need.Instance, nil
}

// connectionNeed is what an instance's logins need on the shared relational store: the
// instance's own login, area runtime logins, and the affinity bootstrap owner when enabled.
//
// 🔴 AN INSTANCE THAT RUNS NO AREA-BOUND RELATIONAL AREA HAS NO AREA LOGINS AND THE SAME
// Instance NUMBER IT HAD BEFORE AREA LOGINS EXISTED: no Job connections, no new role, no new
// Secret. An upgrade that adds nothing must not ask a store at its budget for more.
type connectionNeed struct {
	// Instance is the instance login's CONNECTION LIMIT.
	Instance int
	// Areas is each area-bound relational area's login limit, in the order the run lists
	// its areas.
	Areas []areaLimit
	// shares is every relational area's pods at a full pool mid-rollout, whichever login
	// holds them: what describeConnectionShares itemizes for a refusal.
	shares []areaLimit
}

// describeConnectionShares names each relational area the instance runs with the connections it
// accounts for, largest first, so a refusal says WHERE the need comes from. An upgrade can need more
// than the release before it only because an area joined the instance or a share grew, and the
// operator reading the refusal has to be able to see which. An area-bound area's share is held by a
// login of its own, and says so.
func describeConnectionShares(st *State) string {
	need, err := instanceConnectionNeed(st)
	if err != nil || len(need.shares) == 0 {
		return ""
	}
	shares := slices.Clone(need.shares)
	sort.SliceStable(shares, func(i, j int) bool {
		if shares[i].Limit != shares[j].Limit {
			return shares[i].Limit > shares[j].Limit
		}
		return shares[i].Area < shares[j].Area
	})
	parts := make([]string, len(shares))
	for i, s := range shares {
		parts[i] = fmt.Sprintf("%s %d", s.Area, s.Limit)
		if hasAreaLogin(st, s.Area) {
			parts[i] += " (its own login)"
		}
	}
	return ". The need is the relational areas this instance runs, each at a full pool mid-rollout: " + strings.Join(parts, ", ")
}

// areaLimit is one area login's CONNECTION LIMIT.
type areaLimit struct {
	Area  string
	Limit int
}

// total is everything the instance holds on the store: what admission counts.
func (n connectionNeed) total() int {
	t := n.Instance
	for _, a := range n.Areas {
		t += a.Limit
	}
	return t
}

// migrateJobConnections is what an area's migration Job holds while it runs: one session
// for the advisory lock and the migrations, and one for the pool's second connection. The
// Job runs only when its area is enabled, so only an enabled area adds it.
const migrateJobConnections = 2

const (
	deviceStateArea      = string(functionalarea.DeviceState)
	deviceStateOwnerArea = deviceStateArea + "-owner"
)

// deviceAffinityOn reads the device-state configuration as Helm renders it. JSON
// matches fields case-insensitively, merges duplicate projection objects and
// processes their fields in key order.
func deviceAffinityOn(st *State) bool {
	cfg := asMap(valueAt2(st.ValuesOverlay, "functionalAreas", deviceStateArea, "config"))
	var mode string
	for _, key := range slices.Sorted(maps.Keys(cfg)) {
		if !strings.EqualFold(key, "projection") {
			continue
		}
		projection := asMap(cfg[key])
		for _, field := range slices.Sorted(maps.Keys(projection)) {
			if strings.EqualFold(field, "deviceAffinity") {
				mode, _ = projection[field].(string)
			}
		}
	}
	return mode == "on"
}

// instanceConnectionNeed sizes every login of the instance: see instanceConnectionLimit for
// how one area's share is counted.
func instanceConnectionNeed(st *State) (connectionNeed, error) {
	areas, err := instanceAreas(st)
	if err != nil {
		return connectionNeed{}, err
	}
	// The size preset's replica counts are part of the sizing, under the overlay (size.go
	// precedence): a perf size runs more device-management pods than the chart default.
	effective := st.ValuesOverlay
	if preset := sizeFor(st).helmValues(); len(preset) > 0 {
		effective = preset
		mergeOverlay(effective, st.ValuesOverlay)
	}
	var chartDefaults map[string]interface{}
	if len(effective) > 0 {
		ch, err := loadEmbeddedChart()
		if err != nil {
			return connectionNeed{}, fmt.Errorf("loading the chart to size the values overlay's connections: %w", err)
		}
		chartDefaults = ch.Values
	}
	need := connectionNeed{}
	for _, a := range areas {
		if !relationalAreas[a] {
			continue
		}
		replicas, pool := 1, servicePoolSize
		if len(effective) > 0 {
			replicas = overlayAreaReplicas(chartDefaults, effective, string(a))
			pool = overlayAreaPool(effective, string(a))
		}
		if st.pauseTarget.Replicas != nil {
			replicas = int(st.pauseTarget.Replicas[string(a)])
		}
		switch a {
		case functionalarea.OutboundConn, functionalarea.AiInference:
			// Each receipt pool uses the same login as the pod's live pool.
			pool += receiptPoolSize
		case functionalarea.DeviceManagement:
			// Pools beside the live one, never shared with it, on the same login.
			pool += journalPoolSize + evidencePoolSize
		case functionalarea.CommandDelivery:
			pool += journalPoolSize
		}
		n := replicas * pool * rolloutSurge
		need.shares = append(need.shares, areaLimit{Area: string(a), Limit: n})
		if key := config.SchemaOwnerLoginKey(string(a)); key != "" {
			need.Areas = append(need.Areas, areaLimit{Area: key, Limit: n})
			continue
		}
		if !hasAreaLogin(st, string(a)) {
			need.Instance += n
			continue
		}
		need.Areas = append(need.Areas, areaLimit{Area: string(a), Limit: n})
		if a == functionalarea.DeviceState {
			// Affinity's bootstrap Job signs in as the separate schema owner.
			need.Areas = append(need.Areas, areaLimit{Area: deviceStateOwnerArea, Limit: migrateJobConnections})
		} else {
			// The other migration Jobs sign in as the instance's login.
			need.Instance += migrateJobConnections
		}
	}
	return need, nil
}

// areaLoginWired names the area-bound relational areas whose pods sign in with a database login
// of their own and whose migrations run in an area migration Job, both rendered by the chart.
//
// 🔴 AREA-BOUND IS NOT THE SAME AS HAVING AN AREA LOGIN, and an area joins this set only in the change
// that makes both halves real at once: its serving pods load the login (config.ApplyAreaDatabaseLogin,
// refusing the instance's credential) and start verify-only, and the chart projects the login's
// Secret into them and renders the area's migration Job. Sized as an area login before then, its
// pool would be counted on a login nothing signs in as while its pods draw on an instance allowance
// that no longer counts them; wired but left out of here, the login its pods require is never
// provisioned. TestAnAreaLoginIsSizedOnlyWhenTheChartWiresIt holds this set to the chart, and
// TestTheAreasWithALoginAreTheServicesThatLoadOne to core's config.AreaDatabaseLoginAreas.
var areaLoginWired = map[string]bool{"automation": true}

// hasAreaLogin reports whether the area's pods sign in with their own database login.
// The caller checks whether the area is enabled. A variable so tests can stand in an area.
var hasAreaLogin = func(st *State, area string) bool {
	if area == deviceStateArea {
		return deviceAffinityOn(st)
	}
	return isAreaBound(area) && areaLoginWired[area]
}

// overlayAreaReplicas is the replica count the chart renders for area with the overlay over
// its defaults, mirroring deployment.yaml's `get $areaCfg "replicas" | default
// .Values.replicas`: the area's own count unless it is unset or zero, then the top-level one.
// Never below one: a pod count of zero still has to be admitted for the next rollout.
func overlayAreaReplicas(chartDefaults, overlay map[string]interface{}, area string) int {
	pick := func(path ...string) (int, bool) {
		if v, ok := valueAt(overlay, path...); ok {
			return asCount(v)
		}
		return asCount(valueAt2(chartDefaults, path...))
	}
	if r, ok := pick("functionalAreas", area, "replicas"); ok && r > 0 {
		return r
	}
	if r, ok := pick("replicas"); ok && r > 0 {
		return r
	}
	return 1
}

// overlayAreaPool is the pool an area's pods open on the relational store with the overlay's
// config.rdbConfiguration.maxOpenConnections, or the services' default when it sets none.
// The services bind their configuration as encoding/json does, case-insensitively, so every
// spelling is read and the largest wins.
func overlayAreaPool(overlay map[string]interface{}, area string) int {
	pool := 0
	cfg, _ := valueAt(overlay, "functionalAreas", area, "config")
	for k, v := range asMap(cfg) {
		if !strings.EqualFold(k, "rdbConfiguration") {
			continue
		}
		for k2, v2 := range asMap(v) {
			if strings.EqualFold(k2, "maxOpenConnections") {
				if n, ok := asCount(v2); ok && n > pool {
					pool = n
				}
			}
		}
	}
	if pool <= 0 {
		return servicePoolSize
	}
	return pool
}

// overlayBudgetHint is appended to a budget refusal when the operator's overlay is part of
// the need, so the refusal names the lever the operator just pulled.
func overlayBudgetHint(st *State) string {
	if len(st.ValuesOverlay) == 0 {
		return ""
	}
	return ". The values overlay's replica counts and connection pools (config.rdbConfiguration." +
		"maxOpenConnections) are part of that need: lower them in the overlay, or remove it with --reset-values"
}

func asMap(v interface{}) map[string]interface{} {
	m, _ := v.(map[string]interface{})
	return m
}

// valueAt walks a values tree; ok reports the key was PRESENT (a null is present).
func valueAt(m map[string]interface{}, path ...string) (interface{}, bool) {
	var cur interface{} = m
	for _, seg := range path {
		mm, isMap := cur.(map[string]interface{})
		if !isMap {
			return nil, false
		}
		if cur, isMap = mm[seg]; !isMap {
			return nil, false
		}
	}
	return cur, true
}

func valueAt2(m map[string]interface{}, path ...string) interface{} {
	v, _ := valueAt(m, path...)
	return v
}

// asCount reads a whole number out of a decoded values document (YAML and JSON both decode
// numbers as float64).
func asCount(v interface{}) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}
