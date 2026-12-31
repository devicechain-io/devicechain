// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func golden(t *testing.T, doc object, want string) []byte {
	t.Helper()
	body, err := json.Marshal(doc)
	require.NoError(t, err)
	require.JSONEq(t, want, string(body))
	return body
}

var sample = Resource{
	ID: "u1", ExternalID: "7", UserName: "jo@example.org", DisplayName: "Jo",
	Created:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("east", 3600)),
	LastModified: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
	Location:     "https://example.org/Users/u1", Version: 3,
}

const userJSON = `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],
	"id":"u1","externalId":"7","userName":"jo@example.org","displayName":"Jo","active":false,
	"emails":[{"value":"jo@example.org","primary":true,"type":"work"}],
	"meta":{"resourceType":"User","created":"2026-01-02T02:04:05Z","lastModified":"2026-01-03T00:00:00Z",
	"location":"https://example.org/Users/u1","version":"W/\"3\""}}`

func TestUserResponse(t *testing.T) {
	u, err := ReadUser(golden(t, WriteUser(sample), userJSON))
	require.NoError(t, err)
	require.Equal(t, User{ExternalID: "7", UserName: "jo@example.org", DisplayName: "Jo", Email: "jo@example.org", Active: new(false)}, u)
	blank := sample
	blank.DisplayName = ""
	golden(t, WriteUser(blank), strings.Replace(userJSON, `"displayName":"Jo",`, "", 1))
}

func TestListResponse(t *testing.T) {
	const list = `{"schemas":["urn:ietf:params:scim:api:messages:2.0:ListResponse"],`
	golden(t, WriteList(2, 2, []Resource{sample}), list+`"totalResults":2,"startIndex":2,"itemsPerPage":1,"Resources":[`+userJSON+`]}`)
	golden(t, WriteList(0, 1, nil), list+`"totalResults":0,"startIndex":1,"itemsPerPage":0,"Resources":[]}`)
}

func TestErrorResponse(t *testing.T) {
	for kind, fields := range map[Error]string{
		ErrSyntax:       `"status":"400","scimType":"invalidSyntax","detail":"Invalid syntax."`,
		ErrPath:         `"status":"400","scimType":"invalidPath","detail":"Invalid path."`,
		ErrNoTarget:     `"status":"400","scimType":"noTarget","detail":"Target not found."`,
		ErrTooLarge:     `"status":"413","detail":"Request too large."`,
		ErrMedia:        `"status":"415","detail":"Unsupported media type."`,
		ErrThrottled:    `"status":"429","detail":"Too many requests."`,
		ErrUnsupported:  `"status":"501","detail":"Not implemented."`,
		ErrUnavailable:  `"status":"503","detail":"Service unavailable."`,
		ErrFilter:       `"status":"400","scimType":"invalidFilter","detail":"Invalid filter."`,
		ErrValue:        `"status":"400","scimType":"invalidValue","detail":"Invalid attribute value."`,
		ErrUniqueness:   `"status":"409","scimType":"uniqueness","detail":"Value already in use."`,
		ErrMutability:   `"status":"400","scimType":"mutability","detail":"Attribute cannot be changed."`,
		ErrNotFound:     `"status":"404","detail":"Resource not found."`,
		ErrPrecondition: `"status":"412","detail":"Resource version changed."`,
		ErrUnauthorized: `"status":"401","detail":"Authentication required."`,
		ErrForbidden:    `"status":"403","detail":"Access denied."`,
		"private text":  `"status":"500","detail":"Internal server error."`,
	} {
		golden(t, WriteError(kind), `{"schemas":["urn:ietf:params:scim:api:messages:2.0:Error"],`+fields+`}`)
	}
}

func TestDiscovery(t *testing.T) {
	golden(t, ServiceProviderConfig(), `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"],
		"patch":{"supported":true},"filter":{"supported":true,"maxResults":100},"etag":{"supported":true},
		"bulk":{"supported":false,"maxOperations":0,"maxPayloadSize":0},"sort":{"supported":false},
		"changePassword":{"supported":false},"authenticationSchemes":[{"type":"oauthbearertoken",
		"name":"OAuth Bearer Token","description":"OAuth 2.0 bearer token","primary":true}]}`)
	golden(t, ResourceTypes(), `{"schemas":["urn:ietf:params:scim:api:messages:2.0:ListResponse"],
		"totalResults":2,"startIndex":1,"itemsPerPage":2,"Resources":[{
		"schemas":["urn:ietf:params:scim:schemas:core:2.0:ResourceType"],"id":"User","name":"User",
		"endpoint":"/Users","schema":"urn:ietf:params:scim:schemas:core:2.0:User"},
		{"schemas":["urn:ietf:params:scim:schemas:core:2.0:ResourceType"],"id":"Group","name":"Group",
		"endpoint":"/Groups","schema":"urn:ietf:params:scim:schemas:core:2.0:Group"}]}`)
}

