// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

type groupQuery struct {
	projection   scim.Projection
	filter       iam.ScimFilter
	start, count int
}

func readGroupQuery(r *http.Request, list bool) (groupQuery, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return groupQuery{}, scim.ErrValue
	}
	p, err := scim.ReadProjection("Group", q)
	if err != nil {
		return groupQuery{}, err
	}
	out := groupQuery{projection: p, start: 1, count: 100}
	for key, values := range q {
		if len(values) != 1 {
			return out, scim.ErrValue
		}
		if key == "attributes" || key == "excludedAttributes" {
			continue
		}
		if !list {
			return out, scim.ErrValue
		}
		switch key {
		case "filter":
			terms, err := scim.ReadFilter("Group", values[0])
			if err != nil {
				return out, err
			}
			for _, term := range terms {
				out.filter = append(out.filter, iam.ScimPredicate{Attribute: term.Field, Value: term.Value})
			}
		case "startIndex", "count":
			n, err := strconv.Atoi(values[0])
			if err != nil {
				return out, scim.ErrValue
			}
			if key == "startIndex" {
				out.start = n
			} else {
				out.count = n
			}
		default:
			return out, scim.ErrValue
		}
	}
	out.start, out.count = scim.Page(out.start, out.count)
	return out, nil
}

func groupResource(g iam.ScimGroupView, base string) scim.GroupResource {
	return scim.GroupResource{Resource: scim.Resource{
		ID: g.ID, ExternalID: g.ExternalID, DisplayName: g.DisplayName, Version: uint64(g.Version),
		Created: g.CreatedAt, LastModified: g.UpdatedAt, Location: base + "/" + g.ID,
	}, Members: g.MemberIDs}
}

func (rt route) group(w http.ResponseWriter, r *http.Request, service GroupService, raw string, directory uint, base, match string, body []byte) error {
	ctx := r.Context()
	q, err := readGroupQuery(r, rt.id == "" && r.Method == "GET")
	if err != nil {
		return err
	}
	var input scim.Group
	var changes []scim.GroupChange
	switch r.Method {
	case "POST", "PUT":
		input, err = scim.ReadGroup(body, rt.id)
	case "PATCH":
		changes, err = scim.ReadGroupPatch(body, rt.id)
	}
	if err != nil {
		return err
	}
	if service == nil {
		return scim.ErrUnsupported
	}
	store, keys := service.GroupStore()
	s := groupSession{store, keys, raw, directory}
	members := q.projection.Includes("members")
	if rt.id == "" && r.Method == "GET" {
		rows, total, err := s.list(ctx, q.filter, q.start, q.count, members)
		if err != nil {
			return err
		}
		page := make([]scim.GroupResource, 0, len(rows))
		for _, row := range rows {
			page = append(page, groupResource(row, base))
		}
		return json.NewEncoder(w).Encode(q.projection.ApplyList(scim.WriteGroupList(int(total), q.start, page)))
	}

	status := http.StatusOK
	var saved *iam.ScimGroup
	if r.Method == "POST" {
		saved, err = s.create(ctx, input)
		status = http.StatusCreated
	} else {
		edges := r.Method == "GET" && members || slices.ContainsFunc(changes, func(c scim.GroupChange) bool { return c.Filtered })
		var current *iam.ScimGroupView
		current, err = s.read(ctx, rt.id, edges)
		if err != nil {
			return err
		}
		if match != "" && match != "*" && match != strconv.FormatInt(current.Version, 10) {
			return ErrVersion
		}
		switch r.Method {
		case "GET":
			return groupResponse(w, *current, base, q.projection, status)
		case "DELETE":
			if err := store.DeleteScimGroup(ctx, keys, raw, rt.id, current.Version); err != nil {
				return groupError(err)
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		case "PUT":
			if input.ExternalIDSet && input.ExternalID != current.ExternalID {
				return scim.ErrMutability
			}
			changes = []scim.GroupChange{{Op: "rename", DisplayName: input.DisplayName}, {Op: "replace", Members: input.Members}}
		case "PATCH":
			if !r.URL.Query().Has("attributes") {
				status = http.StatusNoContent
			}
		}
		saved, err = s.edit(ctx, current, changes)
	}
	if err != nil {
		return err
	}

	// A response with edges needs a fresh snapshot of exactly the committed version.
	view := iam.ScimGroupView{ScimGroup: *saved}
	if members && status != http.StatusNoContent {
		fresh, err := s.read(ctx, saved.ID, true)
		if err != nil {
			return err
		}
		if fresh.Version != saved.Version {
			return ErrConflict
		}
		view = *fresh
	}
	return groupResponse(w, view, base, q.projection, status)
}

func groupResponse(w http.ResponseWriter, view iam.ScimGroupView, base string, p scim.Projection, status int) error {
	g := groupResource(view, base)
	doc := scim.WriteGroup(g)
	w.Header().Set("Location", g.Location)
	w.Header().Set("ETag", g.ETag())
	w.WriteHeader(status)
	if status == http.StatusNoContent {
		return nil
	}
	return json.NewEncoder(w).Encode(p.Apply(doc))
}
