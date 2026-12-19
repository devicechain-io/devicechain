// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoff

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGateContract(t *testing.T) {
	require.Equal(t, []GateState{"OPEN", "SEALED", "DRAINED"}, []GateState{GateOpen, GateSealed, GateDrained})
	require.Equal(t, GateOpen, ReserveRequires)
	require.Equal(t, GateOpen, BeginRequires)
	require.Equal(t, GateDrained, CommitRequires)
	require.Zero(t, DrainOutstanding)
	require.Equal(t, []DecisionKind{"COMMITTED", "CANCELLED"}, []DecisionKind{Committed, Cancelled})

	// Neither a pending intent nor a bare status may substitute for signed
	// drainage. CD has no DM permit writer and cannot finalize a hold.
	pinInterface[Gate, interface {
		Seal(context.Context, Envelope[Intent]) (Envelope[Drained], error)
		Reopen(context.Context, Envelope[Decision]) error
	}](t)
	pinInterface[Finalizer, interface {
		FinalizeHold(context.Context, Envelope[Drained]) (Envelope[Decision], error)
	}](t)
	pinFields(t, Intent{}, "Binding Binding OperationSequence int64 RequestHash Digest ActorHash Digest ScopeHash Digest LeaseUntil time.Time")
	pinFields(t, Drained{}, "Intent Intent SealHash Digest State GateState Outstanding uint")
	pinFields(t, Decision{}, "Intent Intent SealHash Digest DrainedHash Digest Kind DecisionKind ClaimToken string Generation int64 CoverageEpoch int64")
}

func TestCoordinationContract(t *testing.T) {
	require.Equal(t, []Operation{"SEAL", "DRAINED", "DECISION", "RESERVE_DISPATCH", "RESERVED",
		"BEGIN_SEND", "AUTHORIZE_SEND", "SETTLE_DISPATCH", "GET_DISPATCH_ATTEMPT", "ATTEMPT_STATUS",
		"INSPECT_ATTEMPT", "RECONCILE_ATTEMPT"},
		[]Operation{OpSeal, OpDrained, OpDecision, OpReserve, OpReserved,
			OpBegin, OpAuthorize, OpSettle, OpGetAttempt, OpStatus, OpInspect, OpReconcile})
	require.Equal(t, 32, len(Digest{}))
	pinFields(t, Producer{}, "Workload string Release string PodUID string BootID string KeyID string")
	pinFields(t, Certification{}, "Issuer string IssuerKeyID string Tenant string Incarnation uint Producer Producer "+
		"PublicKey string Operation Operation Audience string IssuedAt time.Time ValidUntil time.Time Signature string")
	pinFields(t, Envelope[Drained]{}, "Certificate Certification IssuedAt time.Time ValidUntil time.Time Body Drained Signature string")
	pinFields(t, Binding{}, "Activation control.PolicyStamp Incarnation uint PlacementGroup int32 PlacementEpoch int64 "+
		"DMErasureEpoch int64 CDErasureEpoch int64 GateSequence int64 RequestID string")
}

func TestAttemptContract(t *testing.T) {
	// No mutable command, holder or verdict references. A copy must retain
	// its complete identity even if the next attempt changes only one field.
	original := Attempt{}
	for _, mutate := range []func(*Attempt){
		func(a *Attempt) { a.Request.Binding.DMErasureEpoch++ },
		func(a *Attempt) { a.Request.Binding.CDErasureEpoch++ },
		func(a *Attempt) { a.Request.Binding.GateSequence++ },
		func(a *Attempt) { a.Holder.BootID = "replacement" },
		func(a *Attempt) { a.PayloadHash[0]++ },
		func(a *Attempt) { a.WinningNonce = "rotated" },
		func(a *Attempt) { a.Admission.DeviceCoverage.Generation++ },
	} {
		copy := original
		mutate(&copy)
		require.True(t, original != copy)
	}
	pinFields(t, ReserveRequest{}, "Binding Binding CommandToken string PreviousNonce string Transport Transport Site Site")
	pinFields(t, Admission{}, "Generation int64 FloorCoverageEpoch int64 DeviceCoverage control.DeviceCoverageVersion "+
		"CoverageEpoch string Result control.Outcome ClaimToken string ObservedAt time.Time ValidUntil time.Time")
	pinFields(t, Attempt{}, "Request ReserveRequest ReservationID string Number int64 Holder Producer CommandID uint "+
		"CreatedAt time.Time DeviceID uint64 DeviceToken string Point string Effect control.Effect PayloadHash Digest "+
		"PreviousStatus string WinningNonce string Admission Admission StartBefore time.Time")
}