func TestSchemasMatchReader(t *testing.T) {
	body := golden(t, Schemas(), `{"schemas":["urn:ietf:params:scim:api:messages:2.0:ListResponse"],
		"totalResults":2,"startIndex":1,"itemsPerPage":2,"Resources":[{
		"schemas":["urn:ietf:params:scim:schemas:core:2.0:Schema"],"id":"urn:ietf:params:scim:schemas:core:2.0:User",
		"name":"User","attributes":[
		{"name":"externalId","type":"string","multiValued":false,"required":true,"caseExact":true,"mutability":"immutable","returned":"default","uniqueness":"server"},
		{"name":"userName","type":"string","multiValued":false,"required":true,"caseExact":false,"mutability":"immutable","returned":"default","uniqueness":"server"},
		{"name":"displayName","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readWrite","returned":"default","uniqueness":"none"},
		{"name":"active","type":"boolean","multiValued":false,"required":false,"mutability":"readWrite","returned":"default","uniqueness":"none"},
		{"name":"name","type":"complex","multiValued":false,"required":false,"mutability":"readWrite","returned":"never","uniqueness":"none","subAttributes":[
			{"name":"formatted","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readWrite","returned":"never","uniqueness":"none"},
			{"name":"givenName","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readWrite","returned":"never","uniqueness":"none"},
			{"name":"familyName","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readWrite","returned":"never","uniqueness":"none"}]},
		{"name":"emails","type":"complex","multiValued":true,"required":false,"mutability":"readOnly","returned":"default","uniqueness":"none","subAttributes":[
			{"name":"value","type":"string","multiValued":false,"required":true,"caseExact":false,"mutability":"readOnly","returned":"default","uniqueness":"none"},
			{"name":"primary","type":"boolean","multiValued":false,"required":false,"mutability":"readOnly","returned":"default","uniqueness":"none"},
			{"name":"type","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readOnly","returned":"default","uniqueness":"none"},
			{"name":"display","type":"string","multiValued":false,"required":false,"caseExact":false,"mutability":"readOnly","returned":"never","uniqueness":"none"}]}
		]},{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Schema"],"id":"urn:ietf:params:scim:schemas:core:2.0:Group",
		"name":"Group","attributes":[
		{"name":"externalId","type":"string","multiValued":false,"required":false,"caseExact":true,"mutability":"immutable","returned":"default","uniqueness":"server"},
		{"name":"displayName","type":"string","multiValued":false,"required":true,"caseExact":false,"mutability":"readWrite","returned":"default","uniqueness":"none"},
		{"name":"members","type":"complex","multiValued":true,"required":false,"mutability":"readWrite","returned":"default","uniqueness":"none","subAttributes":[
			{"name":"value","type":"string","multiValued":false,"required":true,"caseExact":true,"mutability":"immutable","returned":"default","uniqueness":"none"}]}
		]}]}`)
	var list struct {
		Resources []struct {
			Attributes []struct {
				Name          string
				SubAttributes []struct{ Name string }
			}
		}
	}
	require.NoError(t, json.Unmarshal(body, &list))
	// Common attributes and the ignored enterprise extension are outside the User schema.
	names := []string{"schemas", "id", "meta", strings.ToLower(enterprise)}
	for _, a := range list.Resources[0].Attributes {
		names = append(names, strings.ToLower(a.Name))
		var parts []string
		for _, sub := range a.SubAttributes {
			parts = append(parts, strings.ToLower(sub.Name))
		}
		switch a.Name {
		case "emails":
			require.ElementsMatch(t, emailFields, parts)
		case "name":
			require.ElementsMatch(t, nameParts, parts)
		}
	}
	require.ElementsMatch(t, userFields, names)
}
