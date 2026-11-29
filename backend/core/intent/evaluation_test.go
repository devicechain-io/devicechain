// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// evaluationVectorFile is testdata/vectors_evaluation.json, the pinned formats of the evaluation
// primitives. It is a file of its own so that it never conflicts with testdata/vectors.json. The
// rejected-observation digests were computed with sha256sum over the documented preimage, and
// the member-set bytes were written out by hand from the documented layout; nothing regenerates
// them. A change to either format must fail here and be made deliberately, because both are
// stored: the digest inside a plan's inputs digest, the member set on the runtime row.
type evaluationVectorFile struct {
	RejectedObservationDigests []struct {
		Code   string `json:"code"`
		Digest string `json:"digest"`
	} `json:"rejectedObservationDigests"`
	InvalidRejectionCodes []string `json:"invalidRejectionCodes"`
	Backoff               []struct {
		Step    int32 `json:"step"`
		Seconds int64 `json:"seconds"`
	} `json:"backoff"`
	MemberSets []struct {
		Name string  `json:"name"`
		IDs  []int64 `json:"ids"`
		Hex  string  `json:"hex"`
	} `json:"memberSets"`
	MalformedMemberSets []struct {
		Name string `json:"name"`
		Hex  string `json:"hex"`
	} `json:"malformedMemberSets"`
	JoinedLeft []struct {
		Prev   []int64 `json:"prev"`
		Cur    []int64 `json:"cur"`
		Joined int64   `json:"joined"`
		Left   int64   `json:"left"`
	} `json:"joinedLeft"`
}

func loadEvaluationVectors(t testing.TB) evaluationVectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "vectors_evaluation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v evaluationVectorFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if len(v.RejectedObservationDigests) < 4 || len(v.InvalidRejectionCodes) < 4 || len(v.Backoff) < 7 ||
		len(v.MemberSets) < 5 || len(v.MalformedMemberSets) < 10 || len(v.JoinedLeft) < 5 {
		t.Fatalf("testdata/vectors_evaluation.json is missing vectors: %d digests, %d invalid codes, %d backoff, "+
			"%d member sets, %d malformed, %d joined/left", len(v.RejectedObservationDigests), len(v.InvalidRejectionCodes),
			len(v.Backoff), len(v.MemberSets), len(v.MalformedMemberSets), len(v.JoinedLeft))
	}
	return v
}

// evaluationImpl is the set of functions the vectors judge. The real one is this package's; the
// negative control hands the same judge broken ones.
type evaluationImpl struct {
	rejected   func(string) (string, error)
	backoff    func(int32) (int64, error)
	encode     func([]int64) ([]byte, error)
	decode     func([]byte) ([]int64, error)
	joinedLeft func(prev, cur []int64) (int64, int64, error)
}

var realEvaluation = evaluationImpl{
	rejected: RejectedObservationDigest, backoff: BackoffSeconds,
	encode: EncodeMemberSet, decode: DecodeMemberSet, joinedLeft: JoinedLeft,
}

// judgeEvaluationVectors returns one line per vector impl disagrees with.
func judgeEvaluationVectors(v evaluationVectorFile, impl evaluationImpl) []string {
	var bad []string
	fail := func(format string, args ...any) { bad = append(bad, fmt.Sprintf(format, args...)) }
	for _, tc := range v.RejectedObservationDigests {
		if got, err := impl.rejected(tc.Code); err != nil || got != tc.Digest {
			fail("RejectedObservationDigest(%q) = %s, %v; want %s", tc.Code, got, err, tc.Digest)
		}
	}
	for _, code := range v.InvalidRejectionCodes {
		if got, err := impl.rejected(code); err == nil || got != "" {
			fail("RejectedObservationDigest(%q) = %q, %v; a malformed code must be refused", code, got, err)
		}
	}
	for _, tc := range v.Backoff {
		if got, err := impl.backoff(tc.Step); err != nil || got != tc.Seconds {
			fail("BackoffSeconds(%d) = %d, %v; want %d", tc.Step, got, err, tc.Seconds)
		}
	}
	for _, tc := range v.MemberSets {
		want, err := hex.DecodeString(tc.Hex)
		if err != nil {
			fail("%s: vector hex: %v", tc.Name, err)
			continue
		}
		if got, err := impl.encode(tc.IDs); err != nil || !bytes.Equal(got, want) {
			fail("%s: EncodeMemberSet(%v) = %x, %v; want %s", tc.Name, tc.IDs, got, err, tc.Hex)
		}
		if got, err := impl.decode(want); err != nil || !slices.Equal(got, tc.IDs) || got == nil {
			fail("%s: DecodeMemberSet(%s) = %v, %v; want %v", tc.Name, tc.Hex, got, err, tc.IDs)
		}
	}
	for _, tc := range v.MalformedMemberSets {
		raw, err := hex.DecodeString(tc.Hex)
		if err != nil {
			fail("%s: vector hex: %v", tc.Name, err)
			continue
		}
		if got, err := impl.decode(raw); !errors.Is(err, ErrMalformedMemberSet) || got != nil {
			fail("%s: DecodeMemberSet(%s) = %v, %v; want ErrMalformedMemberSet", tc.Name, tc.Hex, got, err)
		}
	}
	for _, tc := range v.JoinedLeft {
		joined, left, err := impl.joinedLeft(tc.Prev, tc.Cur)
		if err != nil || joined != tc.Joined || left != tc.Left {
			fail("JoinedLeft(%v, %v) = %d, %d, %v; want %d, %d", tc.Prev, tc.Cur, joined, left, err, tc.Joined, tc.Left)
		}
	}
	return bad
}

