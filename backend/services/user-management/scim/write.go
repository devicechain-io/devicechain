// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"fmt"
	"time"
)

const (
	messages    = "urn:ietf:params:scim:api:messages:2.0:"
	schemasCore = "urn:ietf:params:scim:schemas:core:2.0:"
)

// Resource holds the common fields and User projection, including the full location URI.
type Resource struct {
	ID, ExternalID, UserName, DisplayName string
	Active                                bool
	Created, LastModified                 time.Time
	Location                              string
	Version                               uint64
}

func (u Resource) ETag() string {
	return fmt.Sprintf(`W/"%d"`, u.Version)
}

func (u Resource) meta(kind string) object {
	return object{
		"resourceType": kind, "location": u.Location, "version": u.ETag(),
		"created": u.Created.UTC(), "lastModified": u.LastModified.UTC(),
	}
}

func WriteUser(u Resource) object {
	doc := object{
		"schemas": []string{core}, "id": u.ID, "externalId": u.ExternalID,
		"userName": u.UserName, "active": u.Active,
		"emails": []object{{"value": u.UserName, "primary": true, "type": "work"}},
	}
	doc["meta"] = u.meta("User")
	if u.DisplayName != "" {
		doc["displayName"] = u.DisplayName
	}
	return doc
}

type GroupResource struct {
	Resource
	Members []string
}

func WriteGroup(g GroupResource) object {
	members := make([]object, 0, len(g.Members))
	for _, id := range g.Members {
		members = append(members, object{"value": id})
	}
	doc := object{
		"schemas": []string{groupSchema}, "id": g.ID, "displayName": g.DisplayName,
		"members": members, "meta": g.meta("Group"),
	}
	if g.ExternalID != "" {
		doc["externalId"] = g.ExternalID
	}
	return doc
}

func WriteGroupList(total, start int, groups []GroupResource) object {
	resources := make([]object, 0, len(groups))
	for _, g := range groups {
		resources = append(resources, WriteGroup(g))
	}
	return listResponse(total, start, resources)
}

// ApplyList projects each resource while preserving list metadata.
func (p Projection) ApplyList(doc object) object {
	for _, row := range doc["Resources"].([]object) {
		p.Apply(row)
	}
	return doc
}

func listResponse(total, start int, resources []object) object {
	return object{
		"schemas": []string{messages + "ListResponse"}, "totalResults": total,
		"startIndex": start, "itemsPerPage": len(resources), "Resources": resources,
	}
}

// WriteList takes an already paged result with a one-based start index.
func WriteList(total, start int, users []Resource) object {
	resources := make([]object, 0, len(users))
	for _, u := range users {
		resources = append(resources, WriteUser(u))
	}
	return listResponse(total, start, resources)
}

const (
	ErrSyntax       Error = "invalidSyntax"
	ErrPath         Error = "invalidPath"
	ErrNoTarget     Error = "noTarget"
	ErrTooLarge     Error = "TooLarge"
	ErrMedia        Error = "Media"
	ErrThrottled    Error = "Throttled"
	ErrUnsupported  Error = "Unsupported"
	ErrUnavailable  Error = "Unavailable"
	ErrUniqueness   Error = "uniqueness"
	ErrMutability   Error = "mutability"
	ErrNotFound     Error = "notFound"
	ErrPrecondition Error = "preconditionFailed"
	ErrUnauthorized Error = "unauthorized"
	ErrForbidden    Error = "forbidden"
)

