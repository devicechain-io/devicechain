// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/feed.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func reject(t *testing.T, doc, reason string) {
	t.Helper()
	got, err := ParseFeed(strings.NewReader(doc))
	if got != nil || err == nil {
		t.Fatalf("expected atomic rejection (%s)", reason)
	}
	var offset int64
	if _, scanErr := fmt.Sscanf(err.Error(), "byte %d:", &offset); scanErr != nil ||
		offset < 0 || offset > int64(len(doc)) || !strings.Contains(err.Error(), reason) {
		t.Fatalf("wrong refusal: %v", err)
	}
}

func TestFeedCanonicalPairs(t *testing.T) {
	got, err := ParseFeed(strings.NewReader(fixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "example workshop" || len(got.Pairs) != 2 ||
		got.Pairs[0].Package != "pkg:example/madeup@1" || got.Pairs[1].Package != "pkg:example/madeup@2" {
		t.Fatal("lost or repeated a pair")
	}
	a := got.Pairs[0].Advisory
	if a != got.Pairs[1].Advisory || a.ID != "blue" || strings.Join(a.Aliases, ",") != "lake,sky" ||
		a.Revision != "draft-two" || a.Severity != "high" || a.Fix != "try the next build" ||
		a.Published.String() != "2026-01-02 03:04:05 +0000 UTC" {
		t.Fatal("lost advisory metadata")
	}
}

func TestFeedRejectsPartialSnapshot(t *testing.T) {
	doc := fixture(t)
	reject(t, strings.Replace(doc, "true", "false", 1), "incomplete")
	reject(t, strings.Replace(doc, `"complete": true,`, "", 1), "incomplete")
	reject(t, strings.Replace(doc, `"count": 3`, `"count": 2`, 1), "count mismatch")
	reject(t, strings.Replace(doc, `"count": 3,`, "", 1), "count mismatch")
}

func TestFeedTruncation(t *testing.T) {
	doc := fixture(t)
	reject(t, doc[:len(doc)-1], "truncated object")
	for i := range len(doc) {
		reject(t, doc[:i], "")
	}
	for _, tail := range []string{"{}", " null", "x"} {
		reject(t, doc+tail, "trailing")
	}
}

func TestFeedContradictoryDuplicate(t *testing.T) {
	doc := fixture(t)
	for _, value := range []string{"draft-two", "try the next build", "sky"} {
		reject(t, strings.Replace(doc, value, value+"x", 1), "contradictory")
	}
	reject(t, strings.Replace(doc, "02T", "03T", 1), "contradictory")
}

func TestFeedAliasCollisions(t *testing.T) {
	for _, id := range []string{"sky", "green"} {
		reject(t, strings.Replace(fixture(t), "blue", id, 1), "alias collision")
	}
}

func TestFeedStrictFields(t *testing.T) {
	for _, edit := range [][2]string{
		{`"count"`, `"co\u0075nt":3,"count"`},
		{`"fix"`, `"f\u0069x":"red","fix"`},
		{`"source"`, `"Source"`},
		{`"blue"`, "null"},
		{`"high"`, `" "`},
		{"draft-two", "\xff"},
		{"2026-01-02T03:04:05Z", "yesterday"},
		{"pkg:example/madeup@1", "private input"},
	} {
		reject(t, strings.Replace(fixture(t), edit[0], edit[1], 1), "")
	}
}

func TestFeedRedacted(t *testing.T) {
	doc := strings.Replace(fixture(t), "pkg:EXAMPLE/madeup@1", "private input", 1)
	_, err := ParseFeed(strings.NewReader(doc))
	if err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), "invalid affected package") {
		t.Fatalf("unexpected refusal: %v", err)
	}
}

func TestFeedPairLimit(t *testing.T) {
	for _, n := range []int{50_000, 50_001} {
		var doc strings.Builder
		doc.WriteString(`{"complete":true,"source":"toy","advisories":[{"id":"a","severity":"low","revision":"one","published":"2026-01-02T03:04:05Z","affected":[`)
		for i := range n {
			if i > 0 {
				doc.WriteByte(',')
			}
			fmt.Fprintf(&doc, `"pkg:example/toy@%d"`, i)
		}
		fmt.Fprintf(&doc, `]}],"count":%d}`, n)
		if n > 50_000 {
			reject(t, doc.String(), "too many affected pairs")
			continue
		}
		got, err := ParseFeed(strings.NewReader(doc.String()))
		if err != nil || len(got.Pairs) != n {
			t.Fatalf("exact pair limit: %v", err)
		}
	}
}

type padding struct{ read int }

func (p *padding) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = ' '
	}
	p.read += len(b)
	return len(b), nil
}

