// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	coreintent "github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/userclient"
	graphql "github.com/graph-gophers/graphql-go"
)

const validFile = `# One intent per file.
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps
spec:
  target:
    groupToken: quay
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
`

// validSpec is what validFile's spec is sent as.
const validSpec = `{"ceiling":{"maxDevices":100},"class":"OPTIMIZATION","point":{"configKey":"mode"},"reconcile":{"maxActuationsPerDevicePerDay":4,"maxLinesPerReconcile":50,"minIntervalSeconds":300},"target":{"groupToken":"quay","groupVersion":3},"value":{"value":"eco","valueType":"STRING"}}`

func TestDecodeFileAcceptsYAMLAndJSON(t *testing.T) {
	file, err := DecodeFile([]byte(validFile))
	if err != nil {
		t.Fatal(err)
	}
	if file.Token != "harbor-mode" || file.Name != "Harbor mode" || file.Description == nil || *file.Description != "Quay lamps" || file.Spec != validSpec {
		t.Fatalf("decoded wrongly: %+v", file)
	}
	// What is sent is what the platform's parser accepts, and nothing was defaulted
	// or dropped on the way: the server, not dcctl, normalizes the spec.
	if _, err := coreintent.Parse([]byte(file.Spec)); err != nil {
		t.Fatal(err)
	}
	asJSON := `{"apiVersion":"automation.devicechain.io/v1alpha1","kind":"Intent","metadata":{"token":"harbor-mode","name":"Harbor mode"},"spec":` + validSpec + `}`
	file, err = DecodeFile([]byte(asJSON))
	if err != nil || file.Description != nil || file.Spec != validSpec {
		t.Fatalf("JSON file: %+v %v", file, err)
	}
}

// Each case changes one thing in a file that is otherwise accepted, so the refusal
// is that change's and no other's.
func TestDecodeFileRefuses(t *testing.T) {
	for _, tc := range []struct{ name, old, new, want string }{
		{"unknown top-level key", "kind: Intent\n", "kind: Intent\nowner: someone\n", `unknown key "owner"`},
		{"unknown metadata key", "  name: Harbor mode\n", "  name: Harbor mode\n  labels: none\n", `metadata has unknown key "labels"`},
		{"unknown spec key", "  class: OPTIMIZATION\n", "  class: OPTIMIZATION\n  priority: 1\n", "spec: invalid intent spec"},
		{"key differing only in case", "kind: Intent\n", "Kind: Intent\n", `missing "kind"`},
		{"metadata key differing only in case", "  token: harbor-mode\n", "  Token: harbor-mode\n", `metadata is missing "token"`},
		{"wrong kind", "kind: Intent\n", "kind: Device\n", `kind is "Device"`},
		{"wrong apiVersion", "automation.devicechain.io/v1alpha1", "automation.devicechain.io/v1", `apiVersion is "automation.devicechain.io/v1"`},
		{"missing apiVersion", "apiVersion: automation.devicechain.io/v1alpha1\n", "", `missing "apiVersion"`},
		{"missing spec key", "  class: OPTIMIZATION\n", "", "spec: invalid intent spec"},
		{"duplicate key", "kind: Intent\n", "kind: Intent\nkind: Intent\n", "not valid"},
		{"duplicate spec key", "  class: OPTIMIZATION\n", "  class: OPTIMIZATION\n  class: SCHEDULE\n", "not valid"},
		{"second document", "    maxActuationsPerDevicePerDay: 4\n", "    maxActuationsPerDevicePerDay: 4\n---\napiVersion: automation.devicechain.io/v1alpha1\n", "holds 2 documents"},
		{"null description", "description: Quay lamps", "description: null", "metadata.description must be a string"},
		{"numeric name", "name: Harbor mode", "name: 7", "metadata.name must be a string"},
		{"empty token", "token: harbor-mode", `token: ""`, "must not be empty"},
		{"metadata not a mapping", "metadata:\n  token: harbor-mode\n  name: Harbor mode\n  description: Quay lamps\n", "metadata: harbor-mode\n", "metadata must be a mapping"},
		{"value of the wrong type", "value: eco", "value: 40", "spec: invalid intent spec"},
		{"above the authoring ceiling", "maxDevices: 100", "maxDevices: 10001", "ceiling.maxDevices must be between 1 and 10000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(validFile, tc.old) {
				t.Fatalf("fixture does not hold %q", tc.old)
			}
			file, err := DecodeFile([]byte(strings.Replace(validFile, tc.old, tc.new, 1)))
			if err == nil || file != nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %+v / %v", tc.want, file, err)
			}
		})
	}
	if _, err := DecodeFile([]byte(validFile + strings.Repeat("#", MaxFileBytes))); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversize file accepted: %v", err)
	}
	// A leading document marker opens the one document; it is not a second. Nor is a
	// closing "..." with nothing after it, and CRLF line breaks are one document too.
	for _, accepted := range []string{"---\n" + validFile, validFile + "...\n", strings.ReplaceAll(validFile, "\n", "\r\n")} {
		if _, err := DecodeFile([]byte(accepted)); err != nil {
			t.Fatalf("%q: %v", accepted, err)
		}
	}
}

