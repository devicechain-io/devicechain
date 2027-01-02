// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dcctl/product"
)

type entityCreate struct {
	Kind, Token, Name, TypeToken string
	Source                       Finding
}

// Only a mapping for a customer or asset profile opts this checkout into
// entity review. Within that review require complete coverage before writing.
func (m manifest) entityPlan(items []Item, report *Report, required bool) []entityCreate {
	profiles := map[string]bool{}
	for _, item := range items {
		if item.Kind == "ASSET_PROFILE" {
			profiles[item.ID] = true
		}
		id := item.ID
		if item.Kind == "ASSET" {
			id, _ = obj(obj(item.Doc["entity"])["assetProfileId"])["id"].(string)
		}
		if (item.Kind == "CUSTOMER" || item.Kind == "ASSET_PROFILE" || item.Kind == "ASSET") && m.Mapping[id] != "" {
			required = true
		}
	}
	if !required {
		return nil
	}
	var types, records []entityCreate
	seen := map[string]bool{}
	for _, item := range items {
		e := obj(item.Doc["entity"])
		f := Finding{Kind: item.Kind, ID: m.token(item), SourceID: item.ID}
		name, _ := e["name"].(string)
		target := m.Mapping[item.ID]
		switch item.Kind {
		case "CUSTOMER":
			if strings.TrimSpace(name) == "" {
				name, _ = e["title"].(string)
			}
			report.add(f, "customer access", 1)
			if !seen[target] {
				types = append(types, entityCreate{"CustomerType", target, target, "", f})
				seen[target] = true
			}
			records = append(records, entityCreate{"Customer", f.ID, name, target, f})
		case "ASSET_PROFILE":
			if seen["asset/"+target] {
				report.add(f, "entity conflict", 1)
			}
			seen["asset/"+target] = true
			types = append(types, entityCreate{"AssetType", target, name, "", f})
		case "ASSET":
			ref := obj(e["assetProfileId"])
			id, _ := ref["id"].(string)
			if kind := ref["entityType"]; !profiles[id] || kind != nil && kind != "ASSET_PROFILE" {
				report.add(f, "missing asset profile", 1)
			}
			target = m.Mapping[id]
			if e["label"] != nil || e["type"] != nil {
				report.add(f, "asset fields", 1)
			}
			records = append(records, entityCreate{"Asset", f.ID, name, target, f})
		default:
			continue
		}
		if core.ValidateToken(target) != nil || core.ValidateToken(f.ID) != nil || strings.TrimSpace(name) == "" ||
			len([]rune(name)) > 128 || product.SensitiveAttribute("name", name, nil) || product.SensitiveAttribute("name", target, nil) {
			report.add(f, "invalid entity", 1)
		}
	}
	return append(types, records...)
}

// Only these four served creates can be dispatched. The run marker supplies
// independent evidence of ownership for a final unanswered intent.
func (e entityCreate) request(j *Journal) object {
	req := object{"token": e.Token, "name": e.Name, "metadata": string(runMetadata(j.Run))}
	if e.TypeToken != "" {
		req[strings.ToLower(e.Kind)+"TypeToken"] = e.TypeToken
	}
	return req
}

var uncertainEntity = errors.New("entity conflict or unverifiable creation")

func (e entityCreate) read(ctx context.Context, client product.Client, endpoint string, j *Journal, parents map[string]string) (string, error) {
	key := strings.ToLower(e.Kind[:1]) + e.Kind[1:]
	fields := "id createdAt updatedAt token name metadata description"
	if e.TypeToken == "" {
		fields += " imageUrl icon backgroundColor foregroundColor borderColor semanticTypes { iri }"
		if e.Kind == "AssetType" {
			fields += " propertySchema activeVersion"
		}
	} else {
		fields += " parent:" + key + "Type { token id }"
		if e.Kind == "Asset" {
			fields += " properties"
		}
	}
	query := "query($tokens:[String!]!) { rows:" + key + "sByToken(tokens:$tokens) { " + fields + " } }"
	var data struct{ Rows []object }
	if client.Query(ctx, endpoint, query, object{"tokens": []string{e.Token}}, &data) != nil || data.Rows == nil || len(data.Rows) > 1 {
		return "", uncertainEntity
	}
	if len(data.Rows) == 0 {
		return "", nil
	}
	row := data.Rows[0]
	stamp := product.ModelStamp{}
	stamp.ID, _ = row["id"].(string)
	stamp.CreatedAt, _ = row["createdAt"].(string)
	stamp.UpdatedAt, _ = row["updatedAt"].(string)
	raw, _ := row["metadata"].(string)
	md, err := product.Canon([]byte(raw))
	if err != nil || string(md) != string(runMetadata(j.Run)) || !validStamp(stamp) || row["token"] != e.Token || row["name"] != e.Name {
		return "", uncertainEntity
	}
	parent := obj(row["parent"])
	if e.TypeToken == "" {
		parents[e.Kind+"/"+e.Token] = stamp.ID
	} else if parent["token"] != e.TypeToken || parent["id"] == nil || parent["id"] != parents[e.Kind+"Type/"+e.TypeToken] {
		return "", uncertainEntity
	}
	parents[e.Token] = stamp.ID
	for _, key := range []string{"description", "imageUrl", "icon", "backgroundColor", "foregroundColor", "borderColor", "properties", "propertySchema", "activeVersion"} {
		if row[key] != nil {
			return "", uncertainEntity
		}
	}
	if terms := row["semanticTypes"]; terms != nil {
		if list, ok := terms.([]any); !ok || len(list) != 0 {
			return "", uncertainEntity
		}
	}
	return j.fingerprint([]any{e.Kind, e.request(j), stamp, parent}), nil
}

func (d Destination) entities(ctx context.Context, client product.Client, endpoint string, plan []entityCreate, report *Report, recheck func() error) error {
	j := d.Journal
	var current entityCreate
	parents := map[string]string{}
	if d.endpointIDs != nil {
		parents = d.endpointIDs
	}
	read := func(i int, dispatch bool) (string, error) {
		current = plan[i]
		return current.read(ctx, client, endpoint, j, parents)
	}
	intent := func(i int) string {
		return j.fingerprint([]any{plan[i].Kind, plan[i].request(j)})
	}
	send := func(i int) {
		e := plan[i]
		query := fmt.Sprintf("mutation($request:%sCreateRequest!) { create%s(request:$request) { id } }", e.Kind, e.Kind)
		var response object
		_ = client.Query(ctx, endpoint, query, object{"request": e.request(j)}, &response)
	}
	err := d.fillMissing(&j.Entities, len(plan), uncertainEntity, intent, read, send, recheck)
	if err == uncertainEntity && current.Token != "" {
		report.add(current.Source, "entity conflict", 1)
		report.Approval, report.OwnershipApproval = "", ""
		return nil
	}
	if err != nil || !d.CreateEntities {
		return err
	}
	reasons := map[string]string{}
	for _, e := range plan {
		if e.Kind != "CustomerType" {
			reasons[e.Source.ID] = "verified entity"
		}
	}
	report.applyReasons(reasons)
	return nil
}
