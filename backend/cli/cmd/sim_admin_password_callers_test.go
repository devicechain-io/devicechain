// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/devicechain-io/dcctl/sim"
)

// 🔴 THE RESOLVER IS TESTED ABOVE; THIS TESTS ITS CALLERS. `sim create` and `sim destroy`
// used to read --admin-password straight off the flag, whose default was the published
// literal. The flag now has no default, so a caller that went back to reading it would
// sign in with an EMPTY password — and the loadtest gate runs `dcctl sim create` with no
// password at all, relying on the Secret. So each command is driven for real, against a
// server that records what it was sent, and must present the password the instance's
// Secret holds — read for the instance the command is about.

// freshSimCommand builds a command carrying copies of simCmd's persistent flags and sub's
// own, parsed from argv. Copied rather than shared: AddFlagSet shares each *Flag, so a
// value parsed here would stay set on the real command and leak into the next test.
func freshSimCommand(t *testing.T, sub *cobra.Command, argv ...string) *cobra.Command {
	t.Helper()
	c := &cobra.Command{Use: sub.Use, RunE: func(*cobra.Command, []string) error { return nil }}
	copyFlag := func(f *pflag.Flag) {
		if c.Flags().Lookup(f.Name) != nil {
			return
		}
		switch f.Value.Type() {
		case "string":
			c.Flags().StringP(f.Name, f.Shorthand, f.DefValue, f.Usage)
		case "bool":
			v, _ := strconv.ParseBool(f.DefValue)
			c.Flags().BoolP(f.Name, f.Shorthand, v, f.Usage)
		case "int":
			v, _ := strconv.Atoi(f.DefValue)
			c.Flags().IntP(f.Name, f.Shorthand, v, f.Usage)
		case "int64":
			v, _ := strconv.ParseInt(f.DefValue, 10, 64)
			c.Flags().Int64P(f.Name, f.Shorthand, v, f.Usage)
		default:
			t.Fatalf("flag --%s has type %s, which this helper does not copy", f.Name, f.Value.Type())
		}
	}
	simCmd.PersistentFlags().VisitAll(copyFlag)
	sub.Flags().VisitAll(copyFlag)
	if err := c.Flags().Parse(argv); err != nil {
		t.Fatal(err)
	}
	c.SetContext(context.Background())
	c.SetOut(io.Discard)
	return c
}

