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

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/intent"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// intentCommandClient answers a document the way a GraphQL server does: with the
// fields the document selects and no others. A fixture that returned its whole
// object would keep every golden green after a field was dropped from the document.
type intentCommandClient struct {
	t     *testing.T
	query func(string, map[string]any) (any, error)
}

// selection is the tree of fields a document asks for; a leaf has no children.
type selection map[string]selection

// parseSelection reads the selection set of an operation with no fragments,
// aliases or directives, which is all dcctl's intent documents use. Anything
// else fails the test rather than being answered loosely.
func parseSelection(t *testing.T, doc string) selection {
	t.Helper()
	pos := 0
	skip := func() {
		for pos < len(doc) && strings.ContainsRune(" \t\r\n,", rune(doc[pos])) {
			pos++
		}
	}
	parens := func() {
		depth := 0
		for ; pos < len(doc); pos++ {
			switch doc[pos] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					pos++
					return
				}
			}
		}
		t.Fatalf("unbalanced arguments in document: %s", doc)
	}
	name := func() string {
		start := pos
		for pos < len(doc) && (doc[pos] == '_' || doc[pos] >= '0' && doc[pos] <= '9' || doc[pos] >= 'a' && doc[pos] <= 'z' || doc[pos] >= 'A' && doc[pos] <= 'Z') {
			pos++
		}
		return doc[start:pos]
	}
	var set func() selection
	set = func() selection {
		pos++ // the opening brace
		fields := selection{}
		for {
			skip()
			if pos >= len(doc) {
				t.Fatalf("unterminated selection set in document: %s", doc)
			}
			if doc[pos] == '}' {
				pos++
				if len(fields) == 0 {
					t.Fatalf("empty selection set in document: %s", doc)
				}
				return fields
			}
			field := name()
			if field == "" {
				t.Fatalf("unsupported syntax at %q in document: %s", doc[pos:], doc)
			}
			skip()
			if pos < len(doc) && doc[pos] == '(' {
				parens()
				skip()
			}
			var children selection
			if pos < len(doc) && doc[pos] == '{' {
				children = set()
			}
			fields[field] = children
		}
	}
	// The header: operation type, name and variable definitions.
	for skip(); pos < len(doc) && doc[pos] != '{'; skip() {
		if doc[pos] == '(' {
			parens()
		} else if name() == "" {
			t.Fatalf("unsupported operation header in document: %s", doc)
		}
	}
	if pos >= len(doc) {
		t.Fatalf("document has no selection set: %s", doc)
	}
	return set()
}

