// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

func groupResource(g iam.ScimGroupView, base string) scim.GroupResource {
	return scim.GroupResource{Resource: scim.Resource{
		ID: g.ID, ExternalID: g.ExternalID, DisplayName: g.DisplayName, Version: uint64(g.Version),
		Created: g.CreatedAt, LastModified: g.UpdatedAt, Location: base + "/" + g.ID,
	}, Members: g.MemberIDs}
}

func (s session) group(w http.ResponseWriter, r *http.Request, id, match string, body []byte) error {
	ctx := r.Context()
	q, err := readQuery(r, "Group", id == "" && r.Method == "GET")
	if err != nil {
		return err
	}
	var input scim.Group
	var changes []scim.GroupChange
	switch r.Method {
	case "POST", "PUT":
		input, err = scim.ReadGroup(body, id)
	case "PATCH":
		changes, err = scim.ReadGroupPatch(body, id)
	}
	if err != nil {
		return err
	}
	if s.StoreService == nil {
		return scim.ErrUnsupported
	}
	members := q.projection.Includes("members")
	if id == "" && r.Method == "GET" {
		rows, total, err := s.groups(ctx, q, members)
		if err != nil {
			return err
		}
		page := make([]scim.GroupResource, 0, len(rows))
		for _, row := range rows {
			page = append(page, groupResource(row, s.base))
		}
		return json.NewEncoder(w).Encode(q.projection.ApplyList(scim.WriteGroupList(int(total), q.start, page)))
	}

	status := http.StatusOK
	var saved *iam.ScimGroup
	if r.Method == "POST" {
		saved, err = s.createGroup(ctx, input)
		status = http.StatusCreated
	} else {
		edges := r.Method == "GET" && members || slices.ContainsFunc(changes, func(c scim.GroupChange) bool { return c.Filtered })
		var current *iam.ScimGroupView
		current, err = s.currentGroup(ctx, id, edges)
		if err != nil {
			return err
		}
		if match != "" && match != "*" && match != strconv.FormatInt(current.Version, 10) {
			return ErrVersion
		}
		switch r.Method {
		case "GET":
			return groupResponse(w, *current, s.base, q.projection, status)
		case "DELETE":
			if err := s.Store.DeleteScimGroup(ctx, s.Keys, s.raw, id, current.Version); err != nil {
				return storeError(err)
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
		saved, err = s.editGroup(ctx, current, changes)
	}
	if err != nil {
		return err
	}

	// The edges need a read of their own. Another change may have followed this one: the write
	// succeeded all the same, so the answer is the group as it is now, with that version.
	view := iam.ScimGroupView{ScimGroup: *saved}
	if members && status != http.StatusNoContent {
		fresh, err := s.currentGroup(ctx, saved.ID, true)
		if err != nil {
			return err
		}
		view = *fresh
	}
	return groupResponse(w, view, s.base, q.projection, status)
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
