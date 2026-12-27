// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package verify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/relay"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"

	"github.com/devicechain-io/dc-command-delivery/internal/cdtest"
	"github.com/devicechain-io/dc-command-delivery/model"
)

// admissionRequest is what the reader asked device-management.
type admissionRequest struct {
	tenant string
	wait   string
	query  string
	input  map[string]any
}

// admissionStub is a device-management that answers controlAdmission with whatever body the test
// returns for the request, and records every request.
type admissionStub struct {
	mu       sync.Mutex
	requests []admissionRequest
}

func (s *admissionStub) asked() []admissionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]admissionRequest(nil), s.requests...)
}

// evidenceReaderAgainst wires a reader to a stub answering with respond's body.
func evidenceReaderAgainst(t *testing.T, respond func(admissionRequest) string) (*ControlEvidenceReader, *admissionStub) {
	t.Helper()
	stub := &admissionStub{}
	dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string `json:"query"`
			Variables struct {
				Input map[string]any `json:"input"`
			} `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		req := admissionRequest{tenant: r.Header.Get(auth.ServiceTenantHeader), wait: r.Header.Get(core.EvidenceWaitHeader), query: body.Query, input: body.Variables.Input}
		stub.mu.Lock()
		stub.requests = append(stub.requests, req)
		stub.mu.Unlock()
		_, _ = w.Write([]byte(respond(req)))
	}))
	t.Cleanup(dm.Close)
	return NewControlEvidenceReader(newSvcClient(t), dm.URL), stub
}

// entry is one answer entry as JSON. A nil outcome or code is sent as null.
func entry(device, state string, outcome, code any) map[string]any {
	return map[string]any{"deviceToken": device, "state": state, "outcome": outcome, "wouldRefuseCode": code,
		"claimToken": nil}
}

func admissionBody(generation any, entries ...map[string]any) string {
	raw, _ := json.Marshal(map[string]any{"data": map[string]any{"controlAdmission": map[string]any{
		"claimGeneration": generation, "observedAt": "2026-12-01T00:00:00Z", "enforced": false, "entries": entries,
	}}})
	return string(raw)
}

func tenantA() context.Context { return core.WithTenant(context.Background(), "tenant-a") }

var manualBulk = model.ControlEffect{Class: control.ClassManual, Kind: control.KindBulk, Writer: "principal:alice"}

// TestControlEvidenceAsksAboutTheEffectAndReadsEveryAnswer: the request carries the devices, the
// command key and the effect exactly as given, in the caller's tenant, and each state and outcome
// device-management can answer is read as the contract says.
func TestControlEvidenceAsksAboutTheEffectAndReadsEveryAnswer(t *testing.T) {
	reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string {
		return admissionBody("41",
			entry("admitted", "EVALUATED", "ADMITTED", nil),
			entry("over-hold", "EVALUATED", "MANUAL_OVER_HOLD", nil),
			entry("held", "EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD"),
			entry("claimed", "EVALUATED", "WOULD_REFUSE", "CONTROL_CLAIM"),
			entry("gone", "DEVICE_NOT_FOUND", nil, nil),
			entry("unresolved", "UNRESOLVED_SCOPE", nil, nil),
			entry("unreadable", "UNAVAILABLE", nil, nil),
		)
	})
	devices := []string{"admitted", "over-hold", "held", "claimed", "gone", "unresolved", "unreadable"}
	got, err := reader.ReadControlEvidence(tenantA(), devices, "reboot", manualBulk)
	require.NoError(t, err)

	require.Equal(t, map[string]model.ControlEvidence{
		"admitted":  {WouldRefuse: "ADMITTED", Generation: 41},
		"over-hold": {WouldRefuse: "MANUAL_OVER_HOLD", Generation: 41},
		"held":      {WouldRefuse: "CONTROL_HOLD", Generation: 41},
		"claimed":   {WouldRefuse: "CONTROL_CLAIM", Generation: 41},
	}, got.Evidence)
	// UNRESOLVED_SCOPE and UNAVAILABLE are unavailable; DEVICE_NOT_FOUND is neither.
	require.Equal(t, 2, got.Unavailable)

	asked := stub.asked()
	require.Len(t, asked, 1, "one question for the whole list")
	require.Equal(t, "tenant-a", asked[0].tenant)
	require.Equal(t, controlAdmission, asked[0].query)
	require.Equal(t, map[string]any{
		"deviceTokens": []any{"admitted", "over-hold", "held", "claimed", "gone", "unresolved", "unreadable"},
		"pointKey":     "reboot",
		"effect":       map[string]any{"originClass": "MANUAL", "kind": "BULK", "writer": "principal:alice"},
	}, asked[0].input)
}

func TestTypedControlEvidencePreservesFreshnessAndProtocolFailure(t *testing.T) {
	reader, stub := evidenceReaderAgainst(t, func(req admissionRequest) string {
		if req.input["pointKey"] == "unsupported" {
			return `{"data":{"controlAdmission":{"reason":"UNSUPPORTED_PROTOCOL"}}}`
		}
		if req.input["pointKey"] == "offline" {
			return `{"data":{"controlAdmission":{"reason":"CLAIM_STORE_UNAVAILABLE"}}}`
		}
		result := entry("pump", "EVALUATED", "ADMITTED", nil)
		result["validUntil"] = "2026-12-01T00:00:01Z"
		return admissionBody("4", result)
	})
	got, err := reader.ReadControlEvidence(tenantA(), []string{"pump"}, "reboot", manualBulk)
	require.NoError(t, err)
	require.NotNil(t, got.Decisions["pump"].ValidUntil)
	require.Equal(t, time.Date(2026, 12, 1, 0, 0, 1, 0, time.UTC), *got.Decisions["pump"].ValidUntil)
	require.Contains(t, stub.asked()[0].query, "commandControlEvidence")
	_, err = reader.ReadControlEvidence(tenantA(), []string{"pump"}, "unsupported", manualBulk)
	require.Equal(t, control.ReasonUnsupportedProtocol, controljournal.ClaimReadFailure(err).Reason)
	_, err = reader.ReadControlEvidence(tenantA(), []string{"pump"}, "offline", manualBulk)
	require.Equal(t, control.ReasonClaimStoreUnavailable, controljournal.ClaimReadFailure(err).Reason)
}

// TestControlEvidenceSendsNoWriterWhenNobodyIsKnown: an unknown writer is absent from the
// request, never an empty string, and the class and kind are sent as given.
func TestControlEvidenceSendsNoWriterWhenNobodyIsKnown(t *testing.T) {
	reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string {
		return admissionBody("0", entry("d", "EVALUATED", "ADMITTED", nil))
	})
	got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot",
		model.ControlEffect{Class: control.ClassOptimization, Kind: control.KindDirect})
	require.NoError(t, err)
	// Generation zero is a tenant that never held a claim: evidence, at generation 0.
	require.Equal(t, map[string]model.ControlEvidence{"d": {WouldRefuse: "ADMITTED", Generation: 0}}, got.Evidence)
	require.Equal(t, map[string]any{"originClass": "OPTIMIZATION", "kind": "DIRECT"}, stub.asked()[0].input["effect"])
}

// TestAWriterThatIsNotAWriterReferenceIsLeftOut: device-management refuses the whole question for
// a malformed writer, so one is never sent; the question goes ahead without it.
func TestAWriterThatIsNotAWriterReferenceIsLeftOut(t *testing.T) {
	for name, writer := range map[string]string{
		"over the length bound": "principal:" + strings.Repeat("a", control.MaxWriterBytes),
		"no known prefix":       "alice",
		"a prefix and no name":  "principal:",
	} {
		t.Run(name, func(t *testing.T) {
			reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string {
				return admissionBody("4", entry("d", "EVALUATED", "ADMITTED", nil))
			})
			got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot",
				model.ControlEffect{Class: control.ClassManual, Kind: control.KindDirect, Writer: writer})
			require.NoError(t, err)
			require.Len(t, got.Evidence, 1)
			require.Equal(t, map[string]any{"originClass": "MANUAL", "kind": "DIRECT"}, stub.asked()[0].input["effect"])
		})
	}
	for _, writer := range []string{"principal:alice", "service:event-processing", "fleetop:op-1"} {
		require.True(t, sendableWriter(writer), writer)
	}
}

// TestControlEvidenceKeepsThe64BitGeneration: the generation is a decimal string so that it
// survives; the largest value does.
func TestControlEvidenceKeepsThe64BitGeneration(t *testing.T) {
	reader, _ := evidenceReaderAgainst(t, func(admissionRequest) string {
		return admissionBody("9223372036854775807", entry("d", "EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD"))
	})
	got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot", manualBulk)
	require.NoError(t, err)
	require.Equal(t, int64(9223372036854775807), got.Evidence["d"].Generation)
}

// TestOneUnreadableEntryIsNoEvidenceForThatDeviceOnly: each malformed entry is counted
// unavailable and carries no evidence, the well-formed entry beside it keeps its own, and no
// malformed entry is ever read as an admission.
func TestOneUnreadableEntryIsNoEvidenceForThatDeviceOnly(t *testing.T) {
	good := entry("good", "EVALUATED", "WOULD_REFUSE", "CONTROL_CLAIM")
	for _, tc := range []struct {
		name    string
		entries []map[string]any
	}{
		{"an entry for a device that was not asked about, in place of one that was",
			[]map[string]any{good, entry("stranger", "EVALUATED", "ADMITTED", nil)}},
		{"the same device twice",
			[]map[string]any{entry("bad", "EVALUATED", "ADMITTED", nil), entry("bad", "EVALUATED", "ADMITTED", nil)}},
		{"a state this build does not know", []map[string]any{good, entry("bad", "DEFERRED", "ADMITTED", nil)}},
		{"an empty state", []map[string]any{good, entry("bad", "", "ADMITTED", nil)}},
		{"evaluated with no outcome", []map[string]any{good, entry("bad", "EVALUATED", nil, nil)}},
		{"an outcome this build does not know", []map[string]any{good, entry("bad", "EVALUATED", "ADMITTED_WITH_NOTICE", nil)}},
		{"an empty outcome", []map[string]any{good, entry("bad", "EVALUATED", "", nil)}},
		{"a would-refuse with no code", []map[string]any{good, entry("bad", "EVALUATED", "WOULD_REFUSE", nil)}},
		{"a would-refuse with an empty code", []map[string]any{good, entry("bad", "EVALUATED", "WOULD_REFUSE", "")}},
		{"a would-refuse with a code this build does not know", []map[string]any{good, entry("bad", "EVALUATED", "WOULD_REFUSE", "CONTROL_INTERLOCK")}},
		{"an admission that carries a refusal code", []map[string]any{good, entry("bad", "EVALUATED", "ADMITTED", "CONTROL_HOLD")}},
		{"an unresolved scope", []map[string]any{good, entry("bad", "UNRESOLVED_SCOPE", nil, nil)}},
		{"an unresolved scope that names an outcome", []map[string]any{good, entry("bad", "UNRESOLVED_SCOPE", "ADMITTED", nil)}},
		{"an unreadable claim", []map[string]any{good, entry("bad", "UNAVAILABLE", nil, nil)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, _ := evidenceReaderAgainst(t, func(admissionRequest) string { return admissionBody("5", tc.entries...) })
			got, err := reader.ReadControlEvidence(tenantA(), []string{"good", "bad"}, "reboot", manualBulk)
			require.NoError(t, err, "one bad entry failed the whole question")
			require.NotContains(t, got.Evidence, "bad")
			require.NotContains(t, got.Evidence, "stranger")
			if tc.name == "the same device twice" {
				// `good` has no entry at all here, and `bad` has two: neither is believed.
				require.Empty(t, got.Evidence)
				require.Equal(t, 2, got.Unavailable)
				return
			}
			require.Equal(t, map[string]model.ControlEvidence{"good": {WouldRefuse: "CONTROL_CLAIM", Generation: 5}}, got.Evidence)
			require.Equal(t, 1, got.Unavailable)
		})
	}
}

// TestADeviceNotFoundIsNoEvidenceAndNotAFailure: no evidence for the device, and it is not
// counted among the unavailable.
func TestADeviceNotFoundIsNoEvidenceAndNotAFailure(t *testing.T) {
	reader, _ := evidenceReaderAgainst(t, func(admissionRequest) string {
		return admissionBody("5", entry("gone", "DEVICE_NOT_FOUND", nil, nil))
	})
	got, err := reader.ReadControlEvidence(tenantA(), []string{"gone"}, "reboot", manualBulk)
	require.NoError(t, err)
	require.Empty(t, got.Evidence)
	require.Zero(t, got.Unavailable)
}

// TestAnAnswerThatCannotBeReadWholeIsNoAnswerAtAll: every one of these is an error for the whole
// question, and none of them yields a single entry of evidence, although each body carries an
// entry that would otherwise read as a refusal or an admission.
func TestAnAnswerThatCannotBeReadWholeIsNoAnswerAtAll(t *testing.T) {
	held := entry("d", "EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD")
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"the unavailable refusal", 200, `{"errors":[{"message":"control admission is unavailable","extensions":{"code":"CONTROL_ADMISSION_UNAVAILABLE"}}]}`},
		{"a GraphQL error beside data", 200, `{"errors":[{"message":"boom"}],"data":{"controlAdmission":{"claimGeneration":"1","entries":[{"deviceToken":"d","state":"EVALUATED","outcome":"ADMITTED"}]}}}`},
		{"an invalid writer refused", 200, `{"errors":[{"message":"writer is not a writer reference","extensions":{"code":"INVALID_VALUE"}}]}`},
		{"HTTP 503", 503, `{}`},
		{"HTTP 500 with a body that parses", 500, admissionBody("1", held)},
		{"not JSON", 200, `{`},
		{"no data", 200, `{}`},
		{"a null answer", 200, `{"data":{"controlAdmission":null}}`},
		{"no generation", 200, `{"data":{"controlAdmission":{"entries":[{"deviceToken":"d","state":"EVALUATED","outcome":"ADMITTED"}]}}}`},
		{"a null generation, as a caller that may not see the counter is answered", 200, admissionBody(nil, held)},
		{"no entries", 200, `{"data":{"controlAdmission":{"claimGeneration":"1"}}}`},
		{"null entries", 200, `{"data":{"controlAdmission":{"claimGeneration":"1","entries":null}}}`},
		{"a generation that is not a number", 200, admissionBody("seven", held)},
		{"an empty generation", 200, admissionBody("", held)},
		{"a negative generation", 200, admissionBody("-1", held)},
		{"a generation past 64 bits", 200, admissionBody("9223372036854775808", held)},
		{"a fractional generation", 200, admissionBody("1.5", held)},
		{"a generation sent as a JSON number", 200, admissionBody(7, held)},
		{"fewer entries than devices", 200, admissionBody("1")},
		{"more entries than devices", 200, admissionBody("1", held, entry("e", "EVALUATED", "ADMITTED", nil))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(dm.Close)
			reader := NewControlEvidenceReader(newSvcClient(t), dm.URL)
			got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot", manualBulk)
			require.Error(t, err)
			require.Empty(t, got.Evidence, "a failed question still produced evidence")
			require.NotErrorIs(t, err, ErrControlAdmissionUnsupported)
		})
	}
}

// TestFieldsALaterReleaseAddsAreIgnored: an answer with fields this build has never heard of, at
// every level, reads exactly as it would without them.
func TestFieldsALaterReleaseAddsAreIgnored(t *testing.T) {
	reader, _ := evidenceReaderAgainst(t, func(admissionRequest) string {
		return `{"data":{"controlAdmission":{"claimGeneration":"3","enforced":true,"observedAt":"x","protocol":9,
			"entries":[{"deviceToken":"d","state":"EVALUATED","outcome":"WOULD_REFUSE","wouldRefuseCode":"CONTROL_HOLD",
			"claimToken":"c-1","leaseUntil":"2027-01-01T00:00:00Z","holder":{"kind":"PERSON"}}]}},"extensions":{"cost":3}}`
	})
	got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot", manualBulk)
	require.NoError(t, err)
	require.Equal(t, map[string]model.ControlEvidence{"d": {WouldRefuse: "CONTROL_HOLD", Generation: 3}}, got.Evidence)
	require.Zero(t, got.Unavailable)
}

// olderDeviceManagement serves a real GraphQL schema that has never heard of controlAdmission,
// so the refusal the reader sees is the one a previous-release pod's GraphQL engine produces,
// not a string this test made up.
func olderDeviceManagement(t *testing.T) *httptest.Server {
	t.Helper()
	schema := gql.MustParseSchema(`
		schema { query: Query }
		type Query { commandPullDevices(deviceTokens: [String!]!): [String!]! }
	`, &olderResolver{})
	dm := httptest.NewServer(&relay.Handler{Schema: schema})
	t.Cleanup(dm.Close)
	return dm
}

type olderResolver struct{}

func (*olderResolver) CommandPullDevices(struct{ DeviceTokens []string }) []string { return []string{} }

// TestAnOlderDeviceManagementIsNoEvidence: a device-management that does not serve the question
// refuses it as an unknown field. That is an error like any other (no evidence), and it carries
// the diagnostic sentinel; a failure that merely mentions the field's name does not.
func TestAnOlderDeviceManagementIsNoEvidence(t *testing.T) {
	reader := NewControlEvidenceReader(newSvcClient(t), olderDeviceManagement(t).URL)
	got, err := reader.ReadControlEvidence(tenantA(), []string{"d"}, "reboot", manualBulk)
	require.Error(t, err)
	require.Empty(t, got.Evidence)
	require.ErrorIs(t, err, ErrControlAdmissionUnsupported, "the unknown-field refusal was not recognised: %v", err)

	// A transport failure whose text names the field is not an older version.
	require.NotErrorIs(t, classifyControlAdmissionError(
		errors.New(`dial tcp: Cannot query field "controlAdmission" on type "Query"`)), ErrControlAdmissionUnsupported)
	// Nor is a refusal of some other field.
	other := classifyControlAdmissionError(fmt.Errorf("wrapped: %w",
		&svcclient.GraphQLError{Messages: []string{`Cannot query field "commandPullDevices" on type "Query"`}}))
	require.NotErrorIs(t, other, ErrControlAdmissionUnsupported)
	// And a resolver's own refusal of this field is not an unknown field.
	unavailable := classifyControlAdmissionError(&svcclient.GraphQLError{
		Messages: []string{"controlAdmission is unavailable"}, Codes: []string{"CONTROL_ADMISSION_UNAVAILABLE"}})
	require.NotErrorIs(t, unavailable, ErrControlAdmissionUnsupported)
}

// TestAHangingDeviceManagementIsCutOffByTheCallersDeadline: the reader honours the deadline it
// is given, so a device-management that never answers costs the caller that deadline and no more.
func TestAHangingDeviceManagementIsCutOffByTheCallersDeadline(t *testing.T) {
	release := make(chan struct{})
	dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); dm.Close() })
	reader := NewControlEvidenceReader(newSvcClient(t), dm.URL)
	ctx, cancel := context.WithTimeout(tenantA(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := reader.ReadControlEvidence(ctx, []string{"d"}, "reboot", manualBulk)
	require.Error(t, err)
	require.Empty(t, got.Evidence)
	require.Less(t, time.Since(start), 3*time.Second, "the read outlived its deadline")
}

// TestControlEvidenceRefusesWhatItCannotAsk: no tenant and an oversized list are errors before
// any request; an empty list asks nothing.
func TestControlEvidenceRefusesWhatItCannotAsk(t *testing.T) {
	reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string { return admissionBody("1") })
	_, err := reader.ReadControlEvidence(context.Background(), []string{"d"}, "reboot", manualBulk)
	require.Error(t, err)
	many := make([]string, model.MaxControlEvidenceDevices+1)
	for i := range many {
		many[i] = fmt.Sprintf("d-%d", i)
	}
	_, err = reader.ReadControlEvidence(tenantA(), many, "reboot", manualBulk)
	require.Error(t, err)
	got, err := reader.ReadControlEvidence(tenantA(), nil, "reboot", manualBulk)
	require.NoError(t, err)
	require.Empty(t, got.Evidence)
	require.Empty(t, stub.asked())
}

// TestControlEvidenceIsReadForAMemberWithLimitedAccess: the read goes ahead while serving a
// scoped member, because nothing it returns reaches the member.
func TestControlEvidenceIsReadForAMemberWithLimitedAccess(t *testing.T) {
	reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string {
		return admissionBody("2", entry("d", "EVALUATED", "ADMITTED", nil))
	})
	scoped := auth.WithClaims(tenantA(), &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "tenant-a",
		Username: "member", ScopeAnchors: []string{"customer:acme"}})
	_, isScoped := auth.ScopeFromContext(scoped)
	require.True(t, isScoped, "the fixture is not a scoped caller")
	got, err := reader.ReadControlEvidence(scoped, []string{"d"}, "reboot", manualBulk)
	require.NoError(t, err)
	require.Len(t, got.Evidence, 1)
	require.Len(t, stub.asked(), 1)
}

// newEvidenceApi is a command store on SQLite with the real reader wired to dmURL: the two halves
// of the evidence path joined, so what is asserted is the command row.
func newEvidenceApi(t *testing.T, dmURL string) *model.Api {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	cdtest.Tables(t, db)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&model.CommandDispatchAttempt{}, &model.CommandGatewayDispatch{}, &model.Command{}, &model.CommandBatch{}, &model.DeviceGate{}, &model.DeviceGateSync{}))
	for _, m := range []any{&model.Command{}, &model.CommandBatch{}} {
		require.NoError(t, rdb.CreateTenantTokenIndex(db, m))
	}
	api := model.NewApi(&rdb.RdbManager{Database: db})
	api.ControlEvidence = NewControlEvidenceReader(newSvcClient(t), dmURL)
	return api
}

func storedCommands(t *testing.T, api *model.Api, ctx context.Context) []model.Command {
	t.Helper()
	var rows []model.Command
	require.NoError(t, api.RDB.DB(ctx).Order("id").Find(&rows).Error)
	return rows
}

// TestACommandIsStampedWithWhatDeviceManagementAnswered joins the reader to the store: a single
// command and a batch are created against a device-management that would refuse one device and
// admit the rest, every command is created and queued, and each row carries its own answer.
func TestACommandIsStampedWithWhatDeviceManagementAnswered(t *testing.T) {
	dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables struct {
				Input struct {
					DeviceTokens []string `json:"deviceTokens"`
				} `json:"input"`
			} `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var entries []map[string]any
		for _, d := range body.Variables.Input.DeviceTokens {
			if d == "held" {
				entries = append(entries, entry(d, "EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD"))
			} else {
				entries = append(entries, entry(d, "EVALUATED", "ADMITTED", nil))
			}
		}
		_, _ = w.Write([]byte(admissionBody("12", entries...)))
	}))
	t.Cleanup(dm.Close)
	api := newEvidenceApi(t, dm.URL)
	ctx := tenantA()

	single, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "one", DeviceToken: "held", Name: "reboot"})
	require.NoError(t, err, "a would-refuse answer stopped a command")
	require.Equal(t, model.CommandQueued.String(), single.Status)
	devices := []string{"free", "held", "other"}
	batch, err := api.CreateCommandBatch(ctx, &model.CommandBatchCreateRequest{Token: "fleet", Name: "reboot", DeviceTokens: &devices})
	require.NoError(t, err, "a would-refuse answer stopped a batch")
	require.Equal(t, 3, batch.Accepted, "a would-refuse answer removed a device from the batch")
	require.Nil(t, batch.Refusals)

	rows := storedCommands(t, api, ctx)
	require.Len(t, rows, 4)
	for _, c := range rows {
		want := "ADMITTED"
		if c.DeviceToken == "held" {
			want = "CONTROL_HOLD"
		}
		require.Equal(t, model.CommandQueued.String(), c.Status)
		require.Equalf(t, want, c.ControlWouldRefuse.String, "%s", c.DeviceToken)
		require.True(t, c.ControlWouldRefuse.Valid)
		require.Equal(t, int64(12), c.ControlGeneration.Int64)
		require.True(t, c.ControlGeneration.Valid)
		// The claim goes through for the device a later release would refuse, as for the others.
		_, won, err := api.MarkSent(ctx, c.ID)
		require.NoError(t, err)
		require.Truef(t, won, "%s: the command was not dispatched", c.DeviceToken)
	}
}