// otherValidFile is a second intent, valid on its own, so a stream holding both is
// refused for holding two and for no other reason.
var otherValidFile = strings.Replace(validFile, "token: harbor-mode", "token: other-mode", 1)

// multiDocumentFiles are streams that hold more than the one intent, however the
// boundary is written. Read as one document, each would have its second intent
// dropped while the first was sent. The parser splits most into documents; a bare
// document after a "..." end marker it refuses outright, which is a refusal too.
var multiDocumentFiles = map[string]struct{ raw, want string }{
	"marker then LF":                   {validFile + "---\n" + otherValidFile, "holds 2 documents; one intent per file"},
	"marker then tab":                  {validFile + "---\t\n" + otherValidFile, "holds 2 documents; one intent per file"},
	"marker then tab and comment":      {validFile + "---\t# next\n" + otherValidFile, "holds 2 documents; one intent per file"},
	"CR-only line breaks":              {strings.ReplaceAll(validFile+"---\n"+otherValidFile, "\n", "\r"), "holds 2 documents; one intent per file"},
	"CRLF line breaks":                 {strings.ReplaceAll(validFile+"---\n"+otherValidFile, "\n", "\r\n"), "holds 2 documents; one intent per file"},
	"document end then another":        {validFile + "...\n" + otherValidFile, "intent file is not valid: yaml: line 25: did not find expected <document start>"},
	"document end then marker":         {validFile + "...\n---\n" + otherValidFile, "holds 2 documents; one intent per file"},
	"trailing marker, empty document":  {validFile + "---\n", "holds 2 documents; one intent per file"},
	"empty document before the intent": {"---\n---\n" + validFile, "holds 2 documents; one intent per file"},
}

func TestDecodeFileRefusesAnythingButOneDocument(t *testing.T) {
	// Each stream's first document is accepted on its own, so the refusal below is
	// the stream's and no other's.
	if _, err := DecodeFile([]byte(otherValidFile)); err != nil {
		t.Fatal(err)
	}
	for name, tc := range multiDocumentFiles {
		t.Run(name, func(t *testing.T) {
			file, err := DecodeFile([]byte(tc.raw))
			if err == nil || file != nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %+v / %v", tc.want, file, err)
			}
		})
	}
	for name, raw := range map[string]string{"empty": "", "comments only": "# nothing\n", "marker only": "---\n", "null": "~\n"} {
		t.Run(name, func(t *testing.T) {
			file, err := DecodeFile([]byte(raw))
			if err == nil || file != nil || !strings.Contains(err.Error(), "holds no intent") {
				t.Fatalf("want a no-intent refusal, got %+v / %v", file, err)
			}
		})
	}
}

// writeFake answers each document on its own, so a read can succeed where the
// mutation after it is refused, and counts what was dispatched.
type writeFake struct {
	t         *testing.T
	schema    *graphql.Schema
	current   *Intent
	refuse    error
	reads     int
	mutations []map[string]any
	documents []string
}

func newWriteFake(t *testing.T) *writeFake {
	t.Helper()
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := graphql.ParseSchema(string(raw), nil, graphql.UseStringDescriptions())
	if err != nil {
		t.Fatal(err)
	}
	digest, name, description := "server-digest", "Harbor mode", "Quay lamps"
	return &writeFake{t: t, schema: schema, current: &Intent{Token: "harbor-mode", Name: name, Description: &description, Lifecycle: "DRAFT", DraftDigest: &digest}}
}

func (f *writeFake) Probe(context.Context, string, string, map[string]any) (Support, error) {
	return Supported, nil
}

