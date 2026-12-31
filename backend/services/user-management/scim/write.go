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

// Resource is the stored User projection, including the full location URI.
type Resource struct {
	ID, ExternalID, UserName, DisplayName string
	Active                                bool
	Created, LastModified                 time.Time
	Location                              string
	Version                               uint64
}

func WriteUser(u Resource) object {
	doc := object{
		"schemas": []string{core}, "id": u.ID, "externalId": u.ExternalID,
		"userName": u.UserName, "active": u.Active,
		"emails": []object{{"value": u.UserName, "primary": true, "type": "work"}},
		"meta": object{
			"resourceType": "User", "location": u.Location, "version": fmt.Sprintf(`W/"%d"`, u.Version),
			"created": u.Created.UTC(), "lastModified": u.LastModified.UTC(),
		},
	}
	if u.DisplayName != "" {
		doc["displayName"] = u.DisplayName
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
	case ErrFilter, ErrValue, ErrUniqueness, ErrMutability:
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
	return listResponse(1, 1, []object{{
		"schemas": []string{schemasCore + "ResourceType"}, "id": "User",
		"name": "User", "endpoint": "/Users", "schema": core,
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
	return listResponse(1, 1, []object{{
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
	}})
}
