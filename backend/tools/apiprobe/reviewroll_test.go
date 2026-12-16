// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/credential"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
)

// Every document the phase sends validates against the schema that serves it, with the variables it
// sends. The user-management documents carry their credential as an argument and are sent to the
// tenant plane, where login is served.
func TestReviewRollDocumentsValidateAgainstTheServedSchemas(t *testing.T) {
	r := &reviewRoll{c: &connection{scheme: "http", server: "x", tenant: "apiprobe"}}
	docs := r.docs("rvroll-p", "acr_x", "sha256:x", "req-1")
	docs = append(docs,
		probeDoc{"begin enrolment", "user-management", rrBeginTotpMutation, map[string]any{"i": "id", "p": "pw"}},
		probeDoc{"confirm enrolment", "user-management", rrConfirmTotp, map[string]any{"i": "id", "p": "pw", "c": "123456"}},
	)
	for _, d := range docs {
		schema := servedSchema(t, d.area, schemaplane.MountTenant)
		if errs := schema.ValidateWithVariables(d.doc, d.vars); len(errs) > 0 {
			t.Errorf("%s does not validate against %s: %v\n  document: %s", d.what, d.area, errs, d.doc)
		}
		if err := gqlcore.CheckWork(d.doc); err != nil {
			t.Errorf("%s exceeds the root-field ceiling: %v", d.what, err)
		}
	}
}

// The server refuses a code from a time step it already accepted, so a code is never generated in
// the step last spent: the authenticator waits for the next one.
func TestReviewRollNextCodeNeverSpendsAStepTwice(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0) // the first second of a step
	var slept time.Duration
	defer stubClock(t, &clock, &slept)()
	r := &reviewRoll{}
	r.st.Approver.TotpSecret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("0123456789abcdefghij"))

	first, err := r.nextCode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if slept != 0 {
		t.Fatalf("the first code waited %s; nothing had been spent", slept)
	}
	clock = clock.Add(5 * time.Second) // same step
	second, err := r.nextCode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if slept <= 0 {
		t.Fatal("a second code in the same step did not wait for the next one")
	}
	if first == second || r.st.Approver.LastStep != credential.TOTPStepAt(clock) {
		t.Fatalf("codes %s then %s, last step %d: the second was not from a new step", first, second, r.st.Approver.LastStep)
	}
}

func TestReviewRollKeepsANonJSONAnswerAsAString(t *testing.T) {
	ev := rrEvidenceOf(http.StatusInternalServerError, []byte("upstream connect error\n"))
	var buf bytes.Buffer
	if err := ev.print(&buf); err != nil {
		t.Fatal(err)
	}
	var back struct {
		HTTP int `json:"http"`
		Body any `json:"body"`
	}
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatalf("the evidence line is not JSON: %q", buf.String())
	}
	if back.HTTP != 500 || back.Body != "upstream connect error\n" {
		t.Fatalf("evidence %+v; want the 500 and the body as a string", back)
	}
	if rrEvidenceOf(200, []byte(`{"data":null}`)).resultState("x") != "" {
		t.Fatal("a null result read as a state")
	}
}

