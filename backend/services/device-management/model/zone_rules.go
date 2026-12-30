// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/devicechain-io/dc-microservice/ruleaction"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/ast"
	"github.com/google/cel-go/ext"
	"gorm.io/gorm"
)

var errZoneAction = errors.New("prisms and corridors are alarm-only. Use only raiseAlarm or change the fence reference")

var zoneParser = sync.OnceValues(func() (*cel.Env, error) { return cel.NewEnv(ext.Bindings()) })

// Match the engine's when.cel and crossing gate. Parse CEL so escapes, comments,
// negation and nested calls cannot hide a token. A computed argument can name
// any fence, including one created after publication.
func referencedFences(rules []PublishedDetectionRule, includeAlarms bool) (map[string]bool, error) {
	refs := make(map[string]bool)
	for _, rule := range rules {
		raw := []byte(rule.Definition)
		var def struct {
			Gate string
			When struct{ CEL string }
		}
		if err := json.Unmarshal(raw, &def); err != nil {
			return nil, err
		}
		if def.Gate == "" && !strings.Contains(def.When.CEL, "inFence") {
			continue
		}
		kinds, err := ruleaction.Kinds(raw)
		if !includeAlarms && err == nil && !kinds.Unknown && len(kinds.Types) == 1 && kinds.Types["raiseAlarm"] {
			continue
		}
		if def.Gate != "" {
			refs[def.Gate] = true
		}
		if def.When.CEL == "" {
			continue
		}
		env, err := zoneParser()
		if err != nil {
			return nil, err
		}
		tree, issues := env.Parse(def.When.CEL)
		if issues.Err() != nil {
			return nil, issues.Err()
		}
		for _, call := range ast.MatchDescendants(ast.NavigateAST(tree.NativeRep()), func(e ast.NavigableExpr) bool {
			return e.Kind() == ast.CallKind && e.AsCall().FunctionName() == "inFence"
		}) {
			args := call.AsCall().Args()
			if len(args) == 1 && args[0].Kind() == ast.LiteralKind {
				if token, ok := args[0].AsLiteral().Value().(string); ok {
					if token != "*" {
						refs[token] = true
					}
					continue
				}
			}
			refs["*"] = true // outside the token grammar
		}
	}
	return refs, nil
}

// Publish and rollback hold active_rules even when zone writes are off.
func checkZonePublication(tx *gorm.DB, rules []PublishedDetectionRule) error {
	refs, err := referencedFences(rules, false)
	if err != nil || len(refs) == 0 {
		return err
	}
	var fences []GeoFence
	if err := tx.Select("token", "geometry").Find(&fences).Error; err != nil {
		return err
	}
	for i := range fences {
		if (refs["*"] || refs[fences[i].Token]) && zoneKind(fences[i].Kind()) {
			return errZoneAction
		}
	}
	return nil
}

// The same tenant lock excludes both activation paths even for a missing token.
// Examine the active snapshots, never the editable drafts or superseded rules.
func checkZoneToken(tx *gorm.DB, tenant, token string, retiring bool) error {
	if err := lockTenantCreates(tx, tenant, "active_rules"); err != nil {
		return err
	}
	version := tx.Model(&DeviceProfileVersion{}).Select("snapshot").
		Where("device_profile_id = device_profiles.id AND version = device_profiles.active_version")
	// Paged by hand: FindInBatches takes its cursor from the model's primary key field, which
	// this projection does not have.
	for last := uint(0); ; {
		var rows []struct {
			ID       uint
			Snapshot []byte
		}
		if err := tx.Model(&DeviceProfile{}).Select("id, (?) AS snapshot", version).
			Where("active_version IS NOT NULL AND id > ?", last).Order("id").Limit(16).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			if len(row.Snapshot) == 0 {
				return errors.New("missing active rule snapshot")
			}
			rules, err := enabledSnapshotRulesStrict(row.Snapshot)
			if err != nil {
				return err
			}
			refs, err := referencedFences(rules, retiring)
			if err != nil {
				return err
			}
			if refs["*"] || refs[token] {
				if retiring {
					return ErrEntityInUse
				}
				return errZoneAction
			}
			last = row.ID
		}
	}
}
