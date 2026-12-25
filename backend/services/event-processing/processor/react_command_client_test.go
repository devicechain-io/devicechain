// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/react"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

// newCommandSink wires a real send-command sink — real svcclient, real HTTP, real JSON
// decode — against a stub command-delivery that answers with the supplied createCommand
// payload. The transport is not faked because the transport is where the answer is
// DECODED, and the decode is what this change turned into a decision: a payload shape
// the client cannot read is exactly the failure mode a hand-built fake would hide.
func newCommandSink(t *testing.T, payload map[string]any) (react.CommandSink, *string) {
	t.Helper()
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "svc-token", ExpiresAt: 1 << 40})
	}))
	t.Cleanup(mint.Close)

	sentQuery := new(string)
	cd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		*sentQuery = body.Query
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"createCommand": payload},
		})
	}))
	t.Cleanup(cd.Close)

	host, portStr, _ := net.SplitHostPort(mint.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	client := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		"shh", "event-processing", []string{string(auth.CommandWrite)})
	return NewCommandClient(client, cd.URL, nil), sentQuery
}

func sendOne(t *testing.T, sink react.CommandSink) error {
	t.Helper()
	return sink.Send(context.Background(), react.CommandRequest{
		Tenant: "acme", Token: "det-1-act-1", DeviceToken: "device-1", Command: "setMode",
	})
}

// TestSendClassifiesAPermanentRejection proves the sink turns command-delivery's typed
// rejection into the one error the dispatcher drops instead of retrying.
//
// It asserts on the TYPE, not on the message: the dispatcher branches with errors.As,
// so a rejection reported as a formatted string would retry to the poison cap exactly
// as before — a regression no message assertion could see.
func TestSendClassifiesAPermanentRejection(t *testing.T) {
	for _, code := range []string{
		"DEVICE_NOT_FOUND", "COMMAND_NOT_IN_VOCABULARY", "PAYLOAD_SCHEMA_VIOLATION", "DEVICE_DISABLED",
		"COMMAND_DESTRUCTIVE_REFUSED", "PAYLOAD_NOT_JSON", "METADATA_NOT_JSON", "EXPIRES_AT_INVALID", "TOKEN_IN_USE", "DEVICE_REPLACED",
		"PAYLOAD_TOO_LARGE", "METADATA_TOO_LARGE", "COMMAND_NAME_TOO_LONG", "WINDOW_AFTER_EXPIRY",
		"CONTROL_HOLD", "CONTROL_CLAIM",
	} {
		t.Run(code, func(t *testing.T) {
			sink, _ := newCommandSink(t, map[string]any{
				"command":   nil,
				"rejection": map[string]any{"code": code, "reason": "the command is invalid"},
			})
			err := sendOne(t, sink)
			var permanent *react.PermanentRejection
			if !errors.As(err, &permanent) {
				t.Fatalf("%s must be reported as a *react.PermanentRejection so the dispatcher can "+
					"drop it; got %T: %v", code, err, err)
			}
			if permanent.Code != code {
				t.Fatalf("the code must be relayed for the log/metric, got %q", permanent.Code)
			}
		})
	}
}

// TestControlRejectionCodesArePinnedToCore pins the wire strings the permanent list recognizes to
// the literals command-delivery will answer with, so a rename in core cannot silently change them.
func TestControlRejectionCodesArePinnedToCore(t *testing.T) {
	if control.CodeControlHold != "CONTROL_HOLD" || control.CodeControlClaim != "CONTROL_CLAIM" {
		t.Fatalf("core control codes changed: %q %q", control.CodeControlHold, control.CodeControlClaim)
	}
	for _, code := range []string{control.CodeControlHold, control.CodeControlClaim} {
		if !permanentRejectionCodes[code] {
			t.Errorf("%s missing from permanentRejectionCodes", code)
		}
	}
}

// TestSendRetriesATemporaryRejection is the counterweight that decides whether an
// offline fleet's backlog survives.
//
// HELD_CEILING_EXCEEDED says the tenant is at its limit of commands withheld for
// ABSENT devices right now — a limit that frees as those devices return. Classifying
// it as permanent would drop precisely the commands the fleet is waiting for, at
// precisely the moment it is unreachable.
func TestSendRetriesATemporaryRejection(t *testing.T) {
	sink, _ := newCommandSink(t, map[string]any{
		"command": nil,
		"rejection": map[string]any{
			"code":   "HELD_CEILING_EXCEEDED",
			"reason": "the tenant is already holding 10000 commands for absent devices",
		},
	})
	err := sendOne(t, sink)
	if err == nil {
		t.Fatal("a rejection must never read as success")
	}
	var permanent *react.PermanentRejection
	if errors.As(err, &permanent) {
		t.Fatal("HELD_CEILING_EXCEEDED is TEMPORARY — the ceiling frees as held commands drain. " +
			"Dropping it discards the backlog an offline fleet is waiting for")
	}
	if !strings.Contains(err.Error(), "HELD_CEILING_EXCEEDED") {
		t.Fatalf("the code belongs in the retryable error's message too, for the operator: %v", err)
	}
}