// The whole phase against a fake platform: seed on the "baseline", bind, then an approval and a
// publish that the platform refuses REVIEW_UNAVAILABLE, which the tool must print verbatim and exit
// 0 for, since judging is the rig's.
func TestReviewRollDrivesTheFlowAndPrintsWhatThePlatformAnswered(t *testing.T) {
	p := newFakeReviewPlatform(t)
	srv := httptest.NewServer(p)
	defer srv.Close()
	dir := t.TempDir()
	receipt := filepath.Join(dir, "receipt.json")
	if err := writeReceipt(receipt, Receipt{Instance: "i", Tenant: "t1", Identity: Credential{Email: "admin@t1", Password: "pw"},
		Entities: []Recorded{{Name: "device", Area: "device-management", Token: "d"}}}); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	t.Setenv(adminPasswordEnv, "super")
	clock := time.Unix(1_800_000_000, 0)
	var slept time.Duration
	defer stubClock(t, &clock, &slept)()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		argv := append(args, "--server", strings.TrimPrefix(srv.URL, "http://"), "--receipt", receipt, "--state", state)
		if err := reviewRollTo(context.Background(), argv, &out); err != nil {
			t.Fatalf("reviewroll %v: %v", args, err)
		}
		return out.String()
	}

	run("seed")
	if fi, err := os.Stat(state); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("state file: %v %v", fi, err)
	}
	if len(p.approved) != 1 || len(p.protected) != 2 || len(p.drafts) != 2 {
		t.Fatalf("seed: approved %v, protected %v, drafts %v", p.approved, p.protected, p.drafts)
	}
	run("bind")
	if len(p.approved) != 2 || len(p.reviews) != 3 {
		t.Fatalf("bind: approved %v of %d reviews", p.approved, len(p.reviews))
	}

	p.unavailable = true
	for _, step := range [][]string{{"approve"}, {"publish", "--profile", "bound"}} {
		out := run(step...)
		var ev struct {
			HTTP int `json:"http"`
			Body struct {
				Errors []struct {
					Extensions struct {
						Code string `json:"code"`
					} `json:"extensions"`
				} `json:"errors"`
			} `json:"body"`
		}
		if err := json.Unmarshal([]byte(out), &ev); err != nil || ev.HTTP != 200 || len(ev.Body.Errors) != 1 ||
			ev.Body.Errors[0].Extensions.Code != "REVIEW_UNAVAILABLE" {
			t.Fatalf("%v printed %q; want the REVIEW_UNAVAILABLE answer verbatim", step, out)
		}
	}
	p.unavailable = false
	if out := run("publish", "--profile", "legacy"); !strings.Contains(out, `"version":2`) {
		t.Fatalf("publish legacy printed %q", out)
	}
	// A capable baseline, convergence and the rotation control each need a new
	// draft. Publish under the exact approval made in that round.
	for i := 0; i < 3; i++ {
		run("fresh")
		if len(p.drafts) != 3+i || p.drafts[2+i] != p.protected[1] || len(p.reviews) != 4+i {
			t.Fatalf("round %d: drafts %v, reviews %v", i, p.drafts, p.reviews)
		}
		token := "acr_" + strings.Repeat("r", len(p.reviews))
		if out := run("approve"); !strings.Contains(out, `"state":"APPROVED"`) || p.approved[len(p.approved)-1] != token {
			t.Fatalf("round %d: wanted approval of %s, got %s", i, token, out)
		}
		if out := run("publish", "--profile", "bound"); !strings.Contains(out, fmt.Sprintf(`"version":%d`, i+2)) || p.published != token {
			t.Fatalf("round %d: wanted publish under %s, got %s (%s)", i, token, p.published, out)
		}
	}
	if p.mfaLogins < 6 {
		t.Fatalf("the approver signed in with a second factor %d times; every approval needs a fresh one", p.mfaLogins)
	}
}

func stubClock(t *testing.T, clock *time.Time, slept *time.Duration) func() {
	t.Helper()
	now, sleep := rrNow, rrSleep
	rrNow = func() time.Time { return *clock }
	rrSleep = func(_ context.Context, d time.Duration) error {
		*slept += d
		*clock = clock.Add(d)
		return nil
	}
	return func() { rrNow, rrSleep = now, sleep }
}

// fakeReviewPlatform answers the documents the phase sends, enough to walk it end to end. It
// refuses a replayed authenticator step, as the platform does.
type fakeReviewPlatform struct {
	t           *testing.T
	mu          sync.Mutex
	seed        []byte
	spentStep   int64
	mfaLogins   int
	enrolled    bool
	protected   []string
	drafts      []string
	reviews     map[string]string // token -> digest
	approved    []string
	published   string
	versions    map[string]int
	unavailable bool
}

func newFakeReviewPlatform(t *testing.T) *fakeReviewPlatform {
	return &fakeReviewPlatform{t: t, seed: []byte("fake-seed-0123456789"), reviews: map[string]string{}, spentStep: -1}
}

