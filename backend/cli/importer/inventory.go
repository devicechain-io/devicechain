// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
)

type object = map[string]any

func obj(v any) object {
	o, _ := v.(object)
	return o
}

type manifest struct {
	Source, Tenant string
	Options        []string
	Expected       map[string]*int
	Mapping        map[string]string
}

var options = []string{"attributes", "relations", "credentials", "calculatedFields"}

// Most records carry no tenant. Require an independent declaration and
// cross-check the tenant references that are present.
func Assess(dir string, input io.Reader) (Report, error) {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m manifest
	var keys map[string]json.RawMessage
	if err != nil || len(raw) > limit || !utf8.Valid(raw) || !scan(dec, nil, 8) ||
		json.Unmarshal(raw, &keys) != nil || len(keys) != 5 || json.Unmarshal(raw, &m) != nil ||
		core.ValidateToken(m.Source) != nil || core.ValidateToken(m.Tenant) != nil ||
		m.Options == nil || len(m.Expected) == 0 || m.Mapping == nil {
		return Report{}, errors.New("invalid or incomplete inventory manifest")
	}
	for kind, n := range m.Expected {
		if !slices.Contains(kinds, kind) || n == nil || *n < 0 {
			return Report{}, errors.New("invalid expected kind or count")
		}
	}
	for id, target := range m.Mapping {
		if uuid.Validate(id) != nil || core.ValidateToken(target) != nil {
			return Report{}, errors.New("invalid profile mapping")
		}
	}
	for _, option := range m.Options {
		if !slices.Contains(options, option) {
			return Report{}, errors.New("invalid export option")
		}
	}
	items, err := Read(dir)
	if err != nil {
		return Report{}, err
	}
	return m.inventory(items)
}

func (m manifest) inventory(items []Item) (Report, error) {
	r := Report{Read: len(items), Totals: map[string]int{}}
	actual := map[string]int{}
	profiles := map[string]bool{}
	for _, item := range items {
		actual[item.Kind]++
		if item.Kind == "DEVICE_PROFILE" {
			profiles[item.ID] = true
		}
	}
	for _, item := range items {
		doc, entity := item.Doc, obj(item.Doc["entity"])
		counts := map[string]int{}
		checkTenant := func(o object) {
			if v := o["tenantId"]; v != nil && obj(v)["id"] != m.Tenant {
				counts["tenant conflict"]++
			}
		}
		checkTenant(doc)
		checkTenant(entity)
		unknownFields := func(o object, known string) {
			fields := strings.Fields(known)
			for key := range o {
				if !slices.Contains(fields, key) {
					counts["unknown field"]++
				}
			}
		}
		unknownFields(doc, "entityType entity tenantId attributes relations credentials calculatedFields metaData")
		unknownFields(entity, "id tenantId externalId name label type description additionalInfo customerId deviceProfileId assetProfileId deviceData profileData configuration title transportType provisionType")
		for _, option := range options {
			enabled := slices.Contains(m.Options, option)
			if !enabled && doc[option] != nil {
				counts["undeclared section"]++
			} else if enabled && item.Kind == "DEVICE" && doc[option] == nil {
				counts["missing section"]++
			}
		}
		list := func(v any) []any {
			rows, ok := v.([]any)
			if v != nil && !ok {
				counts["invalid section"]++
			}
			return rows
		}
		section := func(v any) object {
			if v != nil && obj(v) == nil {
				counts["invalid section"]++
			}
			return obj(v)
		}
		for scope, values := range section(doc["attributes"]) {
			switch scope {
			case "SERVER_SCOPE", "SHARED_SCOPE":
				counts[scope] += len(list(values))
			default:
				counts["unknown field"]++
			}
		}
		for _, rel := range list(doc["relations"]) {
			unknownFields(section(rel), "from to typeGroup type additionalInfo version")
			counts["relation copy"]++
		}
		for _, field := range list(doc["calculatedFields"]) {
			calc := section(field)
			checkTenant(calc)
			unknownFields(calc, "type tenantId name configuration configurationVersion debugSettings additionalInfo")
			switch calc["type"] {
			case "ALARM":
				counts["calculated alarm"]++
			case "SIMPLE", "SCRIPT":
				counts["calculation"]++
			default:
				counts["unknown calculation"]++
			}
		}
		if c := doc["credentials"]; c != nil {
			credentials := section(c)
			unknownFields(credentials, "credentialsType credentialsId credentialsValue")
			switch credentials["credentialsType"] {
			case "ACCESS_TOKEN":
				counts["access token"]++
			case "MQTT_BASIC":
				counts["basic credentials"]++
			default:
				counts["other credentials"]++
			}
		}
		profile := section(entity["profileData"])
		unknownFields(profile, "alarms configuration provisionConfiguration transportConfiguration")
		counts["legacy alarm"] += len(list(profile["alarms"]))
		meta := section(doc["metaData"])
		unknownFields(meta, "connections ruleChainConnections firstNodeIndex nodes")
		counts["chain node"] += len(list(meta["nodes"]))
		counts["connection"] += len(list(meta["connections"])) + len(list(meta["ruleChainConnections"]))
		board := section(entity["configuration"])
		counts["widget"] += len(section(board["widgets"]))
		counts["alias"] += len(section(board["entityAliases"]))
		counts["script"] += scripts(doc)
		reason := "registry"
		switch item.Kind {
		case "DEVICE", "DEVICE_PROFILE":
			id := item.ID
			if item.Kind == "DEVICE" {
				id, _ = obj(entity["deviceProfileId"])["id"].(string)
			}
			if !profiles[id] || m.Mapping[id] == "" {
				reason = "missing profile or mapping"
			}
		case "RULE_CHAIN":
			reason = "rule chain"
		case "NOTIFICATION_RULE", "NOTIFICATION_TARGET", "NOTIFICATION_TEMPLATE":
			reason = "notification"
		case "DASHBOARD":
			reason = "dashboard"
		}
		if counts["tenant conflict"] > 0 {
			return Report{}, errors.New("export conflicts with declared tenant")
		}
		// Keep the operator namespace out of the public ID. Use the same
		// source identity across renames and shuffled checkouts.
		item.ID = fmt.Sprintf("vc-%x", sha256.Sum256([]byte(m.Source+"/"+m.Tenant+"/"+item.Kind+"/"+item.ID)))
		r.add(item, reason, 1)
		for feature, n := range counts {
			if n > 0 {
				r.add(item, feature, n)
			}
		}
	}
	r.reconcile(m, actual)
	return r, nil
}

func scripts(v any) int {
	n := 0
	switch x := v.(type) {
	case object:
		for key, child := range x {
			if s, ok := child.(string); ok && s != "" && strings.HasSuffix(strings.ToLower(key), "script") {
				n++
			}
			n += scripts(child)
		}
	case []any:
		for _, child := range x {
			n += scripts(child)
		}
	}
	return n
}
