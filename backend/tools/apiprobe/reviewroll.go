// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/userclient"
)

// The upgrade drill's review-roll phase: what a protected publish and a review approval answer
// across the window in which an upgraded device-management talks to a previous-release
// user-management.
//
// A source that already serves incarnation standing can approve and publish during the roll.
// Earlier sources can only supply email-based approvals and must refuse the bound operations.
//
// This tool only DRIVES the API and prints what it answered. It judges nothing: the verdicts are
// the rig's (hack/upgrade-rig.sh, rr_j_*), because they also read the review ledger in SQL, and
// the rig's selftest proves each judge red against bad evidence. The steps:
//
//	seed     on the BASELINE, before the upgrade: a second person (the approver) with an
//	         authenticator, two protected profiles each with a draft, and one review approved on
//	         the "legacy" profile. That approval is recorded by the previous release.
//	bind     after the upgrade, with every pod upgraded: two reviews of the "bound" profile's
//	         draft, the first approved (so it records an incarnation), the second left pending.
//	fresh    edit the protected "bound" draft and run one review for both approve and publish.
//	approve  approve the pending review as the approver; prints the answer.
//	publish  publish the "legacy" or "bound" profile with its approved review; prints the answer.
//
// approve and publish exit 0 whenever the platform ANSWERED, refusal or not: a refusal is the
// evidence the rig wants during the window. They fail only when the request could not be made.

// reviewRollState is what seed writes and later steps read. It holds the approver's password and
// authenticator secret, for a throwaway identity on a throwaway instance, so it is written 0600.
type reviewRollState struct {
	Approver struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		TotpSecret string `json:"totpSecret"`
		// LastStep is the last TOTP time step a code was spent in. The server refuses a replayed
		// code, and each step runs in its own process, so it is carried here.
		LastStep int64 `json:"lastStep"`
	} `json:"approver"`
	Legacy reviewRollProfile `json:"legacy"`
	Bound  reviewRollProfile `json:"bound"`
}

type reviewRollProfile struct {
	Profile       string `json:"profile"`
	Review        string `json:"review,omitempty"`
	Digest        string `json:"digest,omitempty"`
	Pending       string `json:"pending,omitempty"`
	PendingDigest string `json:"pendingDigest,omitempty"`
}

const (
	rrSetPolicyMutation = `mutation($p:String!,$s:AutomationReviewPolicyInput!){setAutomationReviewPolicy(profileToken:$p,settings:$s){applied}}`
	rrEditDraftMutation = `mutation($t:String!,$r:DeviceProfileUpdateRequest!){updateDeviceProfile(token:$t,request:$r){token}}`
	rrRunReviewMutation = `mutation($in:RunAutomationReviewInput!){runAutomationReview(input:$in){token state outcome reviewDigest}}`
	rrApproveMutation   = `mutation($t:String!,$d:String!){approveAutomationReview(token:$t,digest:$d){token state}}`
	rrPublishMutation   = `mutation($t:String!,$r:String!){publishDeviceProfile(token:$t,label:"review roll",automationReviewToken:$r){version}}`
	rrBeginTotpMutation = `mutation($i:String!,$p:String!){beginTotpEnrollment(identityToken:$i,password:$p){secret}}`
	rrConfirmTotp       = `mutation($i:String!,$p:String!,$c:String!){confirmTotpEnrollment(identityToken:$i,password:$p,code:$c){auth{identityToken}}}`
)

// rrNow and rrSleep are variables so a test can drive the authenticator's clock.
var (
	rrNow   = time.Now
	rrSleep = func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
)

func runReviewRoll(ctx context.Context, argv []string) error {
	return reviewRollTo(ctx, argv, os.Stdout)
}

