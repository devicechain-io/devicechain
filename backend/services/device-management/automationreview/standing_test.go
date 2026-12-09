// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package automationreview

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

func TestPrincipalStanding(t *testing.T) {
	for _, tc := range []struct {
		name, body     string
		bad, transport bool
	}{
		{"happy", `{"data":{"principalStanding":[{"principal":"a@x","qualifies":true}]}}`, false, false},
		{"graphql", `{"errors":[{"message":"unknown field"}]}`, true, false},
		{"missing", `{"data":{"principalStanding":[]}}`, true, false},
		{"duplicate", `{"data":{"principalStanding":[{"principal":"a@x","qualifies":true},{"principal":"a@x","qualifies":false}]}}`, true, false},
		{"null qualifies", `{"data":{"principalStanding":[{"principal":"a@x","qualifies":null}]}}`, true, false},
		{"transport", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request auth.ServiceTokenRequest
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []string{string(auth.TenantRead)}, request.Authorities)
				_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service-token", ExpiresAt: 1 << 40})
			}))
			defer mint.Close()
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "acme", r.Header.Get(auth.ServiceTenantHeader))
				var request struct {
					Query     string
					Variables struct{ Principals, Authorities []string }
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []string{"a@x"}, request.Variables.Principals)
				require.Equal(t, []string{"device:write", "event:read"}, request.Variables.Authorities)
				require.Contains(t, request.Query, "principalStanding")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer endpoint.Close()
			if tc.transport {
				endpoint.Close()
			}
			host, portText, err := net.SplitHostPort(mint.Listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			client := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)}, "secret", "device-management", []string{string(auth.TenantRead)})
			result, err := NewStandingClient(client, endpoint.URL).PrincipalStanding(core.WithTenant(context.Background(), "acme"), []string{"a@x"}, []string{"device:write", "event:read"})
			if tc.bad {
				require.Error(t, err)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, map[string]bool{"a@x": true}, result)
			}
		})
	}
}

func TestPrincipalSessionStanding(t *testing.T) {
	asked := []model.PrincipalSession{{Principal: "a@x", Sid: "s-1"}, {Principal: "a@x", Sid: "s-2"}}
	for _, tc := range []struct {
		name, body     string
		bad, transport bool
	}{
		{"happy", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true},{"principal":"a@x","sid":"s-2","qualifies":false}]}}`, false, false},
		{"graphql", `{"errors":[{"message":"unknown field"}]}`, true, false},
		{"missing", `{"data":{"principalSessionStanding":[]}}`, true, false},
		{"incomplete", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true}]}}`, true, false},
		{"unasked sid", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true},{"principal":"a@x","sid":"s-3","qualifies":true}]}}`, true, false},
		{"duplicate", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true},{"principal":"a@x","sid":"s-1","qualifies":false}]}}`, true, false},
		{"null qualifies", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":null},{"principal":"a@x","sid":"s-2","qualifies":false}]}}`, true, false},
		{"transport", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request auth.ServiceTokenRequest
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []string{string(auth.TenantRead)}, request.Authorities)
				_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service-token", ExpiresAt: 1 << 40})
			}))
			defer mint.Close()
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "acme", r.Header.Get(auth.ServiceTenantHeader))
				var request struct {
					Query     string
					Variables struct {
						Sessions    []struct{ Principal, Sid string }
						Authorities []string
					}
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []struct{ Principal, Sid string }{{"a@x", "s-1"}, {"a@x", "s-2"}}, request.Variables.Sessions)
				require.Equal(t, []string{"device:read", "fleet:export-evidence"}, request.Variables.Authorities)
				require.Contains(t, request.Query, "principalSessionStanding(")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer endpoint.Close()
			if tc.transport {
				endpoint.Close()
			}
			host, portText, err := net.SplitHostPort(mint.Listener.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portText)
			require.NoError(t, err)
			client := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)}, "secret", "device-management", []string{string(auth.TenantRead)})
			result, err := NewStandingClient(client, endpoint.URL).PrincipalSessionStanding(core.WithTenant(context.Background(), "acme"), asked, []string{"device:read", "fleet:export-evidence"})
			if tc.bad {
				require.Error(t, err)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, map[model.PrincipalSession]bool{asked[0]: true, asked[1]: false}, result)
			}
		})
	}
}

