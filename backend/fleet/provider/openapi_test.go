// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

type contractServer struct {
	URL string
}

type contractOperation struct {
	Servers    []contractServer
	Security   *[]map[string][]string
	Permission string `json:"x-project-permission"`
	Responses  map[string]struct{}
}

type contractStore struct {
	oneInstanceStore
	permission  string
	deny        bool
	authErr     error
	adoptionErr error
	directory   *directoryFixture
}

func (s *contractStore) Placements() PlacementStore { return s.directory }

func (s *contractStore) Management(context.Context, string, string) (Management, error) {
	return Management{State: ManagementNotApproved}, nil
}

func (s *contractStore) Authorized(_ context.Context, _ string, _ Actor, permission string) (bool, error) {
	s.permission = permission
	return !s.deny, s.authErr
}

func (s *contractStore) AcceptPlan(context.Context, string, Actor, string, ResolveAreas, time.Duration) error {
	return s.adoptionErr
}

// operationAnswers are what the operation routes answer beyond the statuses this test drives: it
// has no journal, so they are off here. The operations tests drive these.
func operationAnswers(route string) []string {
	switch {
	case strings.HasSuffix(route, "/approvals"):
		return []string{"200", "400", "403", "409"}
	case strings.HasPrefix(route, "POST ") && strings.HasSuffix(route, "/operations"):
		return []string{"200", "400", "403", "409"}
	case strings.HasSuffix(route, "/cancel"), strings.HasSuffix(route, "/close"):
		return []string{"200", "403", "409"}
	case strings.HasPrefix(route, "POST ") && strings.HasSuffix(route, "/management"):
		return []string{"204", "400", "403", "409"}
	case strings.HasSuffix(route, "/preflight"):
		return []string{"200", "400"}
	case strings.Contains(route, "/operations"):
		return []string{"200"}
	}
	return nil
}