// TestCommandsAreCreatedWithoutEvidenceWhenDeviceManagementCannotGiveAny joins the reader to the
// store for the failures: against an older device-management (the real unknown-field refusal), a
// refusing one, a broken one and one that is not there, a single command and a batch are created
// and queued exactly as usual, with both evidence columns NULL.
func TestCommandsAreCreatedWithoutEvidenceWhenDeviceManagementCannotGiveAny(t *testing.T) {
	answering := func(status int, body string) string {
		dm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(dm.Close)
		return dm.URL
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL
	gone.Close()
	for name, url := range map[string]string{
		"an older device-management":     olderDeviceManagement(t).URL,
		"the unavailable refusal":        answering(200, `{"errors":[{"message":"unavailable","extensions":{"code":"CONTROL_ADMISSION_UNAVAILABLE"}}]}`),
		"an answer of the wrong length":  answering(200, admissionBody("1")),
		"a generation that cannot parse": answering(200, admissionBody("x", entry("d-1", "EVALUATED", "ADMITTED", nil))),
		"HTTP 503":                       answering(503, `{}`),
		"nobody listening":               goneURL,
	} {
		t.Run(name, func(t *testing.T) {
			api := newEvidenceApi(t, url)
			ctx := tenantA()
			single, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "one", DeviceToken: "d-1", Name: "reboot"})
			require.NoError(t, err, "an evidence failure failed the enqueue")
			require.Equal(t, model.CommandQueued.String(), single.Status)
			devices := []string{"d-1", "d-2"}
			batch, err := api.CreateCommandBatch(ctx, &model.CommandBatchCreateRequest{Token: "fleet", Name: "reboot", DeviceTokens: &devices})
			require.NoError(t, err, "an evidence failure failed the batch")
			require.Equal(t, 2, batch.Accepted)
			rows := storedCommands(t, api, ctx)
			require.Len(t, rows, 3)
			for _, c := range rows {
				require.Falsef(t, c.ControlWouldRefuse.Valid, "%s: recorded %q with no evidence", c.DeviceToken, c.ControlWouldRefuse.String)
				require.Falsef(t, c.ControlGeneration.Valid, "%s: recorded a generation with no evidence", c.DeviceToken)
				_, won, err := api.MarkSent(ctx, c.ID)
				require.NoError(t, err)
				require.True(t, won)
			}
		})
	}
}

