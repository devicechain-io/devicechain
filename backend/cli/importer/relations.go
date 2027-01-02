// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/devicechain-io/dcctl/product"
	"github.com/google/uuid"
)

type endpointRef struct{ Kind, ID string }

func reference(v any) endpointRef {
	kind, _ := obj(v)["entityType"].(string)
	id, _ := obj(v)["id"].(string)
	return endpointRef{kind, id}
}

type relationKey struct {
	From, To    endpointRef
	Group, Type string
}

type edge struct {
	SourceType, Source, TargetType, Target, RelationshipType string
}

type relationPlan struct{ Plain, Ownership []edge }

func (m manifest) relations(items []Item, r *Report) relationPlan {
	var plan relationPlan
	exported := map[endpointRef]string{}
	for _, item := range items {
		exported[endpointRef{item.Kind, item.ID}] = m.token(item)
	}
	copies := map[relationKey]object{}
	parents := map[string]string{}
	add := func(f Finding, from, to endpointRef, typ string) {
		e := edge{strings.ToLower(from.Kind), exported[from], strings.ToLower(to.Kind), exported[to], typ}
		if e.Source == "" || e.Target == "" {
			r.add(f, "missing endpoint", 1)
			return
		}
		f = Finding{Kind: from.Kind, ID: e.Source, SourceID: from.ID, TargetKind: to.Kind, TargetID: to.ID}
		switch typ {
		case "assigned":
			plan.Ownership = append(plan.Ownership, e)
			r.add(f, "ownership grant", 1)
		case "contains":
			if parents[e.Target] != "" {
				r.add(f, "invalid asset tree", 1)
			}
			parents[e.Target] = e.Source
			plan.Plain = append(plan.Plain, e)
			r.add(f, "asset parent", 1)
		default:
			plan.Plain = append(plan.Plain, e)
			r.add(f, "plain edge", 1)
		}
	}
	for _, item := range items {
		self := endpointRef{item.Kind, item.ID}
		f := Finding{Kind: item.Kind, ID: exported[self], SourceID: item.ID}
		entity := obj(item.Doc["entity"])
		if item.Kind == "DEVICE" || item.Kind == "ASSET" {
			customer := reference(entity["customerId"])
			switch customer.ID {
			case uuid.Nil.String(), "13814000-1dd2-11b2-8080-808080808080":
			case "":
				if entity["customerId"] != nil {
					r.add(f, "missing endpoint", 1)
				}
			default:
				r.add(f, "pending ownership", 1)
				if customer.Kind == "" {
					customer.Kind = "CUSTOMER"
				}
				if customer.Kind == "CUSTOMER" {
					add(f, self, customer, "assigned")
				} else {
					r.add(f, "missing endpoint", 1)
				}
			}
			info := obj(entity["additionalInfo"])
			if gateway := info["lastConnectedGateway"]; gateway != nil {
				id, _ := gateway.(string)
				if id == "" {
					id = reference(gateway).ID
				}
				if exported[endpointRef{"DEVICE", id}] == "" {
					r.add(f, "stale gateway", 1)
				}
			}
		}
		rows, _ := item.Doc["relations"].([]any)
		for _, raw := range rows {
			row := obj(raw)
			group, _ := row["typeGroup"].(string)
			kind, _ := row["type"].(string)
			k := relationKey{reference(row["from"]), reference(row["to"]), group, kind}
			if (self != k.From && self != k.To) || group == "" || kind == "" || k.From.ID == "" || k.To.ID == "" || k.From.Kind == "" || k.To.Kind == "" {
				r.add(f, "invalid relation", 1)
				continue
			}
			if prior, ok := copies[k]; ok {
				if !reflect.DeepEqual(prior, row) {
					r.add(f, "relation disagreement", 1)
				}
				continue
			}
			copies[k] = row
			r.add(f, "unique relation", 1)
			switch {
			case exported[k.From] == "" || exported[k.To] == "":
				r.add(f, "missing endpoint", 1)
			case group != "COMMON" || kind == "Created":
				r.add(f, "unsupported relation", 1)
			case kind == "Contains" && k.From.Kind == "ASSET" && k.To.Kind == "ASSET":
				add(f, k.From, k.To, "contains")
			case kind == "Contains" && k.From.Kind == "ASSET" && k.To.Kind == "DEVICE":
				add(f, k.To, k.From, "assigned")
			case kind == "Contains" || m.PlainRelations[kind] == "" || !relationEnd(k.From) || !relationEnd(k.To):
				r.add(f, "unsupported relation", 1)
			default:
				add(f, k.From, k.To, m.PlainRelations[kind])
			}
		}
	}
	// Match device-management/model.MaxAssetHierarchyDepth, including the
	// root. The same bound stops a cyclic walk before any dispatch.
	for child := range parents {
		for depth := 1; parents[child] != ""; depth++ {
			if depth >= 64 {
				r.add(Finding{Kind: "ASSET", ID: child}, "invalid asset tree", 1)
				return plan
			}
			child = parents[child]
		}
	}
	return plan
}