// TestSendRetriesAnUnrecognizedRejectionCode pins the DEFAULT, which is the safety
// property of the whole classification: permanence is opt-in.
//
// command-delivery owns the code vocabulary and may add to it. A code this build has
// never heard of must behave exactly as everything behaved before — retried, bounded
// by the consumer's redelivery cap. The opposite default would drop an actuation on a
// code nobody had taught this build about yet, with no retry and no recovery.
func TestSendRetriesAnUnrecognizedRejectionCode(t *testing.T) {
	for _, code := range []string{"COMMAND_REJECTED", "SOME_FUTURE_CODE", ""} {
		t.Run("code="+code, func(t *testing.T) {
			sink, _ := newCommandSink(t, map[string]any{
				"command":   nil,
				"rejection": map[string]any{"code": code, "reason": "refused"},
			})
			err := sendOne(t, sink)
			if err == nil {
				t.Fatal("a rejection must never read as success")
			}
			var permanent *react.PermanentRejection
			if errors.As(err, &permanent) {
				t.Fatalf("an unrecognized code (%q) must fall back to RETRY — today's behaviour — "+
					"never to a drop", code)
			}
		})
	}
}

// TestSendSucceedsOnACommand is the success counterweight: every assertion above is
// about failure, and a client that returned an error unconditionally would satisfy
// them all while never enqueuing anything.
//
// It also pins that the mutation selects BOTH arms. A document asking only for the
// command would decode a rejection as a null command and — before the neither-arm
// guard — report success for a command that was refused.
func TestSendSucceedsOnACommand(t *testing.T) {
	sink, sentQuery := newCommandSink(t, map[string]any{
		"command":   map[string]any{"token": "det-1-act-1"},
		"rejection": nil,
	})
	if err := sendOne(t, sink); err != nil {
		t.Fatalf("an accepted enqueue must succeed: %v", err)
	}
	if !strings.Contains(*sentQuery, "rejection") || !strings.Contains(*sentQuery, "code") {
		t.Fatalf("the mutation must select the rejection arm, or a refusal arrives as a null "+
			"command with no way to say why: %s", *sentQuery)
	}
}

// TestSendFailsWhenNeitherArmIsPresent guards the impossible answer.
//
// The schema says exactly one arm is non-null, so neither means a broken or
// intercepted response — not a verdict. It must be an error: reading it as success
// acks a derived event whose command was never enqueued, which loses the actuation
// silently and permanently.
func TestSendFailsWhenNeitherArmIsPresent(t *testing.T) {
	sink, _ := newCommandSink(t, map[string]any{"command": nil, "rejection": nil})
	err := sendOne(t, sink)
	if err == nil {
		t.Fatal("a response carrying neither a command nor a rejection must NOT read as success")
	}
	var permanent *react.PermanentRejection
	if errors.As(err, &permanent) {
		t.Fatal("an unanswerable response is a failure to ANSWER, not a decided rejection; " +
			"it must stay retryable")
	}
}