func TestPinnedEvaluationVectors(t *testing.T) {
	for _, line := range judgeEvaluationVectors(loadEvaluationVectors(t), realEvaluation) {
		t.Error(line)
	}
}

// TestEvaluationVectorsRejectBrokenImplementations is the negative control for the judge above:
// each plausible mistake, swapped in one at a time, must be caught by the pinned vectors. A judge
// that passed all of these would be checking nothing.
func TestEvaluationVectorsRejectBrokenImplementations(t *testing.T) {
	v := loadEvaluationVectors(t)
	plainSHA := func(code string) (string, error) { // no domain separation
		if !validStatusCode(code) {
			return "", errors.New("bad")
		}
		sum := sha256.Sum256([]byte(code))
		return "sha256:" + hex.EncodeToString(sum[:]), nil
	}
	acceptsAny := func(code string) (string, error) { // no code validation
		sum := sha256.Sum256([]byte(rejectedObservationDomain + code))
		return "sha256:" + hex.EncodeToString(sum[:]), nil
	}
	uncapped := func(step int32) (int64, error) { return int64(BackoffInitialSeconds) << min(step, 30), nil }
	offByOne := func(step int32) (int64, error) { return BackoffSeconds(step + 1) }
	absolute := func(ids []int64) ([]byte, error) { // ids not delta-coded
		out := []byte{memberSetVersion}
		out = binary.AppendUvarint(out, uint64(len(ids)))
		for _, id := range ids {
			out = binary.AppendUvarint(out, uint64(id))
		}
		return out, nil
	}
	lenient := func(b []byte) ([]int64, error) { // encoding/binary accepts overlong forms and trailing bytes
		if len(b) == 0 || b[0] != memberSetVersion {
			return nil, ErrMalformedMemberSet
		}
		count, n := binary.Uvarint(b[1:])
		if n <= 0 {
			return nil, ErrMalformedMemberSet
		}
		rest, ids, prev := b[1+n:], []int64{}, int64(0)
		for i := uint64(0); i < count; i++ {
			d, n := binary.Uvarint(rest)
			if n <= 0 {
				return nil, ErrMalformedMemberSet
			}
			rest, prev = rest[n:], prev+int64(d)
			ids = append(ids, prev)
		}
		return ids, nil
	}
	symmetricOnly := func(prev, cur []int64) (int64, int64, error) { // swaps joined and left
		j, l, err := JoinedLeft(prev, cur)
		return l, j, err
	}
	for name, broken := range map[string]func(*evaluationImpl){
		"digest without its domain":   func(i *evaluationImpl) { i.rejected = plainSHA },
		"digest of an unchecked code": func(i *evaluationImpl) { i.rejected = acceptsAny },
		"backoff never held":          func(i *evaluationImpl) { i.backoff = uncapped },
		"backoff one step ahead":      func(i *evaluationImpl) { i.backoff = offByOne },
		"ids not delta-coded":         func(i *evaluationImpl) { i.encode = absolute },
		"lenient decoder":             func(i *evaluationImpl) { i.decode = lenient },
		"joined and left swapped":     func(i *evaluationImpl) { i.joinedLeft = symmetricOnly },
	} {
		impl := realEvaluation
		broken(&impl)
		if bad := judgeEvaluationVectors(v, impl); len(bad) == 0 {
			t.Errorf("%s: the pinned vectors accept it", name)
		}
	}
}