func (f *writeFake) Query(_ context.Context, _ string, doc string, vars map[string]any, out any) error {
	// The variables as they go on the wire, validated against the served schema.
	raw, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		return err
	}
	if errs := f.schema.ValidateWithVariables(doc, wire); len(errs) != 0 {
		f.t.Fatalf("production document invalid against the served schema: %v\n%s", errs, doc)
	}
	if strings.HasPrefix(doc, "query ") {
		f.reads++
		return decodeInto(map[string]any{"intent": f.current}, out)
	}
	f.mutations = append(f.mutations, wire)
	f.documents = append(f.documents, doc)
	if f.refuse != nil {
		return f.refuse
	}
	field := strings.TrimSpace(doc[strings.Index(doc, "{")+1:])
	field = field[:strings.Index(field, "(")]
	return decodeInto(map[string]any{field: Intent{Token: "harbor-mode", Lifecycle: "SHADOW"}}, out)
}

func decodeInto(value, out any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func mustFile(t *testing.T) *File {
	t.Helper()
	file, err := DecodeFile([]byte(validFile))
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// verbs runs every write against one fake. Edit and publish read first.
func verbs(file *File) map[string]func(*API) (*Intent, error) {
	ctx := context.Background()
	note := "maintenance window"
	return map[string]func(*API) (*Intent, error){
		"createIntent":       func(a *API) (*Intent, error) { return a.Create(ctx, file) },
		"replaceIntentDraft": func(a *API) (*Intent, error) { return a.Edit(ctx, "harbor-mode", file) },
		"publishIntent":      func(a *API) (*Intent, error) { return a.Publish(ctx, "harbor-mode", "") },
		"rollbackIntent":     func(a *API) (*Intent, error) { return a.Rollback(ctx, "harbor-mode", 2) },
		"suspendIntent":      func(a *API) (*Intent, error) { return a.Suspend(ctx, "harbor-mode", &note) },
		"resumeIntent":       func(a *API) (*Intent, error) { return a.Resume(ctx, "harbor-mode") },
		"retireIntent":       func(a *API) (*Intent, error) { return a.Retire(ctx, "harbor-mode") },
	}
}

func TestWritesSendTheServedOperationOnce(t *testing.T) {
	file := mustFile(t)
	want := map[string]map[string]any{
		"createIntent":       {"request": map[string]any{"token": "harbor-mode", "name": "Harbor mode", "description": "Quay lamps", "spec": validSpec}},
		"replaceIntentDraft": {"token": "harbor-mode", "spec": validSpec, "expectedDraftDigest": "server-digest"},
		"publishIntent":      {"token": "harbor-mode", "draftDigest": "server-digest"},
		"rollbackIntent":     {"token": "harbor-mode", "version": float64(2)},
		"suspendIntent":      {"token": "harbor-mode", "note": "maintenance window"},
		"resumeIntent":       {"token": "harbor-mode"},
		"retireIntent":       {"token": "harbor-mode"},
	}
	for field, run := range verbs(file) {
		t.Run(field, func(t *testing.T) {
			f := newWriteFake(t)
			got, err := run(&API{Client: f})
			if err != nil || got == nil || got.Lifecycle != "SHADOW" {
				t.Fatalf("write failed: %+v %v", got, err)
			}
			if len(f.mutations) != 1 || !strings.Contains(f.documents[0], " "+field+"(") {
				t.Fatalf("dispatched %d mutations: %v", len(f.mutations), f.documents)
			}
			if !reflect.DeepEqual(f.mutations[0], want[field]) {
				t.Fatalf("variables\n got %v\nwant %v", f.mutations[0], want[field])
			}
		})
	}
	if len(want) != len(verbs(file)) {
		t.Fatal("a write has no expected variables")
	}
}

// The digest an edit names is the one the server returned for the draft it read. It
// is never the digest of the new spec, nor one dcctl works out for itself: only the
// server's digest of the draft it holds can show the draft has not moved.
func TestEditNamesTheDigestItRead(t *testing.T) {
	file := mustFile(t)
	parsed, err := coreintent.Parse([]byte(file.Spec))
	if err != nil {
		t.Fatal(err)
	}
	computed, err := coreintent.SpecDigest(parsed)
	if err != nil {
		t.Fatal(err)
	}
	for _, read := range []string{"server-digest", "sha256:" + strings.Repeat("0", 64)} {
		f := newWriteFake(t)
		f.current.DraftDigest = &read
		if _, err := (&API{Client: f}).Edit(t.Context(), "harbor-mode", file); err != nil {
			t.Fatal(err)
		}
		sent := f.mutations[0]["expectedDraftDigest"]
		if f.reads != 1 || sent != read || sent == computed {
			t.Fatalf("edit read %d times and named %v; the server returned %q", f.reads, sent, read)
		}
	}
}

// A CONFLICT is an answer. The command prints it and stops: reading again and
// re-sending would overwrite the draft somebody else just wrote.
func TestConflictIsPrintedNotRetried(t *testing.T) {
	for field, run := range verbs(mustFile(t)) {
		t.Run(field, func(t *testing.T) {
			f := newWriteFake(t)
			f.refuse = &userclient.GraphQLError{Messages: []string{"the draft of intent harbor-mode changed since it was read; re-read it and edit again"}, Codes: []string{"CONFLICT"}}
			reads := map[string]int{"replaceIntentDraft": 1, "publishIntent": 1}[field]
			got, err := run(&API{Client: f})
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), "CONFLICT: ") || strings.Contains(err.Error(), "changed since it was read") {
				t.Fatalf("conflict not printed: %+v %v", got, err)
			}
			if len(f.mutations) != 1 || f.reads != reads {
				t.Fatalf("conflict was retried: %d mutations, %d reads", len(f.mutations), f.reads)
			}
		})
	}
}

