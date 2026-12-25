// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// RoutesLeftClosed counts, per route, the routes a request for enforcement
// closed whose tenant does not enforce: an activation that is still under way,
// or a closure nobody withdrew. records are closure record models with
// tenant_id, route, state and reason. It answers nothing when it cannot read.
func RoutesLeftClosed(db *gorm.DB, records ...any) []core.GaugeSample {
	ctx, cancel := context.WithTimeout(core.WithSystemContext(context.Background()), 2*time.Second)
	defer cancel()
	db = db.Session(&gorm.Session{NewDB: true, Context: ctx})
	counts := map[string]int64{}
	for _, record := range records {
		var rows []struct {
			Route string
			N     int64
		}
		enforcing := db.Model(&Policy{}).Select("tenant_id").Where("effective = ?", control.ModeEnforce)
		if err := db.Model(record).Select("route, count(*) AS n").
			Where("state <> ? AND reason LIKE ? AND tenant_id NOT IN (?)", "OPEN", RouteRequestReason+"%", enforcing).
			Group("route").Scan(&rows).Error; err != nil {
			return nil
		}
		for _, r := range rows {
			counts[r.Route] += r.N
		}
	}
	var out []core.GaugeSample
	for _, route := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, core.GaugeSample{Labels: []string{route}, Value: float64(counts[route])})
	}
	return out
}