// TestRejectedObservationDigestIsAnInputsDigestInput: the stand-in is accepted wherever an
// observation digest is, differs per code, and is not the digest of any observation, the empty
// one included.
func TestRejectedObservationDigestIsAnInputsDigestInput(t *testing.T) {
	// Every observation preimage line opens with a positive decimal device id; the domain must
	// open with something no such line can.
	if c := rejectedObservationDomain[0]; '0' <= c && c <= '9' || c == '-' || c == '+' {
		t.Fatalf("rejected-observation domain %q could begin an observation line", rejectedObservationDomain)
	}
	empty, err := ObservationDigest(nil)
	if err != nil {
		t.Fatal(err)
	}
	spec := vd(t, ValueTypeString, "spec") // any well-formed digest stands in for a spec digest
	seen := map[string]string{empty: "the empty observation"}
	for _, code := range []string{"TARGET_TOO_LARGE", "NOT_FOUND", "GROUP_NOT_VERSIONED", "X"} {
		d, err := RejectedObservationDigest(code)
		if err != nil {
			t.Fatal(err)
		}
		if !validDigest(d) {
			t.Errorf("RejectedObservationDigest(%q) = %q is not a well-formed digest", code, d)
		}
		if prev, dup := seen[d]; dup {
			t.Errorf("RejectedObservationDigest(%q) = %s, the same as %s", code, d, prev)
		}
		seen[d] = code
		if _, err := InputsDigest(spec, d, 0, CompilerBuild); err != nil {
			t.Errorf("InputsDigest refuses the stand-in for %q: %v", code, err)
		}
		if again, _ := RejectedObservationDigest(code); again != d {
			t.Errorf("RejectedObservationDigest(%q) is not deterministic", code)
		}
	}
}

func TestBackoffSeconds(t *testing.T) {
	prev := int64(0)
	for step := int32(0); step < 64; step++ {
		got, err := BackoffSeconds(step)
		if err != nil {
			t.Fatalf("BackoffSeconds(%d): %v", step, err)
		}
		if got < BackoffInitialSeconds || got > BackoffMaxSeconds || got < prev {
			t.Fatalf("BackoffSeconds(%d) = %d after %d; want non-decreasing within [%d, %d]",
				step, got, prev, BackoffInitialSeconds, BackoffMaxSeconds)
		}
		if got < BackoffMaxSeconds && got != 2*prev && step > 0 {
			t.Fatalf("BackoffSeconds(%d) = %d after %d; below the cap it doubles", step, got, prev)
		}
		prev = got
	}
	if got, err := BackoffSeconds(math.MaxInt32); err != nil || got != BackoffMaxSeconds {
		t.Errorf("BackoffSeconds(MaxInt32) = %d, %v; want %d", got, err, BackoffMaxSeconds)
	}
	for _, step := range []int32{-1, math.MinInt32} {
		if got, err := BackoffSeconds(step); err == nil || got != 0 {
			t.Errorf("BackoffSeconds(%d) = %d, %v; a negative step must be refused", step, got, err)
		}
	}
}

// TestMemberSetRoundTrip encodes random ascending sets, including ids at every varint width, and
// requires the decoder to return them exactly and encoding/binary to read the same varints.
func TestMemberSetRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(20261128, 5))
	for i := 0; i < 500; i++ {
		ids := randomMembers(r, r.IntN(300))
		enc, err := EncodeMemberSet(ids)
		if err != nil {
			t.Fatalf("EncodeMemberSet(%v): %v", ids, err)
		}
		dec, err := DecodeMemberSet(enc)
		if err != nil || !slices.Equal(dec, ids) {
			t.Fatalf("round trip of %v: got %v, %v", ids, dec, err)
		}
		// Independent reader: the bytes are encoding/binary's shortest-form uvarints.
		want := binary.AppendUvarint([]byte{memberSetVersion}, uint64(len(ids)))
		p := int64(0)
		for _, id := range ids {
			want = binary.AppendUvarint(want, uint64(id-p))
			p = id
		}
		if !bytes.Equal(enc, want) {
			t.Fatalf("EncodeMemberSet(%v) = %x; encoding/binary writes %x", ids, enc, want)
		}
	}
}

func randomMembers(r *rand.Rand, n int) []int64 {
	ids := make([]int64, 0, n)
	id := int64(0)
	for len(ids) < n {
		step := int64(1) + r.Int64N(int64(1)<<(7*r.IntN(9)))
		if id > math.MaxInt64-step {
			break
		}
		id += step
		ids = append(ids, id)
	}
	return ids
}