func reviewRollTo(ctx context.Context, argv []string, stdout io.Writer) error {
	if len(argv) < 1 {
		return failWith(exitSetup, "reviewroll needs a step: seed | bind | fresh | approve | publish")
	}
	step := argv[0]
	fs := flagSetFor("reviewroll " + step)
	var c connection
	c.bind(fs)
	var receipt, statePath, profile string
	fs.StringVar(&receipt, "receipt", "", "path to the receipt seed wrote (required)")
	fs.StringVar(&statePath, "state", "", "the phase's state file: written by seed, read by every other step (required)")
	fs.StringVar(&profile, "profile", "", "publish only: legacy or bound")
	if err := fs.Parse(argv[1:]); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if strings.TrimSpace(receipt) == "" || strings.TrimSpace(statePath) == "" {
		return failWith(exitSetup, "--receipt and --state are both required")
	}
	rec, err := readReceipt(receipt)
	if err != nil {
		return err
	}
	c.tenant = rec.Tenant
	r := &reviewRoll{c: &c, admin: c.session(rec.Identity), httpc: c.httpClient(), statePath: statePath, out: stdout}
	switch step {
	case "seed":
		return r.seed(ctx)
	case "bind", "fresh", "approve", "publish":
		if err := r.load(); err != nil {
			return err
		}
	default:
		return failWith(exitSetup, "unknown reviewroll step %q (want seed | bind | fresh | approve | publish)", step)
	}
	switch step {
	case "fresh":
		return r.freshStep(ctx)
	case "bind":
		return r.bindStep(ctx)
	case "approve":
		return r.approveStep(ctx)
	default:
		return r.publishStep(ctx, profile)
	}
}

type reviewRoll struct {
	c         *connection
	admin     *userclient.TenantSession
	httpc     *http.Client
	statePath string
	out       io.Writer
	st        reviewRollState
}

func (r *reviewRoll) load() error {
	raw, err := os.ReadFile(r.statePath)
	if err != nil {
		return failWith(exitSetup, "read the phase state %s (run 'reviewroll seed' on the baseline first): %w", r.statePath, err)
	}
	if err := json.Unmarshal(raw, &r.st); err != nil {
		return failWith(exitSetup, "the phase state %s is not readable: %w", r.statePath, err)
	}
	if r.st.Approver.Email == "" || r.st.Approver.TotpSecret == "" || r.st.Legacy.Review == "" || r.st.Bound.Profile == "" {
		return failWith(exitSetup, "the phase state %s is incomplete: the seed did not finish", r.statePath)
	}
	return nil
}

func (r *reviewRoll) save() error {
	raw, err := json.MarshalIndent(r.st, "", "  ")
	if err != nil {
		return failWith(exitSetup, "encode the phase state: %w", err)
	}
	if err := os.WriteFile(r.statePath, raw, 0o600); err != nil {
		return failWith(exitSetup, "write the phase state %s: %w", r.statePath, err)
	}
	return nil
}

// rrDocs are the documents the phase sends through a tenant session, with the variables it sends
// them with, so a test can validate every one against the served schemas.
func (r *reviewRoll) docs(profile, review, digest, requestID string) []probeDoc {
	now := rrNow().UTC()
	return []probeDoc{
		{"create the profile", "device-management", createProfileMutation,
			map[string]any{"req": map[string]any{"token": profile, "name": "review roll " + profile}}},
		{"publish the profile's first version", "device-management", publishProfileMutation,
			map[string]any{"token": profile, "label": "review roll baseline"}},
		{"protect the profile", "device-management", rrSetPolicyMutation,
			map[string]any{"p": profile, "s": map[string]any{"required": true}}},
		{"edit the profile's draft", "device-management", rrEditDraftMutation,
			map[string]any{"t": profile, "r": map[string]any{"description": "review roll draft " + requestID}}},
		{"run a review of the draft", "device-management", rrRunReviewMutation,
			map[string]any{"in": rrReviewInput(profile, requestID, now)}},
		{"approve the review", "device-management", rrApproveMutation, map[string]any{"t": review, "d": digest}},
		{"publish under the review", "device-management", rrPublishMutation, map[string]any{"t": profile, "r": review}},
	}
}

// rrReviewInput is a review of a description-only draft, which is NO_AUTOMATION_CHANGE: nothing is
// replayed, so neither event-processing nor recorded telemetry is involved, and the review can be
// approved. The device token need not exist; the windows are only required to be well formed.
func rrReviewInput(profile, requestID string, now time.Time) map[string]any {
	return map[string]any{
		"profileToken": profile,
		"deviceTokens": []any{"review-roll-device"},
		"windows": []any{
			map[string]any{"role": "INCIDENT", "start": now.Add(-2 * time.Hour).Format(time.RFC3339), "end": now.Add(-time.Hour).Format(time.RFC3339)},
			map[string]any{"role": "NORMAL", "start": now.Add(-4 * time.Hour).Format(time.RFC3339), "end": now.Add(-3 * time.Hour).Format(time.RFC3339)},
		},
		"requestId": requestID,
	}
}

