// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
)

const checkInput = `{"source":"demo","tenant":"one","options":[],"expected":{"DEVICE":1,"DEVICE_PROFILE":1},"mapping":{"` + fixtureID + `":"demo"}}`

func schemaHandler(t *testing.T, serve func(http.ResponseWriter, *http.Request, string, object)) http.Handler {
	t.Helper()
	schemas := map[string]*graphql.Schema{}
	manifests := map[string]string{}
	for _, area := range []string{"user-management", "device-management"} {
		sdl, ok, err := schemaplane.SDLAt(filepath.Join("..", "..", "services", area, "graphql"), schemaplane.MountTenant)
		if err != nil || !ok {
			t.Fatal("missing served schema", area)
		}
		path := "/api/" + area + "/graphql"
		manifests[path] = sdl
		schemas[path] = graphql.MustParseSchema(sdl, nil, graphql.UseFieldResolvers(), graphql.MaxDepth(15), graphql.MaxQueryLength(100000))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := schemas[r.URL.Path]
		if s == nil {
			t.Error("unexpected redirect")
			return
		}
		if r.Method == http.MethodOptions {
			_ = json.NewEncoder(w).Encode(object{"format": 1, "schema": manifests[r.URL.Path]})
			return
		}
		var req struct {
			Query     string
			Variables object
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(s.ValidateWithVariables(req.Query, req.Variables)) != 0 {
			t.Errorf("invalid document or variables: %v", s.ValidateWithVariables(req.Query, req.Variables))
			return
		}
		serve(w, r, req.Query, req.Variables)
	})
}

func TestCheckOnlyDryRun(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "device_profile/"+fixtureID+".json", document("DEVICE_PROFILE", `"name":"demo"`))
	body := document("DEVICE", `"deviceProfileId":{"id":"`+fixtureID+`"},"name":"private-canary"`)
	put(t, dir, device, body)
	tenant, caller, grants := "one", "operator", "device:read,device:write"
	created := "2026-01-01T00:00:00Z"
	outcome, present, redirect := "CREATED", true, false
	dryRuns := 0
	srv := httptest.NewTLSServer(schemaHandler(t, func(w http.ResponseWriter, r *http.Request, query string, variables object) {
		if redirect {
			http.Redirect(w, r, "/private-canary", http.StatusTemporaryRedirect)
			return
		}
		var data object
		if data = loginData(query, caller, tenant, grants); data != nil {
			_ = json.NewEncoder(w).Encode(object{"data": data})
			return
		}
		switch {
		case query == incarnationQuery:
			if created == "denied" {
				_ = json.NewEncoder(w).Encode(object{"errors": []object{{"message": "forbidden"}}})
				return
			}
			data = object{"tenantGovernance": object{"incarnation": created}}
		case query == types:
			found := []object{}
			if present {
				found = append(found, object{"token": variables["tokens"].([]any)[0], "id": "one"})
			}
			data = object{"deviceTypesByToken": found}
		case query == preview && strings.Contains(query, "dryRun:true") && strings.Contains(query, "mode:NONE"):
			dryRuns++
			rows := variables["rows"].([]any)
			row := obj(rows[0])
			if len(rows) != 1 || len(row) != 3 || row["name"] != "private-canary" || row["deviceTypeToken"] == nil {
				t.Error("wrong preview row")
			}
			data = object{"importDevices": object{"dryRun": true, "rows": []object{{"row": 1, "token": row["token"], "outcome": outcome}}}}
		default:
			t.Error("unexpected or writable operation")
		}
		_ = json.NewEncoder(w).Encode(object{"data": data})
	}))
	defer srv.Close()
	dest := Destination{Server: strings.TrimPrefix(srv.URL, "https://"), Tenant: tenant, Email: caller, transport: srv.Client().Transport.(*http.Transport)}
	run := func(input string) Report {
		t.Helper()
		r, err := dest.Check(t.Context(), dir, strings.NewReader(input), "demo", nil)
		var out bytes.Buffer
		if err != nil || r.Write(&out, true) != nil || strings.Contains(out.String(), "private-canary") {
			t.Fatalf("unsafe or failed check: %v", err)
		}
		return r
	}
	original := run(checkInput)
	if original.Approval == "" || original.Totals["dry run"] != 1 || dryRuns != 1 || original.Moved != 0 {
		t.Fatal("expected exactly one preview")
	}
	refuse := func(r Report) {
		t.Helper()
		if r.Approval == original.Approval {
			t.Fatal("accepted changed approval binding")
		}
	}
	t.Run("TenantRecreatedUnderSameToken", func(t *testing.T) {
		defer func() { created = "2026-01-01T00:00:00Z" }()
		created = "2026-01-02T00:00:00Z"
		if r := run(checkInput); r.Approval == "" || r.Approval == original.Approval {
			t.Error("replacement tenant needs its own approval digest")
		}
		for _, created = range []string{"denied", ""} {
			r := run(checkInput)
			if !r.Blocked || r.Approval != "" || r.Totals["tenant ID only"] != 1 || r.Totals["dry run"] != 1 {
				t.Error("a tenant ID alone must block approval and explain why")
			}
		}
	})
	t.Run("TenantSwitchAfterApproval", func(t *testing.T) {
		dest.Tenant, tenant = "two", "two"
		if run(checkInput).Approval == original.Approval {
			t.Error("a different tenant reused the approval")
		}
		dest.Tenant, tenant = "one", "one"
	})
	dest.Email, caller = "other", "other"
	refuse(run(checkInput))
	dest.Email, caller = "operator", "operator"
	other := httptest.NewTLSServer(srv.Config.Handler)
	defer other.Close()
	dest.Server = strings.TrimPrefix(other.URL, "https://")
	refuse(run(checkInput))
	dest.Server = strings.TrimPrefix(srv.URL, "https://")
	grants += ",asset:read"
	refuse(run(checkInput))
	grants = "device:write,device:read"
	if run(checkInput).Approval != original.Approval {
		t.Fatal("identical review changed")
	}
	refuse(run(strings.Replace(checkInput, "demo\"", "alternate\"", 1)))
	refuse(run(strings.Replace(checkInput, ":\"demo\"}", ":\"other\"}", 1)))
	put(t, dir, device, body+" ")
	refuse(run(checkInput))
	put(t, dir, device, body)
	outcome = "EXISTS"
	if r := run(checkInput); !r.Blocked || r.Approval != "" || r.Totals["collision"] != 1 {
		t.Fatal("unowned match approved")
	}
	present = false
	before := dryRuns
	if r := run(checkInput); dryRuns != before || r.Totals["pending type"] != 1 || r.Totals["pending row"] != 1 {
		t.Fatal("missing type not deferred")
	}
	present, outcome = true, "UNKNOWN"
	if _, err := dest.Check(t.Context(), dir, strings.NewReader(checkInput), "demo", nil); err == nil {
		t.Fatal("unknown response approved")
	}
	grants = "device:read"
	if _, err := dest.Check(t.Context(), dir, strings.NewReader(checkInput), "demo", nil); err != permission {
		t.Fatal("read-only permissions accepted")
	}
	grants = "device:read,device:write"
	redirect = true
	if _, err := dest.Check(t.Context(), dir, strings.NewReader(checkInput), "demo", nil); err != unreachable || strings.Contains(err.Error(), "private-canary") {
		t.Fatal("unsafe redirect handling")
	}
}