// TestRuleExpiryReachesTheWire drives the REAL chain — a decoded rule, the dispatcher, the real
// svcclient + HTTP transport — and asserts on the createCommand variables command-delivery
// receives. It fails if expiresAfter is dropped anywhere between the authored rule and the wire.
func TestRuleExpiryReachesTheWire(t *testing.T) {
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "svc-token", ExpiresAt: 1 << 40})
	}))
	t.Cleanup(mint.Close)
	var gotVars map[string]any
	cd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotVars = body.Variables
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"createCommand": map[string]any{
			"command": map[string]any{"token": "t"}}}})
	}))
	t.Cleanup(cd.Close)
	host, portStr, _ := net.SplitHostPort(mint.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	client := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		"shh", "event-processing", []string{string(auth.CommandWrite)})
	sink := NewCommandClient(client, cd.URL, nil)

	dispatch := func(ruleJSON string) map[string]any {
		t.Helper()
		gotVars = nil
		rule, err := rules.Decode([]byte(ruleJSON))
		if err != nil {
			t.Fatal(err)
		}
		d := react.NewDispatcher(stubResolver{rule}, sink, nil, nil, nil, nopMetrics{})
		ev := runtime.DerivedEvent{RuleID: rule.ID, Tenant: "acme", Kind: "threshold", Series: "device-1"}
		if out := d.Dispatch(context.Background(), ev).Outcome; out != react.Done {
			t.Fatalf("want Done, got %v", out)
		}
		req, _ := gotVars["request"].(map[string]any)
		if req == nil {
			t.Fatal("no createCommand request reached command-delivery")
		}
		return req
	}
	ruleWith := func(extra string) string {
		return `{"id":"acme/p@1/r1","name":"r","type":"threshold","actions":[{"type":"sendCommand","sendCommand":{"command":"goHome"` + extra + `}}]}`
	}

	before := time.Now()
	req := dispatch(ruleWith(`,"expiresAfter":"15m"`))
	after := time.Now()
	raw, ok := req["expiresAt"].(string)
	if !ok {
		t.Fatalf("expiresAt missing from the wire request: %+v", req)
	}
	got, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatal(err)
	}
	// RFC3339 truncates to the second, so allow one second either side.
	if got.Before(before.Add(15*time.Minute).Add(-time.Second)) || got.After(after.Add(15*time.Minute)) {
		t.Fatalf("expiresAt %s is not now+15m (%s..%s)", got, before, after)
	}

	if _, present := dispatch(ruleWith(``))["expiresAt"]; present {
		t.Fatal("a rule without expiresAfter must not send expiresAt")
	}

	t.Run("source unit and legacy action", func(t *testing.T) {
		rule := sendCmdRule()
		threshold := float64(1)
		rule.When = rules.Condition{Metric: "temp", Op: rules.OpGt, Threshold: &threshold}
		cr, err := rules.Compile(rule, rules.Limits{})
		require.NoError(t, err)
		reg := runtime.NewRuleRegistry([]runtime.ScopedRule{{Tenant: "acme", ProfileVersionToken: "p@1", Compiled: cr}})
		pub := runtime.NewPublisher(nil, reg, nil)
		rd := newTestReactDispatcher(reactFakeResolver{rule: rule, found: true}, sink)
		es, ack := sendCmdEvent(), &fakeAck{}
		msg := derivedMsg(t, "acme", es, 1, ack)
		msg.Value = []byte(`{"ruleId":"acme/p@1/r1","tenant":"acme","kind":"threshold","series":"device-1","occurredTime":"2026-07-11T12:00:00Z"}`)
		gotVars = nil
		rd.handle(msg)
		require.Equal(t, 1, ack.acks)
		// A detection with no known unit says so rather than leaving the source out.
		require.Equal(t, map[string]any{"deviceId": "0", "generation": "0"}, gotVars["request"].(map[string]any)["sourceUnit"])

		ev := &resolvedevent.ResolvedEvent{EventType: eventtype.Measurement, SourceDeviceToken: es.Series,
			ProfileVersionToken: "p@1", DeviceIncarnation: 42, UnitGeneration: new(uint64), OccurredTime: es.OccurredTime,
			Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{
				{Entries: []resolvedevent.ResolvedMeasurementEntry{{Name: "temp", Value: "2"}}},
			}}}
		var first runtime.PreparedOutput
		var request map[string]any
		for i := range 2 {
			engine := detectcore.NewEngine([]detectcore.Rule{cr.Core}, 0)
			plan := reg.Plan(1, "acme", ev, ev.OccurredTime, nil, nil)
			engine.ProcessResolved(1, ev.OccurredTime, plan.Events)
			got := engine.Drain()
			require.Len(t, got, 1)
			out, ok := pub.Prepare(got[0], es.OccurredTime, false)
			require.True(t, ok)
			msg.Value = out.Payload
			gotVars = nil
			rd.handle(msg)
			require.Equal(t, 2+i, ack.acks)
			require.Equal(t, map[string]any{"deviceId": "42", "generation": "0"}, gotVars["request"].(map[string]any)["sourceUnit"])
			if i == 0 {
				first, request = out, gotVars
			} else {
				require.Equal(t, first, out)
				require.Equal(t, request, gotVars)
			}
		}
	})
}

type stubResolver struct{ rule rules.Rule }

func (s stubResolver) Resolve(context.Context, string) (rules.Rule, bool, error) {
	return s.rule, true, nil
}

type nopMetrics struct{}

func (nopMetrics) RecordDispatched(string)          {}
func (nopMetrics) RecordOrphan()                    {}
func (nopMetrics) RecordNotEnabled(string)          {}
func (nopMetrics) RecordConnectorShed(string)       {}
func (nopMetrics) RecordCommandRefused(string)      {}
func (nopMetrics) RecordPermanentlyRejected(string) {}
func (nopMetrics) RecordDropped(string)             {}