func (r *reviewRoll) query(ctx context.Context, d probeDoc, out any) error {
	if err := r.admin.Query(ctx, r.c.areaURL(d.area), d.doc, d.vars, out); err != nil {
		return failWith(exitRefused, "%s: %w", d.what, err)
	}
	return nil
}

// seed runs on the baseline.
func (r *reviewRoll) seed(ctx context.Context) error {
	suffix := fmt.Sprintf("%x", rrNow().UnixNano())
	if err := r.provisionApprover(ctx, suffix); err != nil {
		return err
	}
	r.st.Legacy.Profile = "rvroll-" + suffix + "-legacy"
	r.st.Bound.Profile = "rvroll-" + suffix + "-bound"
	for _, p := range []string{r.st.Legacy.Profile, r.st.Bound.Profile} {
		for _, d := range r.docs(p, "", "", "draft-"+suffix)[:4] {
			if err := r.query(ctx, d, nil); err != nil {
				return err
			}
		}
	}
	tok, digest, err := r.runReview(ctx, r.st.Legacy.Profile, "rvroll-"+suffix+"-legacy")
	if err != nil {
		return err
	}
	r.st.Legacy.Review, r.st.Legacy.Digest = tok, digest
	if err := r.save(); err != nil {
		return err
	}
	ev, err := r.approve(ctx, tok, digest)
	if err != nil {
		return err
	}
	if state := ev.resultState("approveAutomationReview"); state != "APPROVED" {
		return failWith(exitRefused, "the baseline did not approve review %s (state %q): %s", tok, state, ev.Body)
	}
	if err := r.save(); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "reviewroll seed: approver %s enrolled; profiles %s and %s protected with a draft; review %s approved on the baseline\n",
		r.st.Approver.Email, r.st.Legacy.Profile, r.st.Bound.Profile, tok)
	return nil
}

// provisionApprover creates the second person, as the superuser, with a tenant-admin membership
// (device:write and event:read, unscoped), and enrols an authenticator: approving needs a second
// factor verified within the step-up age.
func (r *reviewRoll) provisionApprover(ctx context.Context, suffix string) error {
	adminPass, err := r.c.adminPassword()
	if err != nil {
		return failWith(exitSetup, "%w", err)
	}
	admin := userclient.NewAdminSession(r.httpc, r.c.userURL(), r.c.adminEmail, adminPass)
	password, err := randomToken()
	if err != nil {
		return failWith(exitSetup, "generate the approver's password: %w", err)
	}
	r.st.Approver.Email = fmt.Sprintf("rvroll-%s@apiprobe.invalid", suffix)
	r.st.Approver.Password = password
	if err := admin.Query(ctx, r.c.adminURL(), createIdentityMutation,
		map[string]any{"email": r.st.Approver.Email, "password": password}, nil); err != nil {
		return failWith(exitSetup, "create the approver identity: %w", err)
	}
	if err := admin.Query(ctx, r.c.adminURL(), addMembershipMutation,
		map[string]any{"email": r.st.Approver.Email, "tenant": r.c.tenant}, nil); err != nil {
		return failWith(exitSetup, "add the approver's membership: %w", err)
	}
	ia, err := userclient.Login(ctx, r.httpc, r.c.userURL(), r.st.Approver.Email, password)
	if err != nil {
		return failWith(exitSetup, "sign in as the approver: %w", err)
	}
	var begun struct {
		BeginTotpEnrollment struct {
			Secret string `json:"secret"`
		} `json:"beginTotpEnrollment"`
	}
	if err := r.userPost(ctx, rrBeginTotpMutation, map[string]any{"i": ia.IdentityToken, "p": password}, &begun); err != nil {
		return failWith(exitSetup, "begin the approver's authenticator enrolment: %w", err)
	}
	r.st.Approver.TotpSecret = begun.BeginTotpEnrollment.Secret
	code, err := r.nextCode(ctx)
	if err != nil {
		return err
	}
	if err := r.userPost(ctx, rrConfirmTotp, map[string]any{"i": ia.IdentityToken, "p": password, "c": code}, nil); err != nil {
		return failWith(exitSetup, "confirm the approver's authenticator: %w", err)
	}
	return r.save()
}