func relationEnd(ref endpointRef) bool {
	return ref.Kind == "DEVICE" || ref.Kind == "ASSET" || ref.Kind == "CUSTOMER"
}

const readRelation = `query($criteria:EntityRelationshipSearchCriteria!, $tokens:[String!]!) {
	types:entityRelationshipTypesByToken(tokens:$tokens) { token tracked }
	entityRelationships(criteria:$criteria) {
		pagination { totalRecords }
		results { id token createdAt updatedAt metadata sourceType source { id token } targetType target { id token }
			relationshipType { token tracked } }
	}
}`

const createRelation = `mutation($request:EntityRelationshipCreateRequest!) {
	createEntityRelationship(request:$request) { id }
}`

const setParent = `mutation($child:String!,$parent:String!) {
	setAssetParent(childToken:$child,parentToken:$parent) { id }
}`

var uncertainRelation = errors.New("relationship conflict or unverifiable write")

func (d Destination) restoreRelations(ctx context.Context, client product.Client, endpoint string, plan relationPlan, report *Report, recheck func() error) error {
	j := d.Journal
	if d.CreateRelations == (d.AssignOwnership != "") {
		return changedApproval
	}
	edges := plan.Plain
	if !d.CreateRelations {
		if len(plan.Ownership) == 0 || d.AssignOwnership != report.OwnershipApproval || len(j.Relations) < len(edges) {
			return changedApproval
		}
		// Settle the plain stage with its own flag before allowing grants.
		for i, e := range edges {
			if j.Relations[i] == j.fingerprint(e) {
				return uncertainRelation
			}
		}
		edges = append(edges, plan.Ownership...)
	}
	intent := func(i int) string { return j.fingerprint(edges[i]) }
	read := func(i int, dispatch bool) (string, error) {
		e := edges[i]
		if d.endpointIDs[e.Source] == "" || d.endpointIDs[e.Target] == "" {
			return "", uncertainRelation
		}
		filter := object{"pageNumber": 1, "pageSize": 2, "relationshipType": e.RelationshipType,
			"sourceType": e.SourceType, "source": e.Source, "targetType": e.TargetType, "target": e.Target}
		if e.RelationshipType == "contains" {
			// Any existing parent must block replacement, even a different source.
			delete(filter, "source")
			delete(filter, "sourceType")
		}
		var data struct {
			Types               []object
			EntityRelationships struct {
				Pagination struct{ TotalRecords *int }
				Results    []struct {
					product.ModelStamp
					Token, SourceType, TargetType, Metadata string
					Source, Target                          struct{ ID, Token string }
					RelationshipType                        object
				}
			}
		}
		vars := object{"criteria": filter, "tokens": []string{e.RelationshipType}}
		err := client.Query(ctx, endpoint, readRelation, vars, &data)
		page := data.EntityRelationships
		total := page.Pagination.TotalRecords
		if err != nil || page.Results == nil || total == nil || *total != len(page.Results) || *total > 1 || data.Types == nil {
			return "", uncertainRelation
		}
		tracked := e.RelationshipType == "assigned"
		if len(data.Types) == 0 && (tracked || e.RelationshipType == "contains") && *total == 0 {
			return "", nil // reserved types are provisioned on first use
		}
		if len(data.Types) != 1 || data.Types[0]["token"] != e.RelationshipType || data.Types[0]["tracked"] != tracked {
			return "", uncertainRelation
		}
		if *total == 0 {
			return "", nil
		}
		row := page.Results[0]
		if !validStamp(row.ModelStamp) || row.Token == "" || row.SourceType != e.SourceType || row.TargetType != e.TargetType ||
			row.Source.Token != e.Source || row.Target.Token != e.Target || row.Source.ID == "" || row.Target.ID == "" ||
			row.Source.ID != d.endpointIDs[e.Source] || row.Target.ID != d.endpointIDs[e.Target] ||
			!reflect.DeepEqual(row.RelationshipType, data.Types[0]) {
			return "", uncertainRelation
		}
		metadata, _ := product.Canon([]byte(row.Metadata))
		if e.RelationshipType == "contains" && row.Metadata != "" ||
			e.RelationshipType != "contains" && (row.Token != intent(i) || string(metadata) != string(runMetadata(j.Run))) {
			return "", uncertainRelation
		}
		return j.fingerprint([]any{e, row}), nil
	}
	send := func(i int) {
		e := edges[i]
		var response object
		if e.RelationshipType == "contains" {
			_ = client.Query(ctx, endpoint, setParent, object{"child": e.Target, "parent": e.Source}, &response)
			return
		}
		request := object{"sourceType": e.SourceType, "source": e.Source, "targetType": e.TargetType, "target": e.Target,
			"relationshipType": e.RelationshipType, "token": intent(i), "metadata": string(runMetadata(j.Run))}
		_ = client.Query(ctx, endpoint, createRelation, object{"request": request}, &response)
	}
	if err := d.fillMissing(&j.Relations, len(edges), uncertainRelation, intent, read, send, recheck); err != nil {
		return err
	}
	if len(edges) > 0 {
		report.add(Finding{Kind: "RELATION"}, "verified relation", len(edges))
	}
	return nil
}
