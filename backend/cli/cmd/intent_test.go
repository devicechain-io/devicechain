// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/intent"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type intentCommandClient struct {
	query func(string, map[string]any) (any, error)
}

func (f intentCommandClient) Probe(context.Context, string, string, map[string]any) (intent.Support, error) {
	return intent.Supported, nil
}
func (f intentCommandClient) Query(_ context.Context, _ string, doc string, vars map[string]any, out any) error {
	value, err := f.query(doc, vars)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func executeIntent(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "dcctl", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(newIntentCommand())
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"intent"}, args...))
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

// Exact tree equality prevents a new count-printing command from escaping the
// fixture matrix. Every declared count fixture must actually print a nonzero count.
func TestIntentCommandFixtures(t *testing.T) {
	fixtures := []struct {
		name  string
		args  []string
		count bool
	}{
		{"get", []string{"get", "chosen"}, false},
		{"list", []string{"list", "--lifecycle", "SHADOW"}, true},
		{"versions", []string{"versions", "chosen"}, true},
	}
	parent, _, err := rootCmd.Find([]string{"intent"})
	if err != nil || parent.Name() != "intent" {
		t.Fatal("intent command missing")
	}
	var discovered, covered []string
	walkCommands(parent, func(c *cobra.Command) {
		if c == parent || c.Name() == "help" || c.Name() == "completion" {
			return
		}
		discovered = append(discovered, strings.TrimPrefix(c.CommandPath(), parent.CommandPath()+" "))
		if !strings.HasPrefix(c.Short, "Preview.") || !strings.HasPrefix(c.Long, "Preview.") {
			t.Errorf("non-Preview %s", c.Name())
		}
		check := func(f *pflag.Flag) {
			if !strings.HasPrefix(f.Usage, "Preview.") {
				t.Errorf("%s --%s missing Preview", c.Name(), f.Name)
			}
		}
		c.Flags().VisitAll(check)
		c.InheritedFlags().VisitAll(check)
	})
	for _, f := range fixtures {
		covered = append(covered, f.name)
	}
	sort.Strings(discovered)
	sort.Strings(covered)
	if !reflect.DeepEqual(discovered, covered) {
		t.Fatalf("intent tree %v != fixtures %v", discovered, covered)
	}
	previous := intentSession
	t.Cleanup(func() { intentSession = previous })
	countFixtures := 0
	for _, f := range fixtures {
		if f.count {
			countFixtures++
		}
		for _, format := range []string{"table", "json"} {
			t.Run(f.name+"/"+format, func(t *testing.T) {
				intentSession = func(*cobra.Command) (intent.Client, string, error) {
					return intentCommandClient{query: func(doc string, vars map[string]any) (any, error) {
						item := intent.Intent{Token: "chosen", Name: "Harbor", Owner: "owner", Lifecycle: "SHADOW", Epoch: 2, DraftSpec: ptrString(`{"key":"mode"}`), DraftDigest: ptrString("server-digest"), PublishedVersion: ptrInt(1), CreatedAt: "now", UpdatedAt: "later"}
						switch f.name {
						case "get":
							if vars["token"] != "chosen" || !strings.Contains(doc, "intent(token:") {
								t.Fatal("get wiring")
							}
							return map[string]any{"intent": item}, nil
						case "list":
							if vars["criteria"].(map[string]any)["lifecycle"] != "SHADOW" {
								t.Fatal("lifecycle flag dropped")
							}
							return map[string]any{"intents": map[string]any{"results": []intent.Intent{item}, "pagination": map[string]int{"pageStart": 1, "pageEnd": 1, "totalRecords": 1}}}, nil
						case "versions":
							if vars["token"] != "chosen" || !strings.Contains(doc, "intentVersions(") {
								t.Fatal("versions wiring")
							}
							return map[string]any{"intentVersions": map[string]any{"results": []intent.Version{{Version: 1, Spec: `{"key":"mode"}`, SpecDigest: "published-digest", CompilerBuild: "compiler", PublishedBy: "publisher", CreatedAt: "now"}}, "pagination": map[string]int{"pageStart": 1, "pageEnd": 1, "totalRecords": 1}}}, nil
						}
						return nil, fmt.Errorf("uncovered fixture")
					}}, "automation", nil
				}
				output, err := executeIntent(t, append(append([]string{}, f.args...), "-o", format)...)
				if err != nil {
					t.Fatal(err)
				}
				golden, err := os.ReadFile(filepath.Join("testdata", "intent", f.name+"."+format))
				if err != nil {
					t.Fatal(err)
				}
				if output != string(golden) {
					t.Fatalf("golden mismatch\ngot: %s\nwant: %s", output, golden)
				}
				if f.count {
					if format == "table" && (!strings.Contains(output, "totalRecords: 1\n") || !strings.HasSuffix(output, "Counts are from the desired record, not from device reports.\n")) {
						t.Fatal("count fixture lacks count or basis")
					}
					if format == "json" {
						var v struct {
							TotalRecords int
							CountBasis   string
						}
						if json.Unmarshal([]byte(output), &v) != nil || v.TotalRecords != 1 || v.CountBasis != "desired-record" {
							t.Fatal("JSON count fixture lacks count or basis")
						}
					}
				}
			})
		}
	}
	if countFixtures == 0 {
		t.Fatal("no positive count fixtures")
	}
}

func ptrString(s string) *string { return &s }
func ptrInt(n int) *int          { return &n }

func TestIntentReadRefusesBeforeOutput(t *testing.T) {
	old := intentSession
	t.Cleanup(func() { intentSession = old })
	calls := 0
	intentSession = func(*cobra.Command) (intent.Client, string, error) {
		calls++
		return nil, "", fmt.Errorf("SCOPED_MEMBER_REFUSED")
	}
	for _, args := range [][]string{{"get"}, {"get", "a", "b"}, {"list", "extra"}, {"versions"}, {"list", "-o", "csv"}} {
		out, err := executeIntent(t, args...)
		if err == nil || out != "" {
			t.Fatalf("invalid command succeeded: %v %s %v", args, out, err)
		}
	}
	if calls != 0 {
		t.Fatal("invalid command authenticated")
	}
	out, err := executeIntent(t, "get", "chosen")
	if out != "" || err == nil || err.Error() != "SCOPED_MEMBER_REFUSED" {
		t.Fatalf("refusal changed: %s %v", out, err)
	}
}

func TestIntentEndpoint(t *testing.T) {
	parent := newIntentCommand()
	c, _, err := parent.Find([]string{"get"})
	if err != nil {
		t.Fatal(err)
	}
	c.InheritedFlags()
	if err := c.ParseFlags([]string{"--server", "example.invalid", "--tls", "--tenant", "tenant", "--email", "fixture", "--password", "fixture"}); err != nil {
		t.Fatal(err)
	}
	client, endpoint, err := newIntentSession(c)
	if err != nil || client == nil || endpoint != "https://example.invalid/api/automation/graphql" {
		t.Fatalf("wrong endpoint %s %v", endpoint, err)
	}
}