// project keeps what was selected. A selected field the fixture does not hold
// fails: the fixture must be able to answer everything the document asks.
func project(t *testing.T, value any, fields selection, path string) any {
	t.Helper()
	switch v := value.(type) {
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = project(t, item, fields, path)
		}
		return out
	case map[string]any:
		if fields == nil {
			t.Fatalf("document selects %s without choosing its fields", path)
		}
		out := map[string]any{}
		for field, children := range fields {
			held, ok := v[field]
			if !ok {
				t.Fatalf("document selects %s.%s, which the fixture does not hold", path, field)
			}
			out[field] = project(t, held, children, path+"."+field)
		}
		return out
	default:
		if fields != nil && value != nil {
			t.Fatalf("document selects fields of %s, which is a scalar", path)
		}
		return value
	}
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
	var whole any
	if err := json.Unmarshal(raw, &whole); err != nil {
		return err
	}
	raw, err = json.Marshal(project(f.t, whole, parseSelection(f.t, doc), "data"))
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
		// A write names the one mutation it sends and the variables it sends with it,
		// and prints the intent the server returned, as get does.
		mutation string
		vars     map[string]any
	}{
		{name: "get", args: []string{"get", "chosen"}},
		{name: "list", args: []string{"list", "--lifecycle", "SHADOW"}, count: true},
		{name: "versions", args: []string{"versions", "chosen"}, count: true},
		{name: "create", args: []string{"create", "-f", intentFixtureFile}, mutation: "createIntent",
			vars: map[string]any{"request": map[string]any{"token": "chosen", "name": "Harbor", "description": "Quay lamps", "spec": intentFixtureSpec}}},
		{name: "edit", args: []string{"edit", "chosen", "-f", intentFixtureFile}, mutation: "replaceIntentDraft",
			vars: map[string]any{"token": "chosen", "spec": intentFixtureSpec, "expectedDraftDigest": "server-digest"}},
		{name: "publish", args: []string{"publish", "chosen"}, mutation: "publishIntent", vars: map[string]any{"token": "chosen", "draftDigest": "server-digest"}},
		{name: "rollback", args: []string{"rollback", "chosen", "--version", "2"}, mutation: "rollbackIntent", vars: map[string]any{"token": "chosen", "version": 2}},
		{name: "suspend", args: []string{"suspend", "chosen", "--note", "maintenance"}, mutation: "suspendIntent", vars: map[string]any{"token": "chosen", "note": "maintenance"}},
		{name: "resume", args: []string{"resume", "chosen"}, mutation: "resumeIntent", vars: map[string]any{"token": "chosen"}},
		{name: "retire", args: []string{"retire", "chosen"}, mutation: "retireIntent", vars: map[string]any{"token": "chosen"}},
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
	// Preview, counts and shadow reads have their own table and JSON fixtures.
	covered = append(covered, "preview", "counts", "status", "plans", "shadow-report")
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
				mutations := 0
				intentSession = func(*cobra.Command) (intent.Client, string, error) {
					return intentCommandClient{t: t, query: func(doc string, vars map[string]any) (any, error) {
						// Every field holds a value of its own, so a field the document
						// stops selecting changes the output and fails its golden.
						item := intent.Intent{Token: "chosen", Name: "Harbor", Description: ptrString("Quay lamps"), Owner: "owner", Lifecycle: "SHADOW", Epoch: 2, DraftSpec: ptrString(`{"key":"mode"}`), DraftDigest: ptrString("server-digest"), PublishedVersion: ptrInt(1), ShadowSince: ptrString("since"), SuspendCode: ptrString("MANUAL"), CreatedAt: "now", UpdatedAt: "later", StateChangedBy: ptrString("mover"), StateChangedAt: ptrString("moved")}
						if f.mutation != "" {
							// Edit and publish read the intent first; nothing else may be asked.
							if strings.HasPrefix(doc, "query ") {
								if (f.name != "edit" && f.name != "publish") || vars["token"] != "chosen" || !strings.Contains(doc, "intent(token:") {
									t.Fatalf("%s sent an unexpected read: %s", f.name, doc)
								}
								return map[string]any{"intent": item}, nil
							}
							mutations++
							if !strings.HasPrefix(doc, "mutation ") || !strings.Contains(doc, " "+f.mutation+"(") || !reflect.DeepEqual(vars, f.vars) {
								t.Fatalf("%s wiring: %v\n%s", f.name, vars, doc)
							}
							return map[string]any{f.mutation: item}, nil
						}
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
				name := f.name
				if f.mutation != "" {
					// One mutation, and the intent it returned printed as get prints one.
					name = "get"
					if mutations != 1 {
						t.Fatalf("%s sent %d mutations", f.name, mutations)
					}
				}
				golden, err := os.ReadFile(filepath.Join("testdata", "intent", name+"."+format))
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

var intentFixtureFile = filepath.Join("testdata", "intent", "intent.yaml")

// intentFixtureSpec is the spec of intentFixtureFile as it is sent.
const intentFixtureSpec = `{"ceiling":{"maxDevices":100},"class":"OPTIMIZATION","point":{"configKey":"mode"},"reconcile":{"maxActuationsPerDevicePerDay":4,"maxLinesPerReconcile":50,"minIntervalSeconds":300},"target":{"groupToken":"quay","groupVersion":3},"value":{"value":"eco","valueType":"STRING"}}`

// A file that cannot be sent is refused before signing in, and so is a command
// missing what it needs: nothing reaches the instance.
func TestIntentWriteRefusesBeforeSession(t *testing.T) {
	old := intentSession
	t.Cleanup(func() { intentSession = old })
	calls := 0
	intentSession = func(*cobra.Command) (intent.Client, string, error) {
		calls++
		return nil, "", fmt.Errorf("SCOPED_MEMBER_REFUSED")
	}
	valid, err := os.ReadFile(intentFixtureFile)
	if err != nil {
		t.Fatal(err)
	}
	write := func(old, new string) string {
		t.Helper()
		if !strings.Contains(string(valid), old) {
			t.Fatalf("fixture does not hold %q", old)
		}
		path := filepath.Join(t.TempDir(), "intent.yaml")
		if err := os.WriteFile(path, []byte(strings.Replace(string(valid), old, new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	unknownKey := write("kind: Intent\n", "kind: Intent\nowner: someone\n")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"create", "-f", unknownKey}, `unknown key "owner"`},
		{[]string{"edit", "chosen", "-f", unknownKey}, `unknown key "owner"`},
		{[]string{"create", "-f", write("kind: Intent", "kind: Device")}, `kind is "Device"`},
		{[]string{"create", "-f", write("v1alpha1", "v1")}, `apiVersion is "automation.devicechain.io/v1"`},
		{[]string{"create", "-f", write("  class: OPTIMIZATION\n", "  class: OPTIMIZATION\n  priority: 1\n")}, "invalid intent spec"},
		{[]string{"create", "-f", filepath.Join(t.TempDir(), "absent.yaml")}, "absent.yaml"},
		{[]string{"create"}, `"file" not set`},
		{[]string{"create", "chosen", "-f", intentFixtureFile}, "unknown command"},
		{[]string{"edit", "-f", intentFixtureFile}, "accepts 1 arg"},
		{[]string{"edit", "chosen"}, `"file" not set`},
		{[]string{"rollback", "chosen"}, `"version" not set`},
		{[]string{"publish"}, "accepts 1 arg"},
		{[]string{"suspend"}, "accepts 1 arg"},
		{[]string{"resume", "a", "b"}, "accepts 1 arg"},
		{[]string{"retire"}, "accepts 1 arg"},
		{[]string{"retire", "chosen", "-o", "csv"}, "unknown output format"},
	} {
		out, err := executeIntent(t, tc.args...)
		if err == nil || out != "" || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v: want %q, got %q / %v", tc.args, tc.want, out, err)
		}
	}
	// A stream the YAML parser splits into more than one document is refused whole, however
	// the boundary is written: read as one, the second intent would be dropped while
	// the first was created or edited.
	other := strings.Replace(string(valid), "token: chosen", "token: other", 1)
	if other == string(valid) {
		t.Fatal("fixture token not found")
	}
	for name, tc := range map[string]struct{ raw, want string }{
		"marker then tab":           {string(valid) + "---\t\n" + other, "holds 2 documents"},
		"CR-only line breaks":       {strings.ReplaceAll(string(valid)+"---\n"+other, "\n", "\r"), "holds 2 documents"},
		"CRLF line breaks":          {strings.ReplaceAll(string(valid)+"---\n"+other, "\n", "\r\n"), "holds 2 documents"},
		"document end then another": {string(valid) + "...\n" + other, "did not find expected <document start>"},
	} {
		path := filepath.Join(t.TempDir(), "intent.yaml")
		if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"create", "-f", path}, {"edit", "chosen", "-f", path}} {
			out, err := executeIntent(t, args...)
			if err == nil || out != "" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s %v: want %q, got %q / %v", name, args[0], tc.want, out, err)
			}
		}
	}
	if calls != 0 {
		t.Fatalf("a refused command signed in %d times", calls)
	}
	out, err := executeIntent(t, "create", "-f", intentFixtureFile)
	if out != "" || err == nil || err.Error() != "SCOPED_MEMBER_REFUSED" || calls != 1 {
		t.Fatalf("refusal changed: %s %v", out, err)
	}
}

// A refusal is the command's whole answer: the recognized code and fixed text as the error,
// nothing on stdout, and for a CONFLICT no second attempt.
func TestIntentWriteRefusalIsPrintedOnce(t *testing.T) {
	old := intentSession
	t.Cleanup(func() { intentSession = old })
	for _, tc := range []struct {
		code string
		args []string
	}{
		{"CONFLICT", []string{"edit", "chosen", "-f", intentFixtureFile}},
		{"CONFLICT", []string{"create", "-f", intentFixtureFile}},
		{"DEPENDENCY_UNAVAILABLE", []string{"publish", "chosen"}},
		{"DEPENDENCY_UNAVAILABLE", []string{"rollback", "chosen", "--version", "1"}},
		{"NOT_IN_STATE", []string{"suspend", "chosen"}},
		{"BOUNDARY_NOT_HELD", []string{"resume", "chosen"}},
		{"AGENT_NOT_PERMITTED", []string{"retire", "chosen"}},
	} {
		t.Run(tc.code+"/"+tc.args[0], func(t *testing.T) {
			mutations := 0
			intentSession = func(*cobra.Command) (intent.Client, string, error) {
				return intentCommandClient{t: t, query: func(doc string, vars map[string]any) (any, error) {
					if strings.HasPrefix(doc, "query ") {
						return map[string]any{"intent": intent.Intent{Token: "chosen", Name: "Harbor", Description: ptrString("Quay lamps"), DraftDigest: ptrString("server-digest")}}, nil
					}
					mutations++
					return nil, &userclient.GraphQLError{URL: "automation", Messages: []string{"the server's own words"}, Codes: []string{tc.code}}
				}}, "automation", nil
			}
			out, err := executeIntent(t, tc.args...)
			if out != "" || err == nil || !strings.HasPrefix(err.Error(), tc.code+": ") || strings.Contains(err.Error(), "the server's own words") {
				t.Fatalf("expected a safe coded refusal: %q / %v", out, err)
			}
			if mutations != 1 {
				t.Fatalf("%d mutations sent for one refusal", mutations)
			}
		})
	}
}

// Publish names the digest the caller read when given one, and never reads to replace it.
func TestIntentPublishDraftDigest(t *testing.T) {
	old := intentSession
	t.Cleanup(func() { intentSession = old })
	var sent map[string]any
	draft := ptrString("server-digest")
	intentSession = func(*cobra.Command) (intent.Client, string, error) {
		return intentCommandClient{t: t, query: func(doc string, vars map[string]any) (any, error) {
			if strings.HasPrefix(doc, "query ") {
				if sent != nil {
					t.Fatal("read after the mutation")
				}
				return map[string]any{"intent": intent.Intent{Token: "chosen", DraftDigest: draft}}, nil
			}
			sent = vars
			return map[string]any{"publishIntent": intent.Intent{Token: "chosen", Lifecycle: "SHADOW"}}, nil
		}}, "automation", nil
	}
	if _, err := executeIntent(t, "publish", "chosen", "--draft-digest", "the-digest-i-read"); err != nil || sent["draftDigest"] != "the-digest-i-read" {
		t.Fatalf("named digest not sent: %v %v", sent, err)
	}
	sent, draft = nil, nil
	out, err := executeIntent(t, "publish", "chosen")
	if out != "" || err == nil || !strings.Contains(err.Error(), "no draft digest") || sent != nil {
		t.Fatalf("publish with no draft digest: %q %v %v", out, err, sent)
	}
}