func TestOpenAPIMatchesProviderRoutes(t *testing.T) {
	var api struct {
		Servers    []contractServer
		Security   []map[string][]string
		Paths      map[string]map[string]json.RawMessage
		Components struct {
			SecuritySchemes map[string]struct {
				Type, Scheme string
				Claims       []string `json:"x-required-claims"`
			}
		}
	}
	rawAPI, err := yaml.YAMLToJSONStrict(openAPI)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(rawAPI, &api))
	require.Len(t, api.Servers, 1)
	documented := map[string]contractOperation{}
	for path, item := range api.Paths {
		for method, raw := range item {
			switch method {
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
			default:
				continue
			}
			var op contractOperation
			require.NoError(t, json.Unmarshal(raw, &op))
			servers := api.Servers
			if raw, ok := item["servers"]; ok {
				require.NoError(t, json.Unmarshal(raw, &servers))
			}
			if len(op.Servers) > 0 {
				servers = op.Servers
			}
			require.Len(t, servers, 1)
			route := strings.ToUpper(method) + " " + servers[0].URL + path
			require.NotContains(t, documented, route)
			documented[route] = op
		}
	}

	record := observedInstance(time.Now())
	store := &contractStore{oneInstanceStore: oneInstanceStore{record}}
	failure := errors.New("store or catalog unavailable")
	omitClaim := map[string]func(*auth.Claims){
		"iss": func(c *auth.Claims) { c.Issuer = "" },
		"sub": func(c *auth.Claims) { c.Subject = "" },
		"sep": func(c *auth.Claims) { c.SessionEpoch = "" },
		"sid": func(c *auth.Claims) { c.SessionID = "" },
	}
	h := &handler{store: store, maxAge: time.Minute, now: time.Now,
		verify: func(_ context.Context, token string) (Actor, error) {
			claims := identityClaims("issuer", "actor", "epoch")
			if omit := omitClaim[token]; omit != nil {
				omit(claims)
			}
			return ActorFromIdentity(claims, "issuer")
		},
		areas: func(release, profile string, extra []string) ([]string, error) {
			if release == "broken" {
				return nil, failure
			}
			return BuildCatalog(record.Spec.ImageVersion)(release, profile, extra)
		},
	}
	mux := http.NewServeMux()
	registered := map[string]bool{}
	h.registerRoutes(func(pattern string, handler func(http.ResponseWriter, *http.Request)) {
		registered[pattern] = true
		mux.HandleFunc(pattern, handler)
	})
	for route := range registered {
		if _, ok := documented[route]; !ok {
			t.Errorf("registered route %s lacks an OpenAPI operation", route)
		}
	}
	for route := range documented {
		if !registered[route] {
			t.Errorf("OpenAPI operation %s lacks a registered route", route)
		}
	}
	if t.Failed() {
		return
	}

	bearer := api.Components.SecuritySchemes["bearer"]
	require.Equal(t, "http", bearer.Type)
	require.Equal(t, "bearer", bearer.Scheme)
	binding, err := json.Marshal(record.Binding)
	require.NoError(t, err)
	adopt := `{"action":"adopt","binding":` + string(binding) + "}"
	digest := `{"digest":"` + strings.Repeat("a", 64) + `"}`
	for route, op := range documented {
		t.Run(route, func(t *testing.T) {
			method, path, _ := strings.Cut(route, " ")
			path = strings.NewReplacer("{project}", record.Project, "{id}", record.ID,
				"{operation}", "op-1", "{release}", record.Spec.ImageVersion).Replace(path)
			observed := map[string]bool{}
			request := func(token, path, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, path, strings.NewReader(body))
				if token != "" {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				observed[strconv.Itoa(w.Code)] = true
				return w
			}

			store.permission = ""
			security := api.Security
			if op.Security != nil {
				security = *op.Security
			}
			anonymous := request("", path, "")
			if anonymous.Code == http.StatusUnauthorized {
				require.Equal(t, "Bearer", anonymous.Header().Get("WWW-Authenticate"))
				require.Empty(t, store.permission, "anonymous request looked up a grant")
				require.Equal(t, []map[string][]string{{"bearer": {}}}, security)
				var rejectedWithout []string
				for claim := range omitClaim {
					if request(claim, path, "").Code == http.StatusUnauthorized {
						rejectedWithout = append(rejectedWithout, claim)
					}
				}
				require.ElementsMatch(t, bearer.Claims, rejectedWithout)
				store.deny = true
				require.Equal(t, http.StatusNotFound, request("good", path, "").Code)
				require.NotEmpty(t, store.permission)
				require.Equal(t, op.Permission, store.permission)
				store.deny = false
				store.authErr = failure
				require.Equal(t, http.StatusServiceUnavailable, request("good", path, "").Code)
				store.authErr = nil
			} else {
				require.Empty(t, security)
				require.Empty(t, op.Permission)
				require.Empty(t, store.permission)
			}

			switch {
			case strings.Contains(route, "/placements"):
				_, directory, p := placementAPI(t)
				store.directory = directory
				path = strings.Replace(path, record.ID, p.ID, 1)
				request("good", path, "")
				if method == "GET" && strings.HasSuffix(route, "/placements") {
					request("good", path+"?limit=0", "")
				}
				if strings.HasSuffix(route, "/reserve") || strings.HasSuffix(route, "/confirm") {
					body, err := json.Marshal(reservationBody(p))
					require.NoError(t, err)
					request("good", path, string(body))
					p.ID, p.Token = "new-id", "new-token"
					body, err = json.Marshal(reservationBody(p))
					require.NoError(t, err)
					previewRequest(t, mux, "POST", "/placements/reserve", reservationBody(p), 200)
					request("good", path, string(body))
				}
				if strings.HasSuffix(route, "/abandon") {
					p.ID, p.Token = "new-id", "new-token"
					previewRequest(t, mux, "POST", "/placements/reserve", reservationBody(p), 200)
					request("good", strings.Replace(path, "global-a", p.ID, 1), "")
				}
				if method == "POST" && strings.HasSuffix(route, "/placements") {
					for _, token := range []string{p.Token, "other"} {
						p.Token = token
						body, err := json.Marshal(placementBody(p))
						require.NoError(t, err)
						request("good", path, string(body))
					}
				}
			case strings.HasSuffix(route, "/instance-plans"):
				request("good", path, adopt)
				request("good", path, "")
				request("good", path, strings.Replace(adopt, "adopt", "launch", 1))
				request("good", path, strings.Replace(adopt, record.Binding.InstanceUID, "stale", 1))
				store.record.Spec.ImageVersion = "unknown"
				request("good", path, adopt)
				store.record = record
			case strings.HasSuffix(route, "/instance-adoptions"):
				request("good", path, digest)
				request("good", path, "")
				store.adoptionErr = ErrStaleBinding
				request("good", path, digest)
				store.adoptionErr = nil
			case strings.HasSuffix(route, "/profiles"):
				request("good", path, "")
				request("good", strings.Replace(path, record.Spec.ImageVersion, "unknown", 1), "")
				request("good", strings.Replace(path, record.Spec.ImageVersion, "broken", 1), "")
			case strings.Contains(route, "/usage"):
				request("good", path+"?month=2026-12", "")
				request("good", path+"?month=12", "")
			default:
				request("good", path, "")
				if method == http.MethodGet && strings.HasSuffix(route, "/instances") {
					request("good", path+"?limit=0", "")
				}
			}
			for _, status := range operationAnswers(route) {
				require.NotContains(t, observed, status)
				observed[status] = true
			}
			for status := range observed {
				require.Contains(t, op.Responses, status, "served status lacks an OpenAPI response")
			}
			for status := range op.Responses {
				require.Contains(t, observed, status, "OpenAPI response lacks a serving scenario")
			}
		})
	}
}