func TestKnownLossFields(t *testing.T) {
	dir := t.TempDir()
	for kind, fields := range map[string]string{
		"NOTIFICATION_RULE":     `"additionalConfig":{},"enabled":true,"recipientsConfig":{},"templateId":{},"triggerConfig":{},"triggerType":"demo"`,
		"NOTIFICATION_TEMPLATE": `"notificationType":"demo"`,
		"DASHBOARD":             `"assignedCustomers":[{}],"image":null,"mobileHide":false,"mobileOrder":1,"resources":[]`,
	} {
		put(t, dir, strings.ToLower(kind)+"/"+fixtureID+".json", document(kind, fields))
	}
	r, err := Assess(dir, strings.NewReader(declaration))
	if err != nil || r.Totals["unknown field"] != 0 || r.Totals["notification"] != 2 || r.Totals["dashboard sharing"] != 1 {
		t.Fatal("incorrect loss accounting")
	}
}

func loginData(query, caller, tenant, grants string) object {
	var data object
	switch {
	case strings.Contains(query, "login("):
		data = object{"login": object{"identityToken": "demo"}}
	case strings.Contains(query, "selectTenant("):
		raw, _ := json.Marshal(object{"sub": caller, "email": caller, "tenant": tenant, "typ": "access", "authorities": strings.Split(grants, ",")})
		data = object{"selectTenant": object{"accessToken": "demo." + base64.RawURLEncoding.EncodeToString(raw) + ".demo", "expiresAt": "2099-01-01T00:00:00Z"}}
	case query == identity:
		data = object{"tenant": object{"token": tenant}, "me": object{"email": caller, "scope": []object{}}}
	}
	return data
}