// WriteError only emits known protocol strings, even for an unknown kind.
func WriteError(kind Error) object {
	status, detail := 500, "Internal server error."
	doc := object{"schemas": []string{messages + "Error"}}
	switch kind {
	case ErrSyntax:
		status, detail = 400, "Invalid syntax."
	case ErrPath:
		status, detail = 400, "Invalid path."
	case ErrNoTarget:
		status, detail = 400, "Target not found."
	case ErrTooLarge:
		status, detail = 413, "Request too large."
	case ErrMedia:
		status, detail = 415, "Unsupported media type."
	case ErrThrottled:
		status, detail = 429, "Too many requests."
	case ErrUnsupported:
		status, detail = 501, "Not implemented."
	case ErrUnavailable:
		status, detail = 503, "Service unavailable."
	case ErrFilter:
		status, detail = 400, "Invalid filter."
	case ErrValue:
		status, detail = 400, "Invalid attribute value."
	case ErrUniqueness:
		status, detail = 409, "Value already in use."
	case ErrMutability:
		status, detail = 400, "Attribute cannot be changed."
	case ErrNotFound:
		status, detail = 404, "Resource not found."
	case ErrPrecondition:
		status, detail = 412, "Resource version changed."
	case ErrUnauthorized:
		status, detail = 401, "Authentication required."
	case ErrForbidden:
		status, detail = 403, "Access denied."
	}
	switch kind {
	case ErrSyntax, ErrPath, ErrNoTarget, ErrFilter, ErrValue, ErrUniqueness, ErrMutability:
		doc["scimType"] = string(kind)
	}
	doc["status"] = fmt.Sprint(status)
	doc["detail"] = detail
	return doc
}

func ServiceProviderConfig() object {
	return object{
		"schemas":        []string{schemasCore + "ServiceProviderConfig"},
		"patch":          object{"supported": true},
		"filter":         object{"supported": true, "maxResults": maxResults},
		"etag":           object{"supported": true},
		"bulk":           object{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"sort":           object{"supported": false},
		"changePassword": object{"supported": false},
		"authenticationSchemes": []object{{
			"type": "oauthbearertoken", "name": "OAuth Bearer Token",
			"description": "OAuth 2.0 bearer token", "primary": true,
		}},
	}
}

func ResourceTypes() object {
	return listResponse(2, 1, []object{{
		"schemas": []string{schemasCore + "ResourceType"}, "id": "User",
		"name": "User", "endpoint": "/Users", "schema": core,
	}, {
		"schemas": []string{schemasCore + "ResourceType"}, "id": "Group",
		"name": "Group", "endpoint": "/Groups", "schema": groupSchema,
	}})
}

func attribute(name, typ, mutability, returned string, sub ...object) object {
	a := object{
		"name": name, "type": typ, "multiValued": false, "required": false,
		"mutability": mutability, "returned": returned, "uniqueness": "none",
	}
	if typ == "string" {
		a["caseExact"] = false
	}
	if len(sub) > 0 {
		a["subAttributes"] = sub
	}
	return a
}

func Schemas() object {
	external := attribute("externalId", "string", "immutable", "default")
	external["caseExact"] = true
	username := attribute("userName", "string", "immutable", "default")
	for _, a := range []object{external, username} {
		a["required"] = true
		a["uniqueness"] = "server"
	}
	value := attribute("value", "string", "readOnly", "default")
	value["required"] = true
	emails := attribute("emails", "complex", "readOnly", "default", value,
		attribute("primary", "boolean", "readOnly", "default"),
		attribute("type", "string", "readOnly", "default"),
		attribute("display", "string", "readOnly", "never"))
	emails["multiValued"] = true
	groupExternal := attribute("externalId", "string", "immutable", "default")
	groupExternal["caseExact"], groupExternal["uniqueness"] = true, "server"
	display := attribute("displayName", "string", "readWrite", "default")
	display["required"] = true
	member := attribute("value", "string", "immutable", "default")
	member["caseExact"], member["required"] = true, true
	members := attribute("members", "complex", "readWrite", "default", member)
	members["multiValued"] = true
	return listResponse(2, 1, []object{{
		"schemas": []string{schemasCore + "Schema"}, "id": core, "name": "User",
		"attributes": []object{
			external, username,
			attribute("displayName", "string", "readWrite", "default"),
			attribute("active", "boolean", "readWrite", "default"),
			attribute("name", "complex", "readWrite", "never",
				attribute("formatted", "string", "readWrite", "never"),
				attribute("givenName", "string", "readWrite", "never"),
				attribute("familyName", "string", "readWrite", "never")),
			emails,
		},
	}, {
		"schemas": []string{schemasCore + "Schema"}, "id": groupSchema, "name": "Group",
		"attributes": []object{
			groupExternal, display, members,
		},
	}})
}