func (p *fakeReviewPlatform) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var in struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(req.Body).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	data := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	refuse := func(field, code string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{field: nil},
			"errors": []any{map[string]any{"message": "refused", "path": []string{field}, "extensions": map[string]any{"code": code}}}})
	}
	q, v := in.Query, in.Variables
	str := func(k string) string { s, _ := v[k].(string); return s }
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	switch {
	case strings.Contains(q, "login("):
		if strings.HasPrefix(str("email"), "rvroll-") && p.enrolled {
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "mfa",
				"extensions": map[string]any{"code": "MFA_CHALLENGE", "challenge": "ch", "expiresAt": future, "methods": []string{"TOTP"}}}}})
			return
		}
		data(map[string]any{"login": map[string]any{"identityToken": "id-" + str("email"), "expiresAt": future,
			"superuser": str("email") == auth.DefaultSuperuserEmail}})
	case strings.Contains(q, "verifyMfa("):
		if !p.spend(str("code")) {
			refuse("verifyMfa", "INVALID_CODE")
			return
		}
		p.mfaLogins++
		data(map[string]any{"verifyMfa": map[string]any{"identityToken": "id-mfa", "expiresAt": future}})
	case strings.Contains(q, "selectTenant("):
		data(map[string]any{"selectTenant": map[string]any{"accessToken": "at", "refreshToken": "rt", "expiresAt": future}})
	case strings.Contains(q, "createIdentity("), strings.Contains(q, "addMembership("):
		data(map[string]any{"x": map[string]any{"email": "e"}})
	case strings.Contains(q, "beginTotpEnrollment("):
		data(map[string]any{"beginTotpEnrollment": map[string]any{"secret": base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(p.seed)}})
	case strings.Contains(q, "confirmTotpEnrollment("):
		if !p.spend(str("c")) {
			refuse("confirmTotpEnrollment", "INVALID_CODE")
			return
		}
		p.enrolled = true
		data(map[string]any{"confirmTotpEnrollment": map[string]any{"auth": map[string]any{"identityToken": "id-mfa"}}})
	case strings.Contains(q, "setAutomationReviewPolicy("):
		p.protected = append(p.protected, str("p"))
		data(map[string]any{"setAutomationReviewPolicy": map[string]any{"applied": true}})
	case strings.Contains(q, "updateDeviceProfile("):
		p.drafts = append(p.drafts, str("t"))
		data(map[string]any{"updateDeviceProfile": map[string]any{"token": str("t")}})
	case strings.Contains(q, "createDeviceProfile("):
		data(map[string]any{"createDeviceProfile": map[string]any{"token": "p"}})
	case strings.Contains(q, "runAutomationReview("):
		tok := "acr_" + strings.Repeat("r", len(p.reviews)+1)
		p.reviews[tok] = "sha256:" + tok
		data(map[string]any{"runAutomationReview": map[string]any{"token": tok, "state": "RAN", "outcome": "NO_AUTOMATION_CHANGE", "reviewDigest": p.reviews[tok]}})
	case strings.Contains(q, "approveAutomationReview("):
		if p.unavailable {
			refuse("approveAutomationReview", "REVIEW_UNAVAILABLE")
			return
		}
		if p.reviews[str("t")] != str("d") {
			refuse("approveAutomationReview", "DIGEST_MISMATCH")
			return
		}
		p.approved = append(p.approved, str("t"))
		data(map[string]any{"approveAutomationReview": map[string]any{"token": str("t"), "state": "APPROVED"}})
	case strings.Contains(q, "publishDeviceProfile("):
		if _, reviewed := v["r"]; reviewed && p.unavailable {
			refuse("publishDeviceProfile", "REVIEW_UNAVAILABLE")
			return
		}
		// Like production, a reviewed publish allocates MAX(version)+1 for THAT profile.
		if p.versions == nil {
			p.versions = map[string]int{}
		}
		version := max(p.versions[str("t")], 1)
		if _, reviewed := v["r"]; reviewed {
			p.published = str("r")
			version++
		}
		p.versions[str("t")] = version
		data(map[string]any{"publishDeviceProfile": map[string]any{"version": version}})
	default:
		p.t.Errorf("the fake platform got a document it does not know: %s", q)
		http.Error(w, "unknown", http.StatusBadRequest)
	}
}

// spend accepts a code for the current or the previous step, once per step.
func (p *fakeReviewPlatform) spend(code string) bool {
	now := rrNow()
	for _, at := range []time.Time{now, now.Add(-credential.TOTPPeriod)} {
		step := credential.TOTPStepAt(at)
		if step > p.spentStep && credential.GenerateTOTP(p.seed, at) == code {
			p.spentStep = step
			return true
		}
	}
	return false
}
