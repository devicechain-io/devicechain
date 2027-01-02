// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/typedvalue"
	"github.com/devicechain-io/dcctl/product"
)

// EntityAttributeSetRequest bounds UTF-8 text in bytes.
const maxAttributeBytes = 64 << 10

type attribute struct {
	EntityType string `json:"entityType"`
	Entity     string `json:"entity"`
	Scope      string `json:"scope"`
	AttrKey    string `json:"attrKey"`
	ValueType  string `json:"valueType"`
	Value      string `json:"value"`
}

// The approval already hashes the entire export. Add loss details after the
// digest so existing device journals can also recover on this release.
func (m manifest) attributePlan(items []Item, report *Report) []attribute {
	var plan []attribute
	for _, item := range items {
		if item.Kind != "DEVICE" {
			continue
		}
		counts := map[string]int{}
		token := m.token(item)
		for _, a := range deviceAttributes(item.Doc, counts) {
			a.Entity = token
			plan = append(plan, a)
		}
		for reason, count := range counts {
			report.add(Finding{Kind: item.Kind, ID: token, SourceID: item.ID}, reason, count)
		}
	}
	return plan
}

func deviceAttributes(doc object, counts map[string]int) []attribute {
	var plan []attribute
	sections := obj(doc["attributes"])
	for _, scope := range []string{"SERVER", "SHARED"} {
		var entries []any
		frequency := map[string]int{}
		for _, name := range []string{scope + "_SCOPE", scope} {
			rows, _ := sections[name].([]any)
			entries = append(entries, rows...)
			for _, row := range rows {
				key, _ := obj(row)["key"].(string)
				frequency[key]++
			}
		}
		for _, entry := range entries {
			row := obj(entry)
			key, _ := row["key"].(string)
			if row["lastUpdateTs"] != nil || row["lastUpdatedTs"] != nil {
				counts["attribute timestamp"]++
			}
			a := attribute{EntityType: "device", Scope: scope, AttrKey: key}
			switch key {
			case "active", "lastActivityTime", "lastConnectTime", "lastDisconnectTime", "lastInactivityAlarmTime", "inactivityTimeout":
				counts["system attribute"]++
				continue
			}
			switch {
			case frequency[key] != 1 || strings.TrimSpace(key) == "" || len(key) > 128 || strings.ContainsRune(key, 0):
				counts["invalid attribute"]++
			case product.SensitiveAttribute(key, "", nil):
				counts["private attribute"]++
			default:
				if reason := a.parse(row); reason != "" {
					counts[reason]++
					continue
				}
				plan = append(plan, a)
			}
		}
	}
	return plan
}

func (a *attribute) parse(row object) string {
	var decoded any
	for field, value := range row {
		if value == nil || field == "key" || field == "lastUpdateTs" || field == "lastUpdatedTs" {
			continue
		}
		if a.ValueType != "" {
			return "invalid attribute"
		}
		var err error
		number, numeric := value.(json.Number)
		switch field {
		case "booleanValue", "boolValue":
			b, ok := value.(bool)
			if !ok {
				return "invalid attribute"
			}
			a.ValueType = "BOOLEAN"
			a.Value, err = typedvalue.CanonicalBool(strconv.FormatBool(b))
		case "longValue":
			if !numeric {
				return "invalid attribute"
			}
			a.ValueType = "LONG"
			a.Value, err = typedvalue.CanonicalLong(number.String())
		case "doubleValue":
			if !numeric {
				return "invalid attribute"
			}
			a.ValueType = "DOUBLE"
			a.Value, err = typedvalue.CanonicalDouble(number.String())
		case "strValue", "jsonValue":
			raw, ok := value.(string)
			if !ok {
				return "invalid attribute"
			}
			a.ValueType, a.Value = "STRING", raw
			if field == "jsonValue" {
				a.ValueType = "JSON"
				dec := json.NewDecoder(strings.NewReader(raw))
				dec.UseNumber()
				if len(raw) > maxAttributeBytes || !json.Valid([]byte(raw)) || !scan(dec, nil, documentDepth) {
					return "invalid attribute"
				}
				dec = json.NewDecoder(strings.NewReader(raw))
				dec.UseNumber()
				err = dec.Decode(&decoded)
			}
		default:
			return "invalid attribute"
		}
		if err != nil {
			return "invalid attribute"
		}
	}
	if a.ValueType == "" || len(a.Value) > maxAttributeBytes || strings.ContainsRune(a.Value, 0) {
		return "invalid attribute"
	}
	if product.SensitiveAttribute(a.AttrKey, a.Value, decoded) {
		return "private attribute"
	}
	return ""
}

