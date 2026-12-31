// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scimhttp

import (
	"encoding/json"
	"net/http"

	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/scim"
)

func userResource(u iam.ScimUser, base string) scim.Resource {
	return scim.Resource{
		ID: u.ID, ExternalID: u.ExternalID, UserName: u.UserName, DisplayName: u.DisplayName, Active: u.Active,
		Created: u.CreatedAt, LastModified: u.UpdatedAt, Location: base + "/" + u.ID, Version: uint64(u.Version),
	}
}

func (s session) user(w http.ResponseWriter, r *http.Request, id, match string, body []byte) error {
	ctx := r.Context()
	q, err := readQuery(r, "User", id == "" && r.Method == "GET")
	if err != nil {
		return err
	}
	var profile scim.User
	var changes []scim.Change
	switch r.Method {
	case "POST", "PUT":
		profile, err = scim.ReadUserWrite(body, id)
	case "PATCH":
		changes, err = scim.ReadPatch(body)
	}
	if err != nil {
		return err
	}

	if s.StoreService == nil {
		return scim.ErrUnsupported
	}
	if r.Method == "GET" && id == "" {
		rows, total, err := s.users(ctx, q)
		if err != nil {
			return err
		}
		page := make([]scim.Resource, 0, len(rows))
		for _, row := range rows {
			page = append(page, userResource(row, s.base))
		}
		return json.NewEncoder(w).Encode(q.projection.ApplyList(scim.WriteList(int(total), q.start, page)))
	}

	status := http.StatusOK
	var u *iam.ScimUser
	if r.Method == "POST" {
		in, err := userInput(profile, "")
		if err != nil {
			return err
		}
		u, err = s.createUser(ctx, in)
		if err != nil {
			return err
		}
		status = http.StatusCreated
	} else {
		u, err = s.currentUser(ctx, id, match)
		if err != nil {
			return err
		}
		switch r.Method {
		case "DELETE":
			if err := s.Store.DeleteScimUser(ctx, s.Keys, s.raw, id, u.Version); err != nil {
				return storeError(err)
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		case "PUT", "PATCH":
			in, err := desiredUser(u, profile, changes)
			if err != nil {
				return err
			}
			u, err = s.Store.UpdateScimUser(ctx, s.Keys, s.raw, id, u.Version, in)
			if err != nil {
				return storeError(err)
			}
		}
	}
	resource := userResource(*u, s.base)
	w.Header().Set("Location", resource.Location)
	w.Header().Set("ETag", resource.ETag())
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(q.projection.Apply(scim.WriteUser(resource)))
}

func userInput(p scim.User, current string) (iam.ScimUserInput, error) {
	name, err := emailaddr.Canonical(p.UserName)
	if current != "" && (err != nil || name != current) {
		return iam.ScimUserInput{}, scim.ErrMutability
	}
	if err != nil {
		return iam.ScimUserInput{}, scim.ErrValue
	}
	if p.Email != "" {
		if email, err := emailaddr.Canonical(p.Email); err != nil || email != name {
			return iam.ScimUserInput{}, scim.ErrMutability
		}
	}
	return iam.ScimUserInput{
		ExternalID: p.ExternalID, UserName: name, DisplayName: p.DisplayName,
		Active: p.Active == nil || *p.Active,
	}, nil
}

// Fold in request order on a copy. Check every immutable echo, even if a
// subsequent operation would put the old value back.
func desiredUser(u *iam.ScimUser, p scim.User, changes []scim.Change) (iam.ScimUserInput, error) {
	in := u.ScimUserInput
	if changes == nil {
		replacement, err := userInput(p, u.UserName)
		if err != nil {
			return in, err
		}
		if replacement.ExternalID != "" && replacement.ExternalID != u.ExternalID {
			return in, scim.ErrMutability
		}
		in.Active, in.DisplayName = replacement.Active, replacement.DisplayName
	}
	for _, change := range changes {
		switch change.Path {
		case "active":
			if change.Op == "remove" {
				return in, scim.ErrMutability
			}
			in.Active = change.Value.(bool)
		case "displayname":
			in.DisplayName, _ = change.Value.(string)
		case "externalid":
			if change.Value != u.ExternalID {
				return in, scim.ErrMutability
			}
		case "username":
			if name, err := emailaddr.Canonical(change.Value.(string)); err != nil || name != u.UserName {
				return in, scim.ErrMutability
			}
		case "id":
			if change.Value != u.ID {
				return in, scim.ErrMutability
			}
		case "name.formatted", "name.givenname", "name.familyname":
			// Accepted and not stored, as in a POST or a PUT. The schema says they are never returned.
		default:
			return in, scim.ErrPath
		}
	}
	return in, nil
}
