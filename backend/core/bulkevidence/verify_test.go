// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
)

var pinnedExpected = Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-1"}

func TestTransferChecksCompleteFramingAndBinding(t *testing.T) {
	for _, tc := range []struct {
		body   string
		tenant string
		change string
		want   error
	}{
		{goldenBundle, "tenant-a", "change-1", nil},
		{goldenBundle, "tenant-b", "change-1", ErrTenant},
		{goldenBundle, "tenant-a", "change-2", ErrChange},
		{strings.TrimSuffix(goldenBundle, "\n"), "tenant-a", "change-1", ErrFraming},
		{goldenBundle + "x", "tenant-a", "change-1", ErrFraming},
	} {
		if err := CheckFraming(strings.NewReader(tc.body), tc.tenant, tc.change); !errors.Is(err, tc.want) {
			t.Fatalf("transfer check returned %v, want %v", err, tc.want)
		}
	}
}

func readTrust(t *testing.T, text string) Trust {
	t.Helper()
	trust, err := ParseTrust(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return trust
}

func TestTruncatedMagic(t *testing.T) {
	_, err := Verify(strings.NewReader("DC-BULK-EVIDENCE/1"), Trust{}, Expected{})
	if !errors.Is(err, ErrFraming) {
		t.Fatalf("Verify returned %v, want invalid evidence framing", err)
	}
}

func TestGoldenVector(t *testing.T) {
	trust := readTrust(t, goldenTrust+"\n")
	got, err := Verify(strings.NewReader(goldenBundle), trust, pinnedExpected)
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.IssuerID != pinnedExpected.IssuerID || got.Manifest.TenantID != pinnedExpected.TenantID ||
		got.Manifest.ChangeToken != pinnedExpected.ChangeToken || got.Manifest.CapturedAt != "2026-12-05T12:34:56.123456000Z" ||
		got.EvidenceState != "OPEN" || !got.Unsettled || got.TrustBundleID != digestString(sha256.Sum256([]byte(goldenTrust))) {
		t.Fatalf("unexpected verified facts: %+v", got)
	}
	input, err := SigningInput(got.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if want := "DeviceChain bulk-change evidence v1\x00" + goldenManifest; string(input) != want {
		t.Fatalf("signing input changed: %q", input)
	}
	var line Target
	if err := decodeCanonical([]byte(goldenRecords()[2]), &line); err != nil || line.PostedRevision == nil || *line.PostedRevision != 9007199254740993 {
		t.Fatalf("64-bit revision was not preserved: %+v (%v)", line, err)
	}
}

func TestTamperAndFraming(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	lastLF := len(goldenBundle) - 1
	trailer := strings.LastIndexByte(goldenBundle[:lastLF], '\n') + 1
	for _, tc := range []struct {
		name string
		file string
		want error
	}{
		{"canonical body edit", replace(t, goldenBundle, "9007199254740993", "9007199254740992"), ErrIntegrity},
		{"canonical signature edit", flipSignature(t, goldenBundle), ErrSignature},
		{"wrong format", replace(t, goldenBundle, "DC-BULK-EVIDENCE/1", "DC-BULK-EVIDENCE/2"), ErrFraming},
		{"inside body line", goldenBundle[:strings.Index(goldenBundle, "postedRevision")+2], ErrFraming},
		{"before trailer", goldenBundle[:trailer], ErrFraming},
		{"inside trailer", goldenBundle[:trailer+8], ErrFraming},
		{"missing final LF", goldenBundle[:lastLF], ErrFraming},
		{"trailing byte", goldenBundle + "x", ErrFraming},
		{"second trailer", goldenBundle + goldenBundle[trailer:], ErrFraming},
		{"extra final LF", goldenBundle + "\n", ErrFraming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFailure(t, tc.file, trust, pinnedExpected, tc.want)
		})
	}
}

func TestPinnedIdentity(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	assertFailure(t, goldenBundle, trust, Expected{IssuerID: "instance-1", TenantID: "tenant-b"}, ErrTenant)
	assertFailure(t, goldenBundle, trust, Expected{IssuerID: "instance-2", TenantID: "tenant-a"}, ErrIssuer)
	assertFailure(t, goldenBundle, trust, Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-2"}, ErrChange)
	assertFailure(t, goldenBundle, readTrust(t, replace(t, goldenTrust, "instance-1", "instance-2")), pinnedExpected, ErrIssuer)
	if _, err := Verify(strings.NewReader(goldenBundle), trust, Expected{IssuerID: "instance-1", TenantID: "tenant-a"}); err != nil {
		t.Fatalf("optional change pin: %v", err)
	}
}

func TestSignedClaimsEvidence(t *testing.T) {
	rows := goldenRecords()
	rows[0] = replace(t, rows[0], `"driverProtocol":1`, `"driverProtocol":2`)
	if _, err := Verify(strings.NewReader(sign(t, rows, nil)), readTrust(t, goldenTrust), pinnedExpected); err != nil {
		t.Fatal(err)
	}
}

func TestSignedMalformedBody(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	for _, tc := range []struct {
		name string
		row  int
		old  string
		new  string
		want error
	}{
		{"duplicate key", 0, `"unsettled":true`, `"unsettled":true,"unsettled":true`, ErrSchema},
		{"invalid UTF-8", 0, "Configuration audit", "Configuration \xff", ErrSchema},
		{"unpaired surrogate", 0, "Configuration audit", `Configuration \ud800`, ErrSchema},
		{"object order", 0, `"evidenceState":"OPEN","executionEpoch":3`, `"executionEpoch":3,"evidenceState":"OPEN"`, ErrSchema},
		{"whitespace", 0, `{"`, `{ "`, ErrSchema},
		{"escaped printable character", 0, "Configuration audit", `\u0043onfiguration audit`, ErrSchema},
		{"missing mandatory null", 2, `"settlement":null,`, "", ErrSchema},
		{"unknown line image", 2, `"reasonCode":null,`, `"prior":"before-image","reasonCode":null,`, ErrSchema},
		{"unknown free text", 8, `"kind":"VERDICT",`, `"kind":"VERDICT","note":"free text",`, ErrSchema},
		{"unknown auth material", 1, `"activatedAt":`, `"actorSession":"secret","activatedAt":`, ErrSchema},
		{"unknown nested field", 1, `"reversalOf":null`, `"reversalOf":null,"unexpected":1`, ErrSchema},
		{"unknown record", 2, `"type":"target"`, `"type":"other"`, ErrSchema},
		{"unknown driver protocol", 0, `"driverProtocol":1`, `"driverProtocol":3`, ErrSchema},
		{"unknown operation kind", 0, `"kind":"config.set"`, `"kind":"config.other"`, ErrSchema},
		{"unknown target kind", 0, `"targetKind":"DEVICE_LIST"`, `"targetKind":"LIVE_GROUP"`, ErrSchema},
		{"unknown dispatch", 0, `"dispatchState":"DISPATCHED"`, `"dispatchState":"READY"`, ErrSchema},
		{"unknown evidence state", 0, `"evidenceState":"OPEN","executionEpoch"`, `"evidenceState":"MISSING","executionEpoch"`, ErrSchema},
		{"open marked settled", 0, `"unsettled":true`, `"unsettled":false`, ErrSchema},
		{"wrong normalized value type", 0, `"valueType":"STRING"`, `"valueType":"FLOAT"`, ErrSchema},
		{"negative limit", 0, `"maxPostsPerSecond":10`, `"maxPostsPerSecond":-1`, ErrSchema},
		{"invalid request digest", 0, `"requestDigest":"sha256:`, `"requestDigest":"SHA256:`, ErrSchema},
		{"wrong time precision", 0, `"createdAt":"2026-12-05T12:34:56.123456000Z"`, `"createdAt":"2026-12-05T12:34:56.123456Z"`, ErrSchema},
		{"wrong time zone", 0, `"createdAt":"2026-12-05T12:34:56.123456000Z"`, `"createdAt":"2026-12-05T12:34:56.123456000+00:00"`, ErrSchema},
		{"int64 overflow", 2, "9007199254740993", "9223372036854775808", ErrSchema},
		{"exponent", 2, "9007199254740993", "9e15", ErrSchema},
		{"number token bound", 2, "9007199254740993", "1e0000000000000000000", ErrLimit},
		{"depth bound", 0, `"grantee":"Chao"`, `"grantee":` + strings.Repeat("[", 16) + "null" + strings.Repeat("]", 16), ErrLimit},
		{"wrong active contract version", 0, `"contractVersion":1`, `"contractVersion":2`, ErrSchema},
		{"contract digest", 1, `"maxPostsPerSecond":10`, `"maxPostsPerSecond":11`, ErrIntegrity},
		{"approval metadata", 1, `"approvalKind":"HUMAN_DIRECT"`, `"approvalKind":"NONE"`, ErrSchema},
		{"different signed intent", 0, `"key":"greeting"`, `"key":"another"`, ErrIntegrity},
		{"gap in ordinals", 4, `"ordinal":3`, `"ordinal":4`, ErrSchema},
		{"redacted token disclosure", 2, `"redacted":false`, `"redacted":true`, ErrSchema},
		{"unknown posting state", 2, `"posting":"POSTED"`, `"posting":"LOST"`, ErrSchema},
		{"settlement without posting", 3, `"posting":"POSTED"`, `"posting":"SKIPPED"`, ErrSchema},
		{"unknown settlement", 3, `"settlement":"RESOLVED_FAILED"`, `"settlement":"LOST"`, ErrSchema},
		{"unknown basis", 3, "REPORT_LOG", "RAW_LOG", ErrSchema},
		{"negative attempts", 2, `"attempts":1`, `"attempts":-1`, ErrSchema},
		{"missing target resolution", 3, `"resolutionEvent":3`, `"resolutionEvent":2`, ErrSchema},
		{"event gap", 5, `"ref":1`, `"ref":2`, ErrSchema},
		{"unknown event kind", 5, `"kind":"START"`, `"kind":"UNKNOWN"`, ErrSchema},
		{"event targets absent ordinal", 8, `"ordinal":2`, `"ordinal":4`, ErrSchema},
		{"event targets absent contract", 5, `"contractVersion":1`, `"contractVersion":3`, ErrSchema},
		{"event forward reference", 8, `"refEvent":3`, `"refEvent":5`, ErrSchema},
		{"tenant disagreement", 0, "tenant-a", "tenant-b", ErrIntegrity},
		{"issuer disagreement", 0, "instance-1", "instance-2", ErrIntegrity},
		{"change disagreement", 0, "change-1", "change-2", ErrIntegrity},
		{"capture time disagreement", 0, `"capturedAt":"2026-12-05T12:34:56.123456000Z"`, `"capturedAt":"2026-12-05T12:34:56.123457000Z"`, ErrIntegrity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := goldenRecords()
			rows[tc.row] = replace(t, rows[tc.row], tc.old, tc.new)
			assertFailure(t, sign(t, rows, nil), trust, pinnedExpected, tc.want)
		})
	}
}

func TestSignedOrderAndCounts(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	rows := goldenRecords()
	duplicateContract := append(append([]string(nil), rows[:2]...), rows[1])
	duplicateContract = append(duplicateContract, rows[2:]...)
	movedContract := append([]string{rows[0], rows[2], rows[1]}, rows[3:]...)
	movedTarget := append(append([]string(nil), rows[:4]...), rows[5], rows[4])
	movedTarget = append(movedTarget, rows[6:]...)
	missingTarget := append(append([]string(nil), rows[:4]...), rows[5:]...)
	for _, tc := range []struct {
		name string
		rows []string
		want error
	}{
		{"duplicate contract version", duplicateContract, ErrSchema},
		{"contract after target", movedContract, ErrSchema},
		{"target after event", movedTarget, ErrSchema},
		{"header target count", missingTarget, ErrIntegrity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFailure(t, sign(t, tc.rows, nil), trust, pinnedExpected, tc.want)
		})
	}

	for _, tc := range []struct {
		name string
		edit func(*Manifest)
		want error
	}{
		{"manifest target count", func(m *Manifest) { m.Counts.Targets-- }, ErrIntegrity},
		{"manifest contract count", func(m *Manifest) { m.Counts.Contracts++ }, ErrIntegrity},
		{"manifest event count", func(m *Manifest) { m.Counts.Events++ }, ErrIntegrity},
		{"manifest header count", func(m *Manifest) { m.Counts.Headers++ }, ErrIntegrity},
		{"manifest body length", func(m *Manifest) { m.BodyBytes-- }, ErrIntegrity},
		{"manifest body digest", func(m *Manifest) { m.BodySHA256 = m.KeyID }, ErrIntegrity},
		{"manifest format version", func(m *Manifest) { m.Version++ }, ErrSchema},
		{"manifest algorithm", func(m *Manifest) { m.Algorithm = "Ed25519ph" }, ErrSchema},
		{"unknown key", func(m *Manifest) { m.KeyID = m.BodySHA256 }, ErrTrust},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFailure(t, sign(t, goldenRecords(), tc.edit), trust, pinnedExpected, tc.want)
		})
	}
	t.Run("uncanonical trailer", func(t *testing.T) {
		assertFailure(t, replace(t, goldenBundle, `{"manifest":`, `{ "manifest":`), trust, pinnedExpected, ErrSchema)
	})
	t.Run("unknown extra record", func(t *testing.T) {
		rows := append(goldenRecords(), `{"type":"unexpected"}`)
		assertFailure(t, sign(t, rows, nil), trust, pinnedExpected, ErrSchema)
	})
	t.Run("unknown evidence state with consistent flag", func(t *testing.T) {
		rows := goldenRecords()
		rows[0] = replace(t, rows[0], `"evidenceState":"OPEN"`, `"evidenceState":"MISSING"`)
		rows[0] = replace(t, rows[0], `"unsettled":true`, `"unsettled":false`)
		assertFailure(t, sign(t, rows, nil), trust, pinnedExpected, ErrSchema)
	})
	t.Run("wrong first record kind", func(t *testing.T) {
		rows := goldenRecords()
		rows[0] = replace(t, rows[0], `"type":"header"`, `"type":"other"`)
		file := sign(t, rows, func(m *Manifest) { m.Counts.Headers = 1 })
		assertFailure(t, file, trust, pinnedExpected, ErrSchema)
	})
	t.Run("plan reference", func(t *testing.T) {
		changed := goldenRecords()
		h := Header{}
		if err := json.Unmarshal([]byte(changed[0]), &h); err != nil {
			t.Fatal(err)
		}
		changed[0] = replace(t, changed[0], h.PlanDigest, h.RequestDigest)
		assertFailure(t, sign(t, changed, nil), trust, pinnedExpected, ErrIntegrity)
	})
	t.Run("active digest", func(t *testing.T) {
		changed := goldenRecords()
		h := Header{}
		if err := json.Unmarshal([]byte(changed[0]), &h); err != nil {
			t.Fatal(err)
		}
		changed[0] = replace(t, changed[0], h.ContractDigest, h.RequestDigest)
		assertFailure(t, sign(t, changed, nil), trust, pinnedExpected, ErrIntegrity)
	})
}