// Known codes select fixed diagnostics. Unknown codes remain available for matching.
func TestEveryRefusalCodeRemainsAvailable(t *testing.T) {
	codes := []string{"INVALID_SPEC", "CONFLICT", "OVERLAPPING_INTENT", "TARGET_REJECTED", "CANDIDATE_TARGET_REJECTED", "KEY_UNDECLARED", "DECLARED_TYPE_MISMATCH",
		"CEILING_EXCEEDED", "QUOTA_EXCEEDED", "DEPENDENCY_UNAVAILABLE", "AGENT_NOT_PERMITTED", "NOT_IN_STATE", "BOUNDARY_NOT_HELD", "STORED_SPEC_INVALID",
		"TENANT_DELETED", "NOT_FOUND", "A_CODE_THIS_BUILD_HAS_NEVER_SEEN"}
	file := mustFile(t)
	for _, code := range codes {
		for field, run := range verbs(file) {
			f := newWriteFake(t)
			refused := &userclient.GraphQLError{Messages: []string{"the server's own words for " + code}, Codes: []string{code}}
			f.refuse = refused
			got, err := run(&API{Client: f})
			var gql *userclient.GraphQLError
			want := code + ": "
			if code == "A_CODE_THIS_BUILD_HAS_NEVER_SEEN" {
				want = "userclient: GraphQL request refused"
			}
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), want) ||
				strings.Contains(err.Error(), refused.Messages[0]) || !userclient.AllHaveCode(err, code) {
				t.Fatalf("%s %s: expected a safe refusal: %+v %v", field, code, got, err)
			}
			if !asGraphQL(err, &gql) || gql != refused {
				t.Fatalf("%s %s: the server's error is no longer in the chain", field, code)
			}
			if len(f.mutations) != 1 {
				t.Fatalf("%s %s: %d mutations dispatched", field, code, len(f.mutations))
			}
		}
	}
	// A refusal carried in the message alone, and an issuer's HTTP refusal, are not
	// rewritten either.
	for _, refused := range []error{
		&userclient.GraphQLError{Messages: []string{"SCOPED_MEMBER_REFUSED: tenant-wide authority required"}},
		&userclient.StatusError{URL: "issuer", StatusCode: 403, Body: "OVER_CEILING"},
		&userclient.StatusError{URL: "issuer", StatusCode: 503, Body: "area mint unconfigured"},
	} {
		f := newWriteFake(t)
		f.refuse = refused
		if _, err := (&API{Client: f, Endpoint: "automation"}).Retire(t.Context(), "harbor-mode"); err != refused {
			t.Fatalf("refusal rewritten: %v", err)
		}
	}
}