const readAttribute = `query($criteria:EntityAttributeSearchCriteria!) {
	entityAttributes(criteria:$criteria) {
		pagination { totalRecords }
		results { id createdAt entityType entity { token id } scope attrKey valueType value }
	}
}`

const setAttribute = `mutation($request:EntityAttributeSetRequest!) {
	setEntityAttribute(request:$request) { id }
}`

var uncertainAttribute = errors.New("attribute conflict or unverifiable write")

// A blank digest means confirmed absence. A live digest binds the exact
// approved text, type, scope, device incarnation and attribute incarnation.
func (j *Journal) readAttribute(ctx context.Context, client product.Client, endpoint string, a attribute, owner DeviceReceipt) (string, error) {
	criteria := object{"pageNumber": 1, "pageSize": 1, "entityType": a.EntityType,
		"entity": a.Entity, "scope": a.Scope, "attrKeys": []string{a.AttrKey}}
	var data struct {
		EntityAttributes struct {
			Pagination struct{ TotalRecords *int }
			Results    []struct {
				ID, CreatedAt, EntityType, Scope, AttrKey, ValueType string
				Entity                                               struct{ Token, ID string }
				Value                                                *string
			}
		}
	}
	err := client.Query(ctx, endpoint, readAttribute, object{"criteria": criteria}, &data)
	page := data.EntityAttributes
	total := page.Pagination.TotalRecords
	if err != nil || total == nil || page.Results == nil || *total != len(page.Results) || *total > 1 {
		return "", uncertainAttribute
	}
	if *total == 0 {
		return "", nil
	}
	r := page.Results[0]
	id, err := deviceidentity.ParseID(r.Entity.ID)
	_, stampErr := time.Parse(time.RFC3339Nano, r.CreatedAt)
	if err != nil || id != owner.ID || r.Entity.Token != a.Entity || r.EntityType != a.EntityType ||
		r.Scope != a.Scope || r.AttrKey != a.AttrKey || r.ValueType != a.ValueType || r.Value == nil ||
		*r.Value != a.Value || r.ID == "" || stampErr != nil {
		return "", uncertainAttribute
	}
	return j.fingerprint([]any{owner, a, r.ID, r.CreatedAt}), nil
}

// Process one key at a time under exclusive access. Preflight the entire
// checkout before the first write, then check absence again at dispatch.
func (d Destination) attributes(ctx context.Context, client product.Client, endpoint string, plan []attribute, rows []object, report *Report, recheck func() error) error {
	j := d.Journal
	owners := map[string]DeviceReceipt{}
	for i, row := range rows {
		owners[row["token"].(string)] = j.Devices[i]
	}
	if len(j.Attributes) > len(plan) {
		return uncertainAttribute
	}
	for i, a := range plan {
		live, err := j.readAttribute(ctx, client, endpoint, a, owners[a.Entity])
		if err != nil {
			return err
		}
		if i >= len(j.Attributes) {
			if live != "" {
				return uncertainAttribute
			}
			continue
		}
		pending := j.Attributes[i] == j.fingerprint([]any{owners[a.Entity], a})
		if live == "" {
			// Only the final intent can lack its write. Confirmed absence
			// returns the key to the dispatch loop, which checks it again.
			if !pending || i != len(j.Attributes)-1 {
				return uncertainAttribute
			}
			j.Attributes = j.Attributes[:i]
			continue
		}
		if pending {
			j.Attributes[i] = live
			if d.Save(*j) != nil {
				return uncertainAttribute
			}
		} else if j.Attributes[i] != live {
			return uncertainAttribute
		}
	}
	for _, a := range plan[len(j.Attributes):] {
		if err := recheck(); err != nil {
			return err
		}
		owner := owners[a.Entity]
		j.Attributes = append(j.Attributes, j.fingerprint([]any{owner, a}))
		if d.Save(*j) != nil {
			return uncertainAttribute
		}
		read := func() (string, error) {
			found, err := j.readBatch(ctx, client, endpoint, []object{{"token": a.Entity}})
			if err != nil || found[a.Entity] != owner {
				return "", uncertainDevice
			}
			return j.readAttribute(ctx, client, endpoint, a, owner)
		}
		live, err := read()
		if err != nil {
			return err
		}
		if live != "" {
			return uncertainAttribute
		}
		// Only exact readback settles a write, including after a lost reply.
		var response object
		_ = client.Query(ctx, endpoint, setAttribute, object{"request": a}, &response)
		live, err = read()
		if err != nil || live == "" {
			return uncertainAttribute
		}
		j.Attributes[len(j.Attributes)-1] = live
		if d.Save(*j) != nil {
			return uncertainAttribute
		}
	}
	if len(plan) > 0 {
		report.add(Finding{Kind: "DEVICE"}, "verified attribute", len(plan))
	}
	return nil
}
