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

func TestTenantCreateRefusalClearsOrKeepsTheSavedAttempt(t *testing.T) {
	refuse := func(code string) error { return &userclient.GraphQLError{Codes: []string{code}} }
	type world struct {
		answer     func(id string) error // what the create document answers
		registered func(id string) bool  // whether the registry lists the ID
		creates    int
	}
	setup := func(t *testing.T, w *world) func(args ...string) error {
		t.Helper()
		t.Setenv("HOME", t.TempDir())
		t.Setenv("USERPROFILE", os.Getenv("HOME"))
		old := tenantAdminQuery
		t.Cleanup(func() { tenantAdminQuery = old })
		var last string
		tenantAdminQuery = func(*cobra.Command, string, bool, string, string) func(context.Context, string, string, map[string]any, any) error {
			return func(_ context.Context, _, doc string, v map[string]any, out any) error {
				if doc == tenantRegistryDocument {
					if w.registered != nil && w.registered(last) {
						return json.Unmarshal(fmt.Appendf(nil, `{"tenants":[{"token":%q,"name":"Acme","enabled":true,"purgeState":"active","tier":{"token":"silver"}}]}`, last), out)
					}
					return json.Unmarshal([]byte(`{"tenants":[]}`), out)
				}
				last = v["id"].(string)
				if err := w.answer(last); err != nil {
					return err
				}
				w.creates++
				return json.Unmarshal(fmt.Appendf(nil, `{"createTenant":{"token":%q}}`, last), out)
			}
		}
		return func(args ...string) error {
			cmd := newTenantCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{"create", "--email", "ops@example.test", "--password", "test-password", "-o", "json"}, args...))
			return cmd.ExecuteContext(t.Context())
		}
	}
	fresh := []string{"--name", "Acme", "--tier", "silver"}

	t.Run("a mistyped tier on a first attempt leaves nothing to resume", func(t *testing.T) {
		w := &world{}
		bad := true
		w.answer = func(string) error {
			if bad {
				return refuse("NOT_FOUND")
			}
			return nil
		}
		run := setup(t, w)
		err := run(fresh...)
		require.ErrorContains(t, err, "no tenant was created")
		require.ErrorContains(t, err, "saved attempt removed")
		bad = false
		require.NoError(t, run(fresh...))
		require.Equal(t, 1, w.creates)
	})

	t.Run("a lost answer keeps the attempt", func(t *testing.T) {
		w := &world{answer: func(string) error { return io.EOF }}
		run := setup(t, w)
		require.ErrorContains(t, run(fresh...), "saved attempt kept")
		require.ErrorContains(t, run(fresh...), "use --resume")
	})

	t.Run("a refusal on resume clears the attempt when the ID is absent", func(t *testing.T) {
		w := &world{}
		answers := []error{io.EOF, refuse("NOT_FOUND"), nil}
		w.answer = func(string) error { e := answers[0]; answers = answers[1:]; return e }
		run := setup(t, w)
		require.ErrorContains(t, run(fresh...), "saved attempt kept")
		err := run("--resume")
		require.ErrorContains(t, err, "does not exist, so nothing was created")
		require.ErrorContains(t, err, "saved attempt removed")
		require.NoError(t, run(fresh...))
	})

	t.Run("a refusal on resume keeps the attempt when the ID exists", func(t *testing.T) {
		w := &world{registered: func(string) bool { return true }}
		answers := []error{io.EOF, refuse("NOT_FOUND")}
		w.answer = func(string) error { e := answers[0]; answers = answers[1:]; return e }
		run := setup(t, w)
		require.Error(t, run(fresh...))
		err := run("--resume")
		require.ErrorContains(t, err, "exists")
		require.ErrorContains(t, err, "saved attempt kept")
		require.ErrorContains(t, run(fresh...), "use --resume")
	})

	t.Run("a sign-in failure removes a first attempt and keeps a resumed one", func(t *testing.T) {
		w := &world{}
		answers := []error{refuse("UNAUTHENTICATED"), io.EOF, refuse("UNAUTHENTICATED")}
		w.answer = func(string) error { e := answers[0]; answers = answers[1:]; return e }
		run := setup(t, w)
		err := run(fresh...)
		require.ErrorContains(t, err, "could not sign in")
		require.ErrorContains(t, err, "saved attempt removed")
		require.ErrorContains(t, run(fresh...), "saved attempt kept")
		err = run("--resume")
		require.ErrorContains(t, err, "could not sign in")
		require.ErrorContains(t, err, "saved attempt kept")
		require.ErrorContains(t, run(fresh...), "use --resume")
	})
}