// aLoginRecorder is a user-management stand-in that records every request body and
// refuses them all, so the command stops at its first sign-in.
func aLoginRecorder(t *testing.T) (*httptest.Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var bodies strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies.Write(b)
		mu.Unlock()
		http.Error(w, "refused by the test", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv, func() string {
		mu.Lock()
		defer mu.Unlock()
		return bodies.String()
	}
}

func stubTheSecret(t *testing.T, password string) *[]string {
	t.Helper()
	var asked []string
	orig := readSuperuserPassword
	t.Cleanup(func() { readSuperuserPassword = orig })
	readSuperuserPassword = func(_ context.Context, kubeContext, instance string) (string, error) {
		asked = append(asked, kubeContext+"|"+instance)
		return password, nil
	}
	return &asked
}

func TestSimCreateSignsInWithTheInstancesSecret(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv(adminPasswordEnv, "")
	asked := stubTheSecret(t, "the-instances-seed")
	srv, sent := aLoginRecorder(t)

	c := freshSimCommand(t, simCreateCmd,
		"--server", strings.TrimPrefix(srv.URL, "http://"), "--instance", "acme", "--kube-context", "kind-x")
	if err := runSimCreate(c, []string{"probe"}); err == nil {
		t.Fatal("sim create succeeded against a server that refuses every request")
	}
	if len(*asked) != 1 || (*asked)[0] != "kind-x|acme" {
		t.Errorf("the Secret was read %v, want once for instance acme on kind-x", *asked)
	}
	if !strings.Contains(sent(), "the-instances-seed") {
		t.Errorf("sim create did not sign in with the password the instance's Secret holds; it sent:\n%s", sent())
	}
}

func TestSimCreateStderrOmitsEchoedCredentials(t *testing.T) {
	for name, secret := range map[string]string{
		"password":      "synthetic-sim-password",
		"OTP":           "638427",
		"recovery code": "synthetic-recovery-code",
		"bearer":        "synthetic-identity-token",
	} {
		for _, status := range []int{http.StatusBadGateway, http.StatusOK} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodOptions {
						_, _ = fmt.Fprint(w, `{"format":1,"schema":"type Query { x: String } type Mutation { createTenant(request: TenantInput): Tenant } input TenantInput { token: String name: String tierToken: String shedPriority: Int } type Tenant { token: String }"}`)
						return
					}
					var request struct {
						Query     string
						Variables map[string]any
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
					}
					var echo string
					switch {
					case strings.Contains(request.Query, "verifyMfa("):
						echo, _ = request.Variables["code"].(string)
					case strings.Contains(request.Query, "createTenant("):
						echo = "Authorization: " + r.Header.Get("Authorization")
					case name == "bearer":
						_, _ = fmt.Fprintf(w, `{"data":{"login":{"identityToken":%q,"superuser":true,"expiresAt":"2099-01-01T00:00:00Z"}}}`, secret)
						return
					case name == "OTP" || name == "recovery code":
						_, _ = fmt.Fprint(w, `{"errors":[{"message":"challenge","extensions":{"code":"MFA_CHALLENGE","challenge":"test-challenge"}}]}`)
						return
					default:
						echo, _ = request.Variables["password"].(string)
					}
					if !strings.Contains(echo, secret) {
						t.Error("the credential did not reach the test peer")
					}
					if status == http.StatusOK {
						_, _ = fmt.Fprintf(w, `{"errors":[{"message":%q,"extensions":{"code":"FORBIDDEN"}}]}`, echo)
					} else {
						http.Error(w, echo, status)
					}
				}))
				defer srv.Close()

				c := freshSimCommand(t, simCreateCmd, "--server", strings.TrimPrefix(srv.URL, "http://"),
					"--admin-password", secret, "--otp", secret)
				c.RunE = runSimCreate
				c.SilenceUsage = true
				c.SetArgs([]string{"probe"})
				var stderr bytes.Buffer
				c.SetErr(&stderr)
				err := c.Execute()
				if err == nil || stderr.Len() == 0 {
					t.Fatalf("expected a command refusal on stderr, got %v / %q", err, stderr.String())
				}
				if strings.Contains(err.Error(), secret) || strings.Contains(stderr.String(), secret) {
					t.Fatalf("credential appeared in the command error or stderr: %v / %q", err, stderr.String())
				}
				want := "returned 502"
				if status == http.StatusOK {
					want = "FORBIDDEN"
				}
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr %q did not identify the refusal as %q", stderr.String(), want)
				}
			})
		}
	}
}

func TestSimDestroySignsInWithTheSecretOfTheInstanceItsRecordNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv(adminPasswordEnv, "")
	asked := stubTheSecret(t, "the-instances-seed")
	srv, sent := aLoginRecorder(t)

	// Created on "acme"; destroyed with --instance left at its default, which names a
	// different instance.
	if err := sim.Save(&sim.Record{
		Name: "probe", Tenant: "sim-probe", InstanceId: "acme",
		Endpoints: sim.Endpoints{UserGraphQL: srv.URL + "/api/user-management/graphql"},
		AdminURL:  srv.URL + "/admin/graphql", ControlAddr: srv.URL,
	}); err != nil {
		t.Fatal(err)
	}
	c := freshSimCommand(t, simDestroyCmd, "--kube-context", "kind-x")
	if err := runSimDestroy(c, []string{"probe"}); err == nil {
		t.Fatal("sim destroy succeeded against a server that refuses every request")
	}
	if len(*asked) != 1 || (*asked)[0] != "kind-x|acme" {
		t.Errorf("the Secret was read %v, want once for the record's instance acme on kind-x", *asked)
	}
	if !strings.Contains(sent(), "the-instances-seed") {
		t.Errorf("sim destroy did not sign in with the password the instance's Secret holds; it sent:\n%s", sent())
	}
}