func TestFeedReadFailure(t *testing.T) {
	got, err := ParseFeed(io.MultiReader(strings.NewReader(fixture(t)), failedRead{}))
	if got != nil || err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("read failure after complete object: %v", err)
	}
}

type failedRead struct{}

func (failedRead) Read([]byte) (int, error) { return 0, errors.New("private reader detail") }

func TestFeedByteLimit(t *testing.T) {
	doc := fixture(t)
	const limit = 20 << 20
	pad := new(padding)
	got, err := ParseFeed(io.MultiReader(strings.NewReader(doc), io.LimitReader(pad, int64(limit-len(doc)))))
	if err != nil || len(got.Pairs) != 2 {
		t.Fatalf("exact byte limit: %v", err)
	}
	pad.read = 0
	got, err = ParseFeed(io.MultiReader(strings.NewReader(doc), io.LimitReader(pad, 2*limit)))
	if got != nil || err == nil || !strings.Contains(err.Error(), "exceeds") || pad.read+len(doc) != limit+1 {
		t.Fatalf("oversized input: read %d padding bytes, err %v", pad.read, err)
	}
}

func TestFeedStringBytes(t *testing.T) {
	doc := fixture(t)
	for _, field := range []string{"example workshop", "blue", "sky", "draft-two", "try the next build", "pkg:example/madeup@1", "2026-01-02T03:04:05Z"} {
		value := strings.Repeat("\u00e9", 512)
		if strings.HasPrefix(field, "pkg:") {
			value = field + strings.Repeat("a", 1024-len(field))
		}
		over := value + "x"
		if strings.HasSuffix(field, "Z") {
			// RFC 3339 permits an arbitrary number of fractional digits.
			value = field[:19] + "." + strings.Repeat("0", 1003) + "Z"
			over = value[:1023] + "0Z"
		}
		if _, err := ParseFeed(strings.NewReader(strings.ReplaceAll(doc, field, value))); err != nil {
			t.Fatalf("%s at 1024 bytes: %v", field, err)
		}
		reject(t, strings.ReplaceAll(doc, field, over), "")
	}
}

func TestFeedBoundsWhatEveryPairStores(t *testing.T) {
	doc := fixture(t)
	aliases := func(n int) string {
		names := make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf(`"%0128d"`, i)
		}
		return strings.Replace(strings.Replace(doc, `"sky", "lake"`, strings.Join(names, ","), 1),
			`"lake", "sky"`, strings.Join(names, ","), 1)
	}
	if _, err := ParseFeed(strings.NewReader(aliases(maxAliasBytes / 128))); err != nil {
		t.Fatalf("an alias list at the limit was refused: %v", err)
	}
	reject(t, aliases(maxAliasBytes/128+1), "too many aliases")

	severity := func(n int) string {
		return strings.ReplaceAll(doc, `"high"`, `"`+strings.Repeat("h", n)+`"`)
	}
	if _, err := ParseFeed(strings.NewReader(severity(maxSeverityBytes))); err != nil {
		t.Fatalf("a severity at the limit was refused: %v", err)
	}
	reject(t, severity(maxSeverityBytes+1), "invalid severity")
}

func TestFeedDropsOuterSpaces(t *testing.T) {
	got, err := ParseFeed(strings.NewReader(strings.NewReplacer(`"id": "blue"`, `"id": " blue "`, `"sky"`, `" sky"`).Replace(fixture(t))))
	if err != nil {
		t.Fatal(err)
	}
	if a := got.Pairs[0].Advisory; a.ID != "blue" || strings.Join(a.Aliases, ",") != "lake,sky" {
		t.Fatalf("kept outer spaces: %q %q", a.ID, a.Aliases)
	}
}

func TestFeedBoundsRepeatedText(t *testing.T) {
	doc := func(n int) string {
		keys := make([]string, n)
		for i := range keys {
			keys[i] = fmt.Sprintf(`"pkg:example/toy@%d"`, i)
		}
		return fmt.Sprintf(`{"complete":true,"source":"workshop","revision":"1","count":%d,"advisories":[{"id":"blue",
			"aliases":[],"revision":"draft","published":"2026-01-02T03:04:05Z","severity":"high","fix":"%s","affected":[%s]}]}`,
			n, strings.Repeat("<", 1000), strings.Join(keys, ","))
	}
	each := len("blue") + len("draft") + 1000 + len("null")
	if _, err := ParseFeed(strings.NewReader(doc(maxStoredBytes / each / 2))); err != nil {
		t.Fatalf("a snapshot below the limit was refused: %v", err)
	}
	aliases := strings.Replace(doc(maxFeedPairs), `"aliases":[]`, `"aliases":["`+strings.Repeat("<", 1000)+`"]`, 1)
	reject(t, aliases, "snapshot too large to store")
}