func asGraphQL(err error, target **userclient.GraphQLError) bool {
	for err != nil {
		if g, ok := err.(*userclient.GraphQLError); ok {
			*target = g
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestPublishNeedsADraftDigest(t *testing.T) {
	for _, digest := range []*string{nil, new(string)} {
		f := newWriteFake(t)
		f.current.DraftDigest = digest
		got, err := (&API{Client: f}).Publish(t.Context(), "harbor-mode", "")
		if got != nil || err == nil || !strings.Contains(err.Error(), "no draft digest") {
			t.Fatalf("publish with no draft digest: %+v %v", got, err)
		}
		if len(f.mutations) != 0 {
			t.Fatal("publish with no draft digest was dispatched")
		}
	}
	// A digest the caller names is sent as named, with no read to replace it.
	f := newWriteFake(t)
	if _, err := (&API{Client: f}).Publish(t.Context(), "harbor-mode", "the-digest-i-read"); err != nil {
		t.Fatal(err)
	}
	if f.reads != 0 || f.mutations[0]["draftDigest"] != "the-digest-i-read" {
		t.Fatalf("named digest replaced: %d reads, %v", f.reads, f.mutations[0])
	}
}

func TestWritesRefusedLocallyDispatchNothing(t *testing.T) {
	file := mustFile(t)
	other, renamed, undescribed := *file, *file, *file
	other.Token, renamed.Name, undescribed.Description = "another", "Another name", nil
	ctx := t.Context()
	for name, run := range map[string]func(*API) (*Intent, error){
		"edit file of another intent": func(a *API) (*Intent, error) { return a.Edit(ctx, "harbor-mode", &other) },
		"edit renames":                func(a *API) (*Intent, error) { return a.Edit(ctx, "harbor-mode", &renamed) },
		"edit drops the description":  func(a *API) (*Intent, error) { return a.Edit(ctx, "harbor-mode", &undescribed) },
		"edit blank token":            func(a *API) (*Intent, error) { return a.Edit(ctx, " ", file) },
		"publish blank token":         func(a *API) (*Intent, error) { return a.Publish(ctx, "", "digest") },
		"rollback version zero":       func(a *API) (*Intent, error) { return a.Rollback(ctx, "harbor-mode", 0) },
		"rollback blank token":        func(a *API) (*Intent, error) { return a.Rollback(ctx, "", 1) },
		"suspend blank token":         func(a *API) (*Intent, error) { return a.Suspend(ctx, "", nil) },
		"resume blank token":          func(a *API) (*Intent, error) { return a.Resume(ctx, "") },
		"retire blank token":          func(a *API) (*Intent, error) { return a.Retire(ctx, "") },
	} {
		f := newWriteFake(t)
		if got, err := run(&API{Client: f}); got != nil || err == nil || len(f.mutations) != 0 {
			t.Fatalf("%s: %+v %v, %d mutations", name, got, err, len(f.mutations))
		}
	}
	// An edit of an intent with no draft has nothing to compare against.
	f := newWriteFake(t)
	f.current.DraftDigest = nil
	if _, err := (&API{Client: f}).Edit(ctx, "harbor-mode", file); err == nil || !strings.Contains(err.Error(), "no draft digest") || len(f.mutations) != 0 {
		t.Fatalf("edit with no draft digest: %v", err)
	}
	// A suspend with no note sends none, rather than an empty one.
	f = newWriteFake(t)
	if _, err := (&API{Client: f}).Suspend(ctx, "harbor-mode", nil); err != nil {
		t.Fatal(err)
	}
	if _, sent := f.mutations[0]["note"]; sent {
		t.Fatal("an absent note was sent")
	}
	// A response without the intent is a failure, not an empty success.
	empty := &fakeClient{query: func(string, map[string]any) any { return map[string]any{} }}
	if got, err := (&API{Client: empty}).Retire(ctx, "harbor-mode"); got != nil || err == nil {
		t.Fatalf("empty response accepted: %+v %v", got, err)
	}
}

// A write to an instance that does not serve intents, or is still upgrading, is
// never dispatched.
func TestWritesHonourSupport(t *testing.T) {
	for _, tc := range []struct {
		supports []Support
		want     string
	}{
		{[]Support{RouteAbsent}, "this instance does not serve intents (automation route absent)"},
		{[]Support{FieldAbsent}, "this instance does not serve intents (intent field absent)"},
		{[]Support{FieldAbsent, Supported}, "still upgrading; retry"},
	} {
		f := &fakeClient{supports: tc.supports}
		_, err := (&API{Client: f, Endpoint: "automation"}).Create(t.Context(), mustFile(t))
		if err == nil || err.Error() != tc.want || f.queries != 0 {
			t.Fatalf("want %q with nothing dispatched, got %v (%d dispatched)", tc.want, err, f.queries)
		}
	}
}

// The intent commands' promise: a refusal's error STARTS with the served codes, in served
// order, joined by "; " as before, and repeats no server text.
func TestRefusalStartsWithEveryServedCodeInOrder(t *testing.T) {
	for field, run := range verbs(mustFile(t)) {
		f := newWriteFake(t)
		f.refuse = &userclient.GraphQLError{Messages: []string{"server words one", "server words two"}, Codes: []string{"OVERLAPPING_INTENT", "CONFLICT"}}
		_, err := run(&API{Client: f})
		if err == nil || !strings.HasPrefix(err.Error(), "OVERLAPPING_INTENT; CONFLICT: ") || strings.Contains(err.Error(), "server words") {
			t.Fatalf("%s: got %v", field, err)
		}
	}
}