// The approval-side question: the sign-in's standing with the incarnation user-management names.
func TestApproverIncarnation(t *testing.T) {
	inc := "inc1.abc"
	for _, tc := range []struct {
		name, body, want string
		bad, transport   bool
	}{
		{"qualifies", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true,"incarnation":"` + inc + `"}]}}`, inc, false, false},
		{"does not qualify", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":false,"incarnation":null}]}}`, "", false, false},
		// A user-management that does not serve the field (older than this release) refuses the document.
		{"field not served", `{"errors":[{"message":"Cannot query field \"incarnation\" on type \"PrincipalSessionStanding\"."}]}`, "", true, false},
		{"qualifies without an incarnation", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true,"incarnation":null}]}}`, "", true, false},
		{"incarnation without qualifying", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":false,"incarnation":"` + inc + `"}]}}`, "", true, false},
		{"another sign-in", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-2","qualifies":true,"incarnation":"` + inc + `"}]}}`, "", true, false},
		{"two answers", `{"data":{"principalSessionStanding":[{"principal":"a@x","sid":"s-1","qualifies":true,"incarnation":"` + inc + `"},{"principal":"a@x","sid":"s-1","qualifies":true,"incarnation":"` + inc + `"}]}}`, "", true, false},
		{"missing", `{"data":{"principalSessionStanding":[]}}`, "", true, false},
		{"transport", "", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Query     string
					Variables struct {
						Sessions    []struct{ Principal, Sid string }
						Authorities []string
					}
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []struct{ Principal, Sid string }{{"a@x", "s-1"}}, request.Variables.Sessions)
				require.Equal(t, []string{"device:write", "event:read"}, request.Variables.Authorities)
				require.Contains(t, request.Query, "incarnation")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer endpoint.Close()
			if tc.transport {
				endpoint.Close()
			}
			got, err := NewStandingClient(standingTestClient(t), endpoint.URL).ApproverIncarnation(core.WithTenant(context.Background(), "acme"),
				model.PrincipalSession{Principal: "a@x", Sid: "s-1"}, []string{"device:write", "event:read"})
			if tc.bad {
				require.Error(t, err)
				require.Empty(t, got)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
		})
	}
}

func TestPrincipalIncarnationStanding(t *testing.T) {
	asked := []model.PrincipalIncarnation{{Principal: "a@x", Incarnation: "inc1.a"}, {Principal: "b@x", Incarnation: "inc1.b"}}
	for _, tc := range []struct {
		name, body     string
		bad, transport bool
	}{
		{"happy", `{"data":{"principalIncarnationStanding":[{"principal":"a@x","incarnation":"inc1.a","qualifies":true},{"principal":"b@x","incarnation":"inc1.b","qualifies":false}]}}`, false, false},
		{"graphql", `{"errors":[{"message":"unknown field"}]}`, true, false},
		{"missing", `{"data":{"principalIncarnationStanding":[]}}`, true, false},
		{"incomplete", `{"data":{"principalIncarnationStanding":[{"principal":"a@x","incarnation":"inc1.a","qualifies":true}]}}`, true, false},
		{"unasked incarnation", `{"data":{"principalIncarnationStanding":[{"principal":"a@x","incarnation":"inc1.a","qualifies":true},{"principal":"b@x","incarnation":"inc1.x","qualifies":true}]}}`, true, false},
		{"duplicate", `{"data":{"principalIncarnationStanding":[{"principal":"a@x","incarnation":"inc1.a","qualifies":true},{"principal":"a@x","incarnation":"inc1.a","qualifies":true}]}}`, true, false},
		{"null qualifies", `{"data":{"principalIncarnationStanding":[{"principal":"a@x","incarnation":"inc1.a","qualifies":null},{"principal":"b@x","incarnation":"inc1.b","qualifies":false}]}}`, true, false},
		{"transport", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Query     string
					Variables struct {
						Incarnations []struct{ Principal, Incarnation string }
						Authorities  []string
					}
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
				require.Equal(t, []struct{ Principal, Incarnation string }{{"a@x", "inc1.a"}, {"b@x", "inc1.b"}}, request.Variables.Incarnations)
				require.Equal(t, []string{"device:write", "event:read"}, request.Variables.Authorities)
				require.Contains(t, request.Query, "principalIncarnationStanding(")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer endpoint.Close()
			if tc.transport {
				endpoint.Close()
			}
			result, err := NewStandingClient(standingTestClient(t), endpoint.URL).PrincipalIncarnationStanding(core.WithTenant(context.Background(), "acme"), asked, []string{"device:write", "event:read"})
			if tc.bad {
				require.Error(t, err)
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, map[model.PrincipalIncarnation]bool{asked[0]: true, asked[1]: false}, result)
			}
		})
	}
}

// standingTestClient is a user-management client whose service-token mint always answers.
func standingTestClient(t *testing.T) *svcclient.Client {
	t.Helper()
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service-token", ExpiresAt: 1 << 40})
	}))
	t.Cleanup(mint.Close)
	host, portText, err := net.SplitHostPort(mint.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)}, "secret", "device-management", []string{string(auth.TenantRead)})
}