func TestClosedAndRedacted(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	rows := goldenRecords()
	rows[0] = replace(t, rows[0], `"evidenceState":"OPEN"`, `"evidenceState":"CLOSED"`)
	rows[0] = replace(t, rows[0], `"unsettled":true`, `"unsettled":false`)
	assertFailure(t, sign(t, rows, nil), trust, pinnedExpected, ErrSchema)

	rows[2] = replace(t, rows[2], `"redacted":false`, `"redacted":true`)
	rows[2] = replace(t, rows[2], `"settlement":null`, `"settlement":"AMBIGUOUS"`)
	rows[2] = replace(t, rows[2], `"targetToken":"device-1"`, `"targetToken":null`)
	rows[2] = replace(t, rows[2], `"reasonCode":null`, `"reasonCode":"TARGET_ERASED"`)
	rows[0] = replace(t, rows[0], `"dispatchState":"DISPATCHED"`, `"dispatchState":"ABORTED"`)
	result, err := Verify(strings.NewReader(sign(t, rows, nil)), trust, pinnedExpected)
	if err != nil || result.EvidenceState != "CLOSED" || result.Unsettled {
		t.Fatalf("closed redacted bundle: %+v, %v", result, err)
	}
}

func TestSignedOTAVariant(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	rows := goldenRecords()[:3]
	var header Header
	var contract Contract
	if err := json.Unmarshal([]byte(rows[0]), &header); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(rows[1]), &contract); err != nil {
		t.Fatal(err)
	}
	canonical := func(value any) string {
		t.Helper()
		raw, err := ledger.Canonical(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	header.Kind, header.DriverProtocol, header.TargetCount = "ota.assign", 4, 1
	header.EvidenceState, header.Unsettled = "CLOSED", false
	header.Intent = json.RawMessage(canonical(OTAIntent{ArtifactID: "72", ArtifactToken: "firmware",
		Digest: header.RequestDigest, Component: "firmware", MinimumTrust: "SIGNED", SignerToken: "signer", MaxInFlight: 1}))
	b := &contract.Body
	b.Kind, b.Intent = header.Kind, header.Intent
	digest, err := ledger.ContractDigest(ledger.ContractDigestInput{V: b.V, Kind: b.Kind, Intent: b.Intent,
		PlanDigest: b.PlanDigest, Safety: ledger.Safety(b.Safety), Overrides: ledger.Overrides(b.Overrides), Approval: ledger.Approval(b.Approval)})
	if err != nil {
		t.Fatal(err)
	}
	header.ContractDigest, contract.Digest = digest, digest
	target := Target{Type: "target", Ordinal: 1, Posting: "POSTED", Redacted: true}
	rows[0], rows[1], rows[2] = canonical(header), canonical(contract), canonical(target)
	if _, err := Verify(strings.NewReader(sign(t, rows, nil)), trust, pinnedExpected); err != nil {
		t.Fatal(err)
	}
	t.Run("wrong protocol", func(t *testing.T) {
		header := header
		header.DriverProtocol = 2
		changed := []string{canonical(header), rows[1], rows[2]}
		assertFailure(t, sign(t, changed, nil), trust, pinnedExpected, ErrSchema)
	})
	t.Run("redacted attempt reference", func(t *testing.T) {
		attempt := "attempt"
		target.OTAAttemptToken = &attempt
		changed := []string{rows[0], rows[1], canonical(target)}
		assertFailure(t, sign(t, changed, nil), trust, pinnedExpected, ErrSchema)
	})
}

func TestAnIntentsBulkChangeVerifiesUnderItsStandingApproval(t *testing.T) {
	trust := readTrust(t, goldenTrust)
	build := func(protocol, kind string) []string {
		rows := goldenRecords()
		var contract Contract
		if err := json.Unmarshal([]byte(rows[1]), &contract); err != nil {
			t.Fatal(err)
		}
		b := contract.Body
		digest, err := ledger.ContractDigest(ledger.ContractDigestInput{V: b.V, Kind: b.Kind, Intent: b.Intent, PlanDigest: b.PlanDigest,
			Safety: ledger.Safety(b.Safety), Overrides: ledger.Overrides(b.Overrides), Approval: ledger.Approval{Kind: kind, PolicyVersion: 1}})
		if err != nil {
			t.Fatal(err)
		}
		rows[0] = replace(t, replace(t, rows[0], `"driverProtocol":1`, `"driverProtocol":`+protocol), contract.Digest, digest)
		rows[1] = strings.ReplaceAll(replace(t, rows[1], contract.Digest, digest), "HUMAN_DIRECT", kind)
		return rows
	}
	if _, err := Verify(strings.NewReader(sign(t, build("6", "INTENT_STANDING"), nil)), trust, pinnedExpected); err != nil {
		t.Fatal(err)
	}
	// Neither may be read as the other: who authorized the change is part of the evidence.
	assertFailure(t, sign(t, build("6", "HUMAN_DIRECT"), nil), trust, pinnedExpected, ErrSchema)
	assertFailure(t, sign(t, build("1", "INTENT_STANDING"), nil), trust, pinnedExpected, ErrSchema)
}

func TestTrustLifecycle(t *testing.T) {
	const activated = `"activatedAt":"2026-01-01T00:00:00.000000000Z"`
	const retired = `"retiredAt":null`
	const revoked = `"revokedAt":null`
	const signingTime = `"2026-12-05T12:34:57.000000000Z"`
	for _, tc := range []struct {
		name string
		old  string
		new  string
	}{
		{"not active yet", activated, `"activatedAt":"2026-12-05T12:34:58.000000000Z"`},
		{"pending", activated, `"activatedAt":null`},
		{"at retirement", retired, `"retiredAt":` + signingTime},
		{"compromised", `"compromised":false`, `"compromised":true`},
		{"revoked after signing", revoked, `"revokedAt":"2027-01-01T00:00:00.000000000Z"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trust := readTrust(t, replace(t, goldenTrust, tc.old, tc.new))
			assertFailure(t, goldenBundle, trust, pinnedExpected, ErrTrust)
		})
	}
	for _, doc := range []string{
		replace(t, goldenTrust, retired, `"retiredAt":"2027-01-01T00:00:00.000000000Z"`),
		replace(t, goldenTrust, activated, `"activatedAt":`+signingTime),
	} {
		trust := readTrust(t, doc)
		result, err := Verify(strings.NewReader(goldenBundle), trust, pinnedExpected)
		if err != nil || result.TrustBundleID != digestString(sha256.Sum256([]byte(doc))) {
			t.Fatalf("archived trust: %+v, %v", result, err)
		}
	}
}

func TestMalformedTrust(t *testing.T) {
	key := strings.SplitN(goldenTrust, "[", 2)[1]
	key = strings.SplitN(key, "]", 2)[0]
	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"unknown trust version", replace(t, goldenTrust, `"version":1`, `"version":2`)},
		{"empty issuer", replace(t, goldenTrust, "instance-1", "")},
		{"empty keys", replace(t, goldenTrust, key, "")},
		{"key ID mismatch", replace(t, goldenTrust, "sha256:", "sha256:0")},
		{"invalid public key", replace(t, goldenTrust, `"publicKey":"`, `"publicKey":"!`)},
		{"duplicate key", replace(t, goldenTrust, key, key+","+key)},
		{"end before activation", replace(t, goldenTrust, `"retiredAt":null`, `"retiredAt":"2025-01-01T00:00:00.000000000Z"`)},
		{"unknown key property", replace(t, goldenTrust, `"revokedAt":null`, `"revokedAt":null,"secret":null`)},
		{"trailing data", goldenTrust + "\nX"},
		{"too large", strings.Repeat(" ", MaxRecordSize+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseTrust(strings.NewReader(tc.doc)); !errors.Is(err, ErrTrust) {
				t.Fatalf("ParseTrust returned %v, want %v", err, ErrTrust)
			}
		})
	}
}

func TestTrustSizeBeforeParsing(t *testing.T) {
	r := strings.NewReader(strings.Repeat(" ", MaxRecordSize+1))
	if _, err := ParseTrust(r); err == nil || !strings.Contains(err.Error(), "bundle too large") {
		t.Fatalf("ParseTrust returned %v, want bundle size refusal", err)
	}
}

func TestJSONRejectsInvalidUTF8BeforeDecoding(t *testing.T) {
	if err := checkJSON([]byte{'"', 0xff, '"'}); !errors.Is(err, ErrSchema) {
		t.Fatalf("checkJSON returned %v, want invalid UTF-8 refusal", err)
	}
}

func TestVerifierLimits(t *testing.T) {
	f := frameReader{reader: bufio.NewReader(strings.NewReader(strings.Repeat("x", MaxRecordSize+1) + "\n"))}
	if _, err := f.line(); !errors.Is(err, ErrLimit) {
		t.Fatalf("record limit: %v", err)
	}
	f = frameReader{reader: bufio.NewReader(strings.NewReader("x\n")), total: MaxFileSize - 1}
	if _, err := f.line(); !errors.Is(err, ErrLimit) {
		t.Fatalf("file limit: %v", err)
	}

	var s bodyState
	s.counts.Targets = MaxTargets
	if err := s.addTarget(Target{Ordinal: MaxTargets + 1, Posting: "REFUSED"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("target limit: %v", err)
	}
	s.counts.Events = MaxEvents
	if err := s.addEvent(Event{Ref: MaxEvents + 1, Kind: "CREATE"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("event limit: %v", err)
	}
	header := replace(t, goldenRecords()[0], `"targetCount":3`, `"targetCount":10001`)
	if err := s.readHeader([]byte(header)); !errors.Is(err, ErrLimit) {
		t.Fatalf("header target limit: %v", err)
	}
}

func assertFailure(t *testing.T, file string, trust Trust, expected Expected, want error) {
	t.Helper()
	got, err := Verify(strings.NewReader(file), trust, expected)
	if !errors.Is(err, want) || got != (Result{}) {
		t.Fatalf("Verify returned %+v, %v, want zero result and %v", got, err, want)
	}
}

func goldenRecords() []string {
	lines := strings.Split(strings.TrimSuffix(goldenBundle, "\n"), "\n")
	return lines[1 : len(lines)-1]
}

func sign(t *testing.T, rows []string, edit func(*Manifest)) string {
	t.Helper()
	body := Magic + strings.Join(rows, "\n") + "\n"
	var m Manifest
	if err := json.Unmarshal([]byte(goldenManifest), &m); err != nil {
		t.Fatal(err)
	}
	m.BodyBytes, m.BodySHA256 = int64(len(body)), digestString(sha256.Sum256([]byte(body)))
	m.Counts = Counts{}
	for _, row := range rows {
		var typ struct {
			Type string `json:"type"`
		}
		// Intentionally preserve malformed bytes and allow rows that the
		// fixture's simple count helper cannot decode.
		_ = json.Unmarshal([]byte(row), &typ)
		switch typ.Type {
		case "header":
			m.Counts.Headers++
		case "contract":
			m.Counts.Contracts++
		case "target":
			m.Counts.Targets++
		case "event":
			m.Counts.Events++
		}
	}
	if edit != nil {
		edit(&m)
	}
	input, err := SigningInput(m)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := hex.DecodeString(testSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), input)
	trailer, err := ledger.Canonical(Trailer{Type: "trailer", Manifest: m, Signature: base64.RawURLEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return body + string(trailer) + "\n"
}

func replace(t *testing.T, text, old, new string) string {
	t.Helper()
	if !strings.Contains(text, old) {
		t.Fatalf("fixture does not contain %q", old)
	}
	return strings.Replace(text, old, new, 1)
}

func flipSignature(t *testing.T, file string) string {
	t.Helper()
	const marker = `"signature":"`
	i := strings.Index(file, marker) + len(marker)
	if i < len(marker) {
		t.Fatal("fixture lacks signature")
	}
	b := byte('A')
	if file[i] == b {
		b = 'B'
	}
	return file[:i] + string(b) + file[i+1:]
}

func TestBase64URLCanonical(t *testing.T) {
	for _, s := range []string{"AA==", "AB", "A\n", "AAA"} {
		if _, err := decodeBase64URL(s, 1); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if b, err := decodeBase64URL("AA", 1); err != nil || !bytes.Equal(b, []byte{0}) {
		t.Errorf("decodeBase64URL(AA) = %v, %v", b, err)
	}
}

func TestReadErrorAfterTrailer(t *testing.T) {
	r := io.MultiReader(strings.NewReader(goldenBundle), failureReader{})
	_, err := Verify(r, readTrust(t, goldenTrust), pinnedExpected)
	if !errors.Is(err, ErrFraming) {
		t.Fatalf("end-of-stream read returned %v, want %v", err, ErrFraming)
	}
}

type failureReader struct{}

func (failureReader) Read([]byte) (int, error) { return 0, errors.New("test read failure") }

// The writer never signs before it captured, so a manifest that claims it did is refused
// even under an eligible key: otherwise a retained retired key could claim a capture after
// its retirement while dating its signature inside its interval.
func TestASignatureDatedBeforeItsCaptureIsRefused(t *testing.T) {
	trust := readTrust(t, goldenTrust+"\n")
	file := sign(t, goldenRecords(), func(m *Manifest) { m.SignedAt = "2026-12-05T12:34:56.123455999Z" })
	assertFailure(t, file, trust, pinnedExpected, ErrSchema)
	file = sign(t, goldenRecords(), func(m *Manifest) { m.SignedAt = m.CapturedAt })
	if _, err := Verify(strings.NewReader(file), trust, pinnedExpected); err != nil {
		t.Fatalf("a signature at the capture instant was refused: %v", err)
	}
}
