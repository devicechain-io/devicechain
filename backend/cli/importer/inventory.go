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
	"maps"
	"regexp"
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
	Metrics        map[string][]declarationMetric `json:",omitempty"`
	PlainRelations map[string]string              `json:",omitempty"`
}

var options = []string{"attributes", "relations", "credentials", "calculatedFields"}

// Only short ASCII identifiers can be displayed verbatim. Never shorten a
// rejected key into something that looks like a different field.
var reportField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func entityFields(kind string, entity object, counts map[string]int) string {
	const common = "id tenantId externalId name label type description additionalInfo customerId deviceProfileId assetProfileId deviceData profileData configuration title transportType provisionType"
	registry := common + " createdTime version"
	const contacts = "address address2 city country email phone state zip"
	var optional string
	switch kind {
	case "NOTIFICATION_RULE":
		return registry + " additionalConfig enabled recipientsConfig templateId triggerConfig triggerType"
	case "NOTIFICATION_TEMPLATE":
		return registry + " notificationType"
	case "DASHBOARD":
		if assigned := entity["assignedCustomers"]; assigned != nil {
			if customers, ok := assigned.([]any); !ok || len(customers) > 0 {
				counts["dashboard sharing"]++
			}
		}
		return registry + " assignedCustomers image mobileHide mobileOrder resources"
	case "CUSTOMER":
		for _, key := range strings.Fields(contacts) {
			if _, present := entity[key]; present {
				counts["contact details"]++
			}
		}
		return registry + " " + contacts
	case "ASSET":
		return registry
	case "DEVICE":
		optional = "firmwareId softwareId"
	case "DEVICE_PROFILE", "ASSET_PROFILE":
		registry += " default image"
		optional = "defaultDashboardId defaultEdgeRuleChainId defaultQueueName defaultRuleChainId"
		if kind == "DEVICE_PROFILE" {
			optional += " firmwareId softwareId provisionDeviceKey"
		}
	default:
		return common
	}
	// Empty export slots carry no assignment. Keep populated references visible.
	for _, key := range strings.Fields(optional) {
		if value, present := entity[key]; present && value == nil {
			registry += " " + key
		}
	}
	return registry
}

// Most records carry no tenant. Require an independent declaration and
// cross-check the tenant references that are present.
func Assess(dir string, input io.Reader) (Report, error) {
	m, err := readManifest(input)
	if err != nil {
		return Report{}, err
	}
	items, err := Read(dir)
	if err != nil {
		return Report{}, err
	}
	report, err := m.inventory(items)
	if err == nil {
		m.attributePlan(items, &report)
		m.relations(items, &report)
		if slices.ContainsFunc(items, func(item Item) bool {
			return item.Doc["relations"] != nil || obj(item.Doc["entity"])["customerId"] != nil
		}) {
			report.hideDetails()
		}
		m.entityPlan(items, &report, false)
		report.sortFindings()
	}
	return report, err
}

func readManifest(input io.Reader) (manifest, error) {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m manifest
	decFields := json.NewDecoder(bytes.NewReader(raw))
	decFields.DisallowUnknownFields()
	if err != nil || len(raw) > limit || !utf8.Valid(raw) || !scan(dec, nil, 8) ||
		decFields.Decode(&m) != nil || decFields.Decode(new(any)) != io.EOF ||
		core.ValidateToken(m.Source) != nil || core.ValidateToken(m.Tenant) != nil ||
		m.Options == nil || len(m.Expected) == 0 || m.Mapping == nil {
		return manifest{}, errors.New("invalid or incomplete inventory manifest")
	}
	for kind, n := range m.Expected {
		if !slices.Contains(kinds, kind) || n == nil || *n < 0 {
			return manifest{}, errors.New("invalid expected kind or count")
		}
	}
	for id, target := range m.Mapping {
		if uuid.Validate(id) != nil || core.ValidateToken(target) != nil {
			return manifest{}, errors.New("invalid profile mapping")
		}
	}
	used := map[string]bool{}
	for _, typ := range m.PlainRelations {
		if used[typ] || core.ValidateToken(typ) != nil || typ == "assigned" || typ == "contains" || typ == "member" {
			return manifest{}, errors.New("invalid plain relationship mapping")
		}
		used[typ] = true
	}
	for _, option := range m.Options {
		if !slices.Contains(options, option) {
			return manifest{}, errors.New("invalid export option")
		}
	}
	return m, nil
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
		unknown := map[string]bool{}
		recordUnknown := func(key string) {
			counts["unknown field"]++
			if reportField.MatchString(key) {
				unknown[key] = true
			}
		}
		unknownFields := func(o object, known string) {
			fields := strings.Fields(known)
			for key := range o {
				if !slices.Contains(fields, key) {
					recordUnknown(key)
				}
			}
		}
		unknownFields(doc, "entityType entity tenantId attributes relations credentials calculatedFields metaData")
		unknownFields(entity, entityFields(item.Kind, entity, counts))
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
			case "SERVER_SCOPE", "SHARED_SCOPE", "SERVER", "SHARED":
				counts[strings.TrimSuffix(scope, "_SCOPE")+"_SCOPE"] += len(list(values))
			default:
				recordUnknown(scope)
			}
		}
		for _, rel := range list(doc["relations"]) {
			unknownFields(section(rel), "from to typeGroup type additionalInfo version createdTime")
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
		if item.Kind == "DEVICE_PROFILE" {
			if entity["transportType"] != nil || profile["transportConfiguration"] != nil {
				counts["transport"]++
			}
			if entity["provisionType"] != nil || profile["provisionConfiguration"] != nil {
				counts["provisioning"]++
			}
			if obj(profile["configuration"])["type"] != nil {
				counts["decoder"]++
			}
			if len(m.Metrics[item.ID]) == 0 && m.Mapping[item.ID] != "" {
				counts["unmapped keys"]++
			}
		}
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
				ref := obj(entity["deviceProfileId"])
				id, _ = ref["id"].(string)
				if kind := ref["entityType"]; kind != nil && kind != "DEVICE_PROFILE" {
					id = ""
				}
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
		id := m.token(item)
		row := Finding{Kind: item.Kind, ID: id, SourceID: item.ID, Name: displayName(entity)}
		private := item.Kind == "CUSTOMER" || item.Kind == "DASHBOARD" || item.Kind == "ASSET_PROFILE" || item.Kind == "ASSET" && entity["assetProfileId"] != nil
		if private {
			row.Name = ""
		}
		r.add(row, reason, 1)
		for feature, n := range counts {
			if n > 0 {
				f := row
				if feature == "unknown field" && !private {
					names := slices.Sorted(maps.Keys(unknown))
					f.Fields = names[:min(12, len(names))]
				}
				r.add(f, feature, n)
			}
		}
	}
	r.reconcile(m, actual)
	return r, nil
}

func (m manifest) token(item Item) string {
	return fmt.Sprintf("vc-%x", sha256.Sum256([]byte(m.Source+"/"+m.Tenant+"/"+item.Kind+"/"+item.ID)))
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