// userPost sends a user-management document that carries its own credential as an argument.
func (r *reviewRoll) userPost(ctx context.Context, doc string, vars map[string]any, out any) error {
	ev, err := r.post(ctx, r.c.userURL(), "", doc, vars)
	if err != nil {
		return err
	}
	if ev.HTTP != http.StatusOK {
		return fmt.Errorf("HTTP %d: %s", ev.HTTP, ev.Body)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(ev.Body, &env); err != nil {
		return fmt.Errorf("not a GraphQL response: %s", ev.Body)
	}
	if len(env.Errors) > 0 {
		return fmt.Errorf("refused: %s", env.Errors[0].Message)
	}
	if out != nil {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

// nextCode is the authenticator code for the first time step after the last one spent, waiting for
// it when needed: the server refuses a code from a step it has already accepted.
func (r *reviewRoll) nextCode(ctx context.Context) (string, error) {
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(r.st.Approver.TotpSecret))
	if err != nil || len(seed) == 0 {
		return "", failWith(exitSetup, "the approver's authenticator secret is not base32")
	}
	now := rrNow()
	if step := credential.TOTPStepAt(now); step <= r.st.Approver.LastStep {
		next := time.Unix((r.st.Approver.LastStep+1)*int64(credential.TOTPPeriod/time.Second), 0).Add(time.Second)
		if err := rrSleep(ctx, next.Sub(now)); err != nil {
			return "", failWith(exitSetup, "wait for the next authenticator step: %w", err)
		}
		now = rrNow()
	}
	r.st.Approver.LastStep = credential.TOTPStepAt(now)
	return credential.GenerateTOTP(seed, now), nil
}

// approverToken signs the approver in with a fresh authenticator code, so the second factor is
// verified now, and returns a tenant access token.
func (r *reviewRoll) approverToken(ctx context.Context) (string, error) {
	ia, err := userclient.LoginWithOTP(ctx, r.httpc, r.c.userURL(), r.st.Approver.Email, r.st.Approver.Password,
		func(ctx context.Context, _ *userclient.MfaRequiredError) (string, error) { return r.nextCode(ctx) })
	if saveErr := r.save(); saveErr != nil {
		return "", saveErr
	}
	if err != nil {
		return "", failWith(exitSetup, "sign the approver in with a second factor: %w", err)
	}
	at, err := userclient.SelectTenant(ctx, r.httpc, r.c.userURL(), ia.IdentityToken, r.c.tenant)
	if err != nil {
		return "", failWith(exitSetup, "enter tenant %s as the approver: %w", r.c.tenant, err)
	}
	return at.AccessToken, nil
}

func (r *reviewRoll) runReview(ctx context.Context, profile, requestID string) (string, string, error) {
	var out struct {
		RunAutomationReview *struct {
			Token        string `json:"token"`
			State        string `json:"state"`
			Outcome      string `json:"outcome"`
			ReviewDigest string `json:"reviewDigest"`
		} `json:"runAutomationReview"`
	}
	d := r.docs(profile, "", "", requestID)[4]
	if err := r.query(ctx, d, &out); err != nil {
		return "", "", err
	}
	rv := out.RunAutomationReview
	if rv == nil || rv.Token == "" || rv.ReviewDigest == "" {
		return "", "", failWith(exitRefused, "runAutomationReview on %s returned no review", profile)
	}
	if rv.State != "RAN" || rv.Outcome != "NO_AUTOMATION_CHANGE" {
		return "", "", failWith(exitRefused, "the review of %s is %s/%s, wanted RAN/NO_AUTOMATION_CHANGE (a description-only draft)",
			profile, rv.State, rv.Outcome)
	}
	return rv.Token, rv.ReviewDigest, nil
}

// approve sends the approval as the approver, signed in afresh.
func (r *reviewRoll) approve(ctx context.Context, review, digest string) (rrEvidence, error) {
	token, err := r.approverToken(ctx)
	if err != nil {
		return rrEvidence{}, err
	}
	d := r.docs("", review, digest, "")[5]
	return r.post(ctx, r.c.areaURL(d.area), token, d.doc, d.vars)
}

// bindStep runs after the upgrade, with every pod upgraded.
func (r *reviewRoll) bindStep(ctx context.Context) error {
	suffix := fmt.Sprintf("%x", rrNow().UnixNano())
	b, bd, err := r.runReview(ctx, r.st.Bound.Profile, "rvroll-"+suffix+"-bound")
	if err != nil {
		return err
	}
	p, pd, err := r.runReview(ctx, r.st.Bound.Profile, "rvroll-"+suffix+"-pending")
	if err != nil {
		return err
	}
	r.st.Bound.Review, r.st.Bound.Digest, r.st.Bound.Pending, r.st.Bound.PendingDigest = b, bd, p, pd
	if err := r.save(); err != nil {
		return err
	}
	ev, err := r.approve(ctx, b, bd)
	if err != nil {
		return err
	}
	if state := ev.resultState("approveAutomationReview"); state != "APPROVED" {
		return failWith(exitRefused, "the upgraded instance did not approve review %s (state %q): %s", b, state, ev.Body)
	}
	fmt.Fprintf(r.out, "reviewroll bind: review %s approved on the upgraded instance; review %s left pending\n", b, p)
	return nil
}

// A successful publish consumes the review. Start each positive round and the rotation
// control on a distinct draft, keeping the same person, membership and protected profile.
func (r *reviewRoll) freshStep(ctx context.Context) error {
	id := fmt.Sprintf("rvroll-%x-fresh", rrNow().UnixNano())
	p := r.st.Bound.Profile
	if err := r.query(ctx, r.docs(p, "", "", id)[3], nil); err != nil {
		return err
	}
	token, digest, err := r.runReview(ctx, p, id)
	if err != nil {
		return err
	}
	r.st.Bound = reviewRollProfile{Profile: p, Review: token, Digest: digest, Pending: token, PendingDigest: digest}
	return r.save()
}

func (r *reviewRoll) approveStep(ctx context.Context) error {
	if r.st.Bound.Pending == "" {
		return failWith(exitSetup, "no pending review in the phase state: run 'reviewroll bind' first")
	}
	ev, err := r.approve(ctx, r.st.Bound.Pending, r.st.Bound.PendingDigest)
	if err != nil {
		return err
	}
	return ev.print(r.out)
}

func (r *reviewRoll) publishStep(ctx context.Context, which string) error {
	var p reviewRollProfile
	switch which {
	case "legacy":
		p = r.st.Legacy
	case "bound":
		p = r.st.Bound
	default:
		return failWith(exitSetup, "--profile must be legacy or bound, not %q", which)
	}
	if p.Review == "" {
		return failWith(exitSetup, "no approved review for the %s profile in the phase state", which)
	}
	token, err := r.admin.AccessToken(ctx)
	if err != nil {
		return failWith(exitSetup, "sign in as the seed's tenant administrator: %w", err)
	}
	d := r.docs(p.Profile, p.Review, "", "")[6]
	ev, err := r.post(ctx, r.c.areaURL(d.area), token, d.doc, d.vars)
	if err != nil {
		return err
	}
	return ev.print(r.out)
}

// rrEvidence is one answer, exactly as it arrived: the HTTP status and the body. A body that is not
// JSON is carried as a JSON string, so the line stays one JSON value and the judge sees it is not a
// GraphQL response.
type rrEvidence struct {
	HTTP int             `json:"http"`
	Body json.RawMessage `json:"body"`
}

func (e rrEvidence) print(w io.Writer) error {
	line, err := json.Marshal(e)
	if err != nil {
		return failWith(exitSetup, "encode the answer: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s\n", line)
	return err
}

// resultState is <field>.state of a GraphQL answer, or empty.
func (e rrEvidence) resultState(field string) string {
	var env struct {
		Data map[string]*struct {
			State string `json:"state"`
		} `json:"data"`
	}
	if e.HTTP != http.StatusOK || json.Unmarshal(e.Body, &env) != nil || env.Data[field] == nil {
		return ""
	}
	return env.Data[field].State
}

func (r *reviewRoll) post(ctx context.Context, url, bearer, doc string, vars map[string]any) (rrEvidence, error) {
	body, err := json.Marshal(map[string]any{"query": doc, "variables": vars})
	if err != nil {
		return rrEvidence{}, failWith(exitSetup, "encode the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return rrEvidence{}, failWith(exitSetup, "build the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := r.httpc.Do(req)
	if err != nil {
		return rrEvidence{}, failWith(exitSetup, "POST %s: %w", url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return rrEvidence{}, failWith(exitSetup, "read the answer from %s: %w", url, err)
	}
	return rrEvidenceOf(resp.StatusCode, raw), nil
}

func rrEvidenceOf(status int, raw []byte) rrEvidence {
	if json.Valid(raw) && len(bytes.TrimSpace(raw)) > 0 {
		return rrEvidence{HTTP: status, Body: json.RawMessage(bytes.TrimSpace(raw))}
	}
	quoted, _ := json.Marshal(string(raw))
	return rrEvidence{HTTP: status, Body: quoted}
}
