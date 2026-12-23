// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestTenantCreateRecovery(t *testing.T) {
	for _, scenario := range []string{"lost", "restart", "retired", "conflict"} {
		t.Run(scenario, func(t *testing.T) {
			const name = "Acme Manufacturing"
			id, creates := "", 0
			refuse := func(code string) error { return &userclient.GraphQLError{Codes: []string{code}} }
			out := new(bytes.Buffer)
			run := func(args ...string) error {
				out.Reset()
				cmd := newTenantCommand()
				cmd.SetOut(out)
				cmd.SetErr(io.Discard)
				cmd.SetArgs(append([]string{"create", "--email", "ops@example.test", "--password", "test-password", "-o", "json"}, args...))
				return cmd.ExecuteContext(t.Context())
			}
			old := tenantAdminQuery
			t.Cleanup(func() { tenantAdminQuery = old })
			tenantAdminQuery = func(*cobra.Command, string, bool, string, string) func(context.Context, string, string, map[string]any, any) error {
				return func(_ context.Context, _, doc string, v map[string]any, out any) error {
					if os.Getenv("DC_TEST_TENANT_RESTART") == "1" {
						os.Exit(23)
					}
					if doc == tenantRegistryDocument {
						token, display := id, name
						if scenario == "conflict" {
							token, display = "existing", "Different tenant"
						}
						return json.Unmarshal(fmt.Appendf(nil, `{"tenants":[{"token":%q,"name":%q,"enabled":true,"purgeState":"active","tier":{"token":"silver"}}]}`, token, display), out)
					}
					switch {
					case scenario == "retired":
						return refuse("TENANT_DELETED")
					case scenario == "conflict", v["id"] == id:
						return refuse("CONFLICT")
					}
					id, creates = v["id"].(string), creates+1
					if scenario != "restart" {
						return io.EOF
					}
					return json.Unmarshal(fmt.Appendf(nil, `{"createTenant":{"token":%q}}`, id), out)
				}
			}
			fresh := []string{"--name", " " + name + " ", "--tier", "silver"}
			if os.Getenv("DC_TEST_TENANT_RESTART") == "1" {
				t.Fatal(run(fresh...))
			}
			t.Setenv("HOME", t.TempDir())
			t.Setenv("USERPROFILE", os.Getenv("HOME"))
			if scenario == "restart" {
				child := dctest.Subprocess(t.Context(), t)
				child.Env = append(os.Environ(), "DC_TEST_TENANT_RESTART=1")
				log, err := child.CombinedOutput()
				require.ErrorContains(t, err, "exit status 23", "%s", log)
			} else {
				if scenario == "retired" || scenario == "conflict" {
					fresh = append(fresh, "--id", "existing")
				}
				err := run(fresh...)
				if scenario == "retired" {
					require.ErrorContains(t, err, "TENANT_DELETED")
					require.ErrorContains(t, err, "permanently reserved")
					return
				}
				require.ErrorContains(t, err, "unresolved")
			}
			err := run("--resume")
			if scenario == "conflict" {
				require.ErrorContains(t, err, "unresolved")
				require.Empty(t, out.String())
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, creates)
			require.JSONEq(t, fmt.Sprintf(`{"id":%q,"name":%q,"tier":"silver"}`, id, name), out.String())
		})
	}
}