func TestEncodeMemberSetRefusesWhatAWalkCannotReturn(t *testing.T) {
	tooMany := make([]int64, MaxMemberSetSize+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	for name, ids := range map[string][]int64{
		"zero id":        {0},
		"negative id":    {-5, 1},
		"repeated id":    {1, 1},
		"descending ids": {2, 1},
		"over the cap":   tooMany,
	} {
		if got, err := EncodeMemberSet(ids); err == nil || got != nil {
			t.Errorf("%s: EncodeMemberSet = %x, %v; want a refusal", name, got, err)
		}
		if _, _, err := JoinedLeft(ids, nil); err == nil {
			t.Errorf("%s: JoinedLeft accepts it as the previous set", name)
		}
		if _, _, err := JoinedLeft(nil, ids); err == nil {
			t.Errorf("%s: JoinedLeft accepts it as the current set", name)
		}
	}
	// The cap itself is accepted, and the decoder refuses one member more even when every byte
	// the count promises is present.
	atCap, err := EncodeMemberSet(tooMany[:MaxMemberSetSize])
	if err != nil {
		t.Fatalf("EncodeMemberSet at the cap: %v", err)
	}
	if got, err := DecodeMemberSet(atCap); err != nil || len(got) != MaxMemberSetSize {
		t.Fatalf("DecodeMemberSet at the cap: %d members, %v", len(got), err)
	}
	over := binary.AppendUvarint([]byte{memberSetVersion}, uint64(MaxMemberSetSize+1))
	over = append(over, bytes.Repeat([]byte{1}, MaxMemberSetSize+1)...)
	if got, err := DecodeMemberSet(over); !errors.Is(err, ErrMalformedMemberSet) || got != nil {
		t.Errorf("DecodeMemberSet over the cap = %d members, %v; want ErrMalformedMemberSet", len(got), err)
	}
}

// TestDecodeMemberSetHasOneEncodingPerSet: every byte string the decoder accepts re-encodes to
// itself, so two stored sets are equal exactly when their bytes are. It mutates valid encodings
// one byte at a time and checks each one the decoder still accepts.
func TestDecodeMemberSetHasOneEncodingPerSet(t *testing.T) {
	r := rand.New(rand.NewPCG(20261128, 9))
	accepted := 0
	for i := 0; i < 400; i++ {
		enc, err := EncodeMemberSet(randomMembers(r, r.IntN(20)))
		if err != nil {
			t.Fatal(err)
		}
		mutated := slices.Clone(enc)
		switch r.IntN(3) {
		case 0:
			mutated[r.IntN(len(mutated))] ^= byte(1 << r.IntN(8))
		case 1:
			mutated = append(mutated, byte(r.IntN(256)))
		default:
			mutated = mutated[:r.IntN(len(mutated))]
		}
		ids, err := DecodeMemberSet(mutated)
		if err != nil {
			if !errors.Is(err, ErrMalformedMemberSet) {
				t.Fatalf("DecodeMemberSet(%x): %v is not ErrMalformedMemberSet", mutated, err)
			}
			continue
		}
		accepted++
		again, err := EncodeMemberSet(ids)
		if err != nil || !bytes.Equal(again, mutated) {
			t.Fatalf("DecodeMemberSet(%x) = %v, which re-encodes to %x, %v", mutated, ids, again, err)
		}
	}
	if accepted == 0 {
		t.Fatal("no mutation was accepted; the re-encoding check never ran")
	}
}

// TestJoinedLeftAgreesWithSets checks the merge walk against map arithmetic on random sets.
func TestJoinedLeftAgreesWithSets(t *testing.T) {
	r := rand.New(rand.NewPCG(20261128, 13))
	for i := 0; i < 300; i++ {
		universe := randomMembers(r, 1+r.IntN(80))
		pick := func() []int64 {
			var out []int64
			for _, id := range universe {
				if r.IntN(2) == 0 {
					out = append(out, id)
				}
			}
			return out
		}
		prev, cur := pick(), pick()
		in := map[int64]bool{}
		for _, id := range prev {
			in[id] = true
		}
		var wantJoined, wantLeft int64
		for _, id := range cur {
			if !in[id] {
				wantJoined++
			}
			delete(in, id)
		}
		for _, id := range prev {
			if !slices.Contains(cur, id) {
				wantLeft++
			}
		}
		joined, left, err := JoinedLeft(prev, cur)
		if err != nil || joined != wantJoined || left != wantLeft {
			t.Fatalf("JoinedLeft(%v, %v) = %d, %d, %v; want %d, %d", prev, cur, joined, left, err, wantJoined, wantLeft)
		}
	}
}
