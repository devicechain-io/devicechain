// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/intent"
	"github.com/spf13/cobra"
)

// previewRun runs `intent preview` against a fixture that answers with answer, and
// returns the output, the error, the variables the query was sent with and how many
// sessions were opened and queries sent.
func previewRun(t *testing.T, answer any, answerErr error, args ...string) (out string, err error, sent map[string]any, sessions, queries int) {
	t.Helper()
	old := intentSession
	t.Cleanup(func() { intentSession = old })
	intentSession = func(*cobra.Command) (intent.Client, string, error) {
		sessions++
		return intentCommandClient{t: t, query: func(doc string, vars map[string]any) (any, error) {
			queries++
			if !strings.HasPrefix(doc, "query ") || !strings.Contains(doc, "previewIntent(spec: $spec, token: $token)") {
				t.Fatalf("unexpected document: %s", doc)
			}
			sent = vars
			if answerErr != nil {
				return nil, answerErr
			}
			return map[string]any{"previewIntent": answer}, nil
		}}, "automation", nil
	}
	out, err = executeIntent(t, append([]string{"preview"}, args...)...)
	return
}

func TestIntentPreview(t *testing.T) {
	observed := intent.Preview{
		Eligibility:  "ELIGIBLE",
		MemberCount:  ptrInt(12),
		PresentCount: ptrInt(5), OversizeCount: ptrInt(1),
		Declarations: []intent.PreviewDeclaration{{DeclaredValueType: ptrString("STRING"), Count: 9}, {Count: 3}},
	}
	unobserved := intent.Preview{Eligibility: "TARGET_REJECTED", Reason: ptrString("group is gone"), TargetCode: ptrString("NOT_FOUND")}
	overlap := intent.Preview{Eligibility: "OVERLAPPING_INTENT", Reason: ptrString("overlaps"), OtherIntentToken: ptrString("other-mode"),
		MemberCount: ptrInt(0), PresentCount: ptrInt(0), OversizeCount: ptrInt(0), Declarations: []intent.PreviewDeclaration{}}

	const basis = "Counts are from the desired record, not from device reports.\n"
	for _, tc := range []struct {
		name   string
		answer intent.Preview
		args   []string
		token  any
		want   string
	}{
		{"observed", observed, nil, nil, "eligibility: ELIGIBLE (eligible to publish as far as the target, declarations and overlap go; publishing also checks the observed-devices quota and may still refuse. This is a snapshot.)\n" +
			"reason: -\ntargetCode: -\notherIntentToken: -\nmemberCount: 12\npresentCount: 5\noversizeCount: 1\n" +
			"declaredValueType\tmembers\nSTRING\t9\nnot declared\t3\n" + basis},
		{"token passed", observed, []string{"--token", "harbor-mode"}, "harbor-mode", ""},
		{"unobserved target is unknown, never zero", unobserved, nil, nil, "eligibility: TARGET_REJECTED (not eligible to publish)\n" +
			"reason: group is gone\ntargetCode: NOT_FOUND\notherIntentToken: -\n" +
			"memberCount: unknown (the target was not observed)\npresentCount: unknown (the target was not observed)\noversizeCount: unknown (the target was not observed)\n" +
			"declarations: unknown (the target was not observed)\n" + basis},
		{"overlap and empty target", overlap, nil, nil, "eligibility: OVERLAPPING_INTENT (not eligible to publish)\n" +
			"reason: overlaps\ntargetCode: -\notherIntentToken: other-mode\nmemberCount: 0\npresentCount: 0\noversizeCount: 0\n" +
			"declarations: none (the target has no members)\n" + basis},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err, sent, sessions, _ := previewRun(t, tc.answer, nil, append([]string{"-f", intentFixtureFile}, tc.args...)...)
			if err != nil || sessions != 1 {
				t.Fatalf("%v (%d sessions)", err, sessions)
			}
			if sent["spec"] != intentFixtureSpec {
				t.Fatalf("the file's spec was not sent as is: %v", sent["spec"])
			}
			if v, ok := sent["token"]; ok != (tc.token != nil) || (ok && v != tc.token) {
				t.Fatalf("token variable: %v (want %v)", sent, tc.token)
			}
			if tc.want != "" && out != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", out, tc.want)
			}
			for _, banned := range []string{"will publish", "would publish", "will be published", "would be published"} {
				if strings.Contains(out, banned) {
					t.Fatalf("output promises publication (%q): %s", banned, out)
				}
			}
		})
	}

	t.Run("json keeps null", func(t *testing.T) {
		out, err, _, _, _ := previewRun(t, unobserved, nil, "-f", intentFixtureFile, "-o", "json")
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if json.Unmarshal([]byte(out), &got) != nil {
			t.Fatalf("not JSON: %s", out)
		}
		for _, k := range []string{"memberCount", "presentCount", "oversizeCount", "declarations", "otherIntentToken"} {
			if v, ok := got[k]; !ok || v != nil {
				t.Fatalf("%s must be an explicit null, got %v (%v)", k, v, ok)
			}
		}
		if got["eligibility"] != "TARGET_REJECTED" || got["targetCode"] != "NOT_FOUND" {
			t.Fatalf("refusal dropped: %s", out)
		}
		out, err, _, _, _ = previewRun(t, observed, nil, "-f", intentFixtureFile, "-o", "json")
		var whole intent.Preview
		if err != nil || json.Unmarshal([]byte(out), &whole) != nil || !reflect.DeepEqual(whole, observed) {
			t.Fatalf("observed answer changed in JSON: %s %v", out, err)
		}
	})

	t.Run("a refused answer is printed with its server code", func(t *testing.T) {
		out, err, _, _, queries := previewRun(t, nil, &userclient.GraphQLError{URL: "automation", Messages: []string{"the server's own words"}, Codes: []string{"AGENT_NOT_PERMITTED"}}, "-f", intentFixtureFile)
		if out != "" || err == nil || !strings.HasPrefix(err.Error(), "AGENT_NOT_PERMITTED: ") || !strings.Contains(err.Error(), "the server's own words") || queries != 1 {
			t.Fatalf("%q %v (%d queries)", out, err, queries)
		}
	})

	t.Run("a file that cannot be sent costs no session", func(t *testing.T) {
		valid, err := os.ReadFile(intentFixtureFile)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "intent.yaml")
		if err := os.WriteFile(path, []byte(strings.Replace(string(valid), "kind: Intent\n", "kind: Intent\nowner: someone\n", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"-f", path}, `unknown key "owner"`},
			{[]string{"-f", filepath.Join(t.TempDir(), "absent.yaml")}, "absent.yaml"},
			{[]string{}, `"file" not set`},
			{[]string{"-f", intentFixtureFile, "-o", "csv"}, "unknown output format"},
			{[]string{"extra", "-f", intentFixtureFile}, "unknown command"},
		} {
			out, err, _, sessions, queries := previewRun(t, observed, nil, tc.args...)
			if out != "" || err == nil || !strings.Contains(err.Error(), tc.want) || sessions != 0 || queries != 0 {
				t.Fatalf("%v: %q %v (%d sessions, %d queries)", tc.args, out, err, sessions, queries)
			}
		}
	})
}