func TestSettlementContract(t *testing.T) {
	require.Equal(t, []AttemptState{"RESERVED", "IN_FLIGHT", "UNKNOWN", "NOT_SENT", "HANDED_OFF"},
		[]AttemptState{Reserved, InFlight, Unknown, NotSent, HandedOff})
	require.Equal(t, Unknown, AttemptState(Indeterminate))
	require.Equal(t, NotSent, AttemptState(DefinitiveNoSend))
	require.Equal(t, HandedOff, AttemptState(ConfirmedHandoff))
	pinFields(t, Settlement{}, "Attempt Attempt SendHash Digest Outcome Outcome Rejected bool EvidenceHash Digest")
	pinFields(t, AttemptQuery{}, "Binding Binding Nonce string")
	pinFields(t, Proof{}, "Source string Record string ReadAt time.Time")
	pinFields(t, Reconciliation{}, "Attempt Attempt Outcome Outcome Rejected bool Delivery Proof HolderStopped Proof "+
		"Disposition Disposition Decision *SignedOperatorDecision")
	pinFields(t, Disposition{}, "Kind DispositionKind DecisionID string Quiescence QuiescenceKind DecisionHash Digest")
	pinFields(t, OperatorDecision{}, "DecisionID string Attempt Attempt SendHash Digest Quiescence QuiescenceKind "+
		"Termination Proof Actor string Reason string Incident string EvidenceChecked string")
	pinFields(t, SignedOperatorDecision{}, "Issuer string IssuerKeyID string Audience string IssuedAt time.Time "+
		"ValidUntil time.Time Body OperatorDecision Signature string")
	pinFields(t, BeginReview{}, "Query AttemptQuery SendHash Digest WireHash Digest Attempts []Attempt")
	pinFields(t, ListUnresolvedRequest{}, "Binding Binding Cursor string Limit int")
	pinFields(t, ListUnresolvedReply{}, "Request ListUnresolvedRequest References []Binding NextCursor string")
	require.Equal(t, "dispatch-reconciler", WorkloadReconciler)
	require.Equal(t, "DISPATCH_ATTEMPT_UNRESOLVED", PurgeHeldReason)
	require.Equal(t, 16<<10, MaxProofBytes)
	pinFields(t, Status{}, "Attempt Attempt State AttemptState Nonce string Disposition Disposition")
}

func TestReservationContract(t *testing.T) {
	require.Equal(t, []Transport{"mqtt", "lwm2m", "sparkplug", "lpwan", "http_pull"},
		[]Transport{MQTT, LwM2M, Sparkplug, LPWAN, HTTPPull})
	require.Equal(t, []Site{"MQTT", "LWM2M_LIVE", "LWM2M_WAKE", "SPARKPLUG_LIVE", "SPARKPLUG_WAKE", "LPWAN", "HTTP_PULL"},
		[]Site{SiteMQTT, SiteLwM2MLive, SiteLwM2MWake, SiteSparkplugLive, SiteSparkplugWake, SiteLPWAN, SiteHTTPPull})
	require.Equal(t, []int{64, 16, 16, 768 << 10}, []int{MaxPerTenant, MaxPerDevice, MaxPullBatch, MaxPullBytes})
	pinFields(t, Reservation{}, "Attempt Attempt Remaining time.Duration")
	pinFields(t, Send{}, "Attempts []Attempt WireHash Digest")
	pinFields(t, Authorization{}, "SendHash Digest Holder Producer Remaining time.Duration")
	pinInterface[Reservations, interface {
		ReserveDispatch(context.Context, Envelope[ReserveRequest]) (Envelope[Reservation], error)
		BeginSend(context.Context, Envelope[Send]) (SendOnce, error)
		SettleDispatch(context.Context, Envelope[Settlement]) (Envelope[Status], error)
		GetDispatchAttempt(context.Context, Envelope[Binding]) (Envelope[Status], error)
	}](t)
	pinInterface[Reconciler, interface {
		ListUnresolvedAttempts(context.Context, Envelope[ListUnresolvedRequest]) (Envelope[ListUnresolvedReply], error)
		InspectAttempt(context.Context, Envelope[AttemptQuery]) (Envelope[Status], error)
		ReviewBegin(context.Context, Envelope[AttemptQuery]) (Envelope[BeginReview], error)
		ReconcileAttempt(context.Context, Envelope[Reconciliation]) (Envelope[Status], error)
	}](t)
	pinInterface[SendOnce, interface {
		Authorization() Envelope[Authorization]
		Consume(func(time.Duration) error) error
	}](t)
}

func pinInterface[Actual, Expected any](t *testing.T) {
	t.Helper()
	got, want := reflect.TypeFor[Actual](), reflect.TypeFor[Expected]()
	require.True(t, got.Implements(want) && want.Implements(got), "%v must match %v", got, want)
}

// Pin both field names and types, including additions which could silently
// change what one signer covers. This is independent of 4A's wire encoding.
func pinFields(t *testing.T, value any, want string) {
	t.Helper()
	typ := reflect.TypeOf(value)
	var fields []string
	for f := range typ.Fields() {
		fields = append(fields, f.Name, strings.ReplaceAll(f.Type.String(), "handoff.", ""))
	}
	require.Equal(t, want, strings.Join(fields, " "), typ.String())
}