func TestDispatchPrimary(t *testing.T) {
	now := time.Now().UTC()
	req := h.ReserveRequest{Binding: h.Binding{Activation: control.PolicyStamp{Tenant: "tenant-a"}}, CommandToken: "on"}
	cmd := model.Command{Token: "on", DeviceToken: "pump", Name: "start"}
	reply := func(field string) string {
		return fmt.Sprintf(`{"data":{"controlAdmission":{"claimGeneration":"4","floorCoverageEpoch":"1","observedAt":%q,
  "dispatchFloor":{"presence":"PRESENT","generation":"4","coverageEpoch":"1","observedAt":%q,"group":0,"placement":"0","incarnation":"0"},
  "entries":[{"deviceToken":"pump","state":"EVALUATED","outcome":"ADMITTED","membershipVersion":"2:5","coverageEpoch":"v","validUntil":%q}]%s}}}`,
			now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Add(time.Minute).Format(time.RFC3339Nano), field)
	}
	reader, _ := evidenceReaderAgainst(t, func(admissionRequest) string { return reply("") })
	_, err := reader.ReadDispatch(tenantA(), req, cmd)
	require.ErrorIs(t, err, ErrDispatchClearance)
	reader, stub := evidenceReaderAgainst(t, func(admissionRequest) string { return reply(`,"dispatchClear":true`) })
	got, err := reader.ReadDispatch(tenantA(), req, cmd)
	require.NoError(t, err)
	_, err = reader.ReadDispatchEvidence(tenantA(), []string{"pump"}, "start", manualBulk)
	require.NoError(t, err)
	require.Len(t, stub.requests, 2)
	require.Equal(t, core.EvidenceWaitEnqueue, stub.requests[0].wait, "a send's own read waits for a reader slot")
	require.Empty(t, stub.requests[1].wait, "the cached refresh does not")
	require.True(t, got.Clear)
	require.EqualValues(t, 5, got.Decision.DeviceCoverage.Generation)
	reader.url = "http://127.0.0.1:0"
	_, err = reader.ReadDispatch(tenantA(), req, cmd)
	require.Error(t, err)
}
