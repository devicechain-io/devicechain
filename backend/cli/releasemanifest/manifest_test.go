// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasemanifest

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	testRegistry = "ghcr.io/devicechain-io"
	testRelease  = "v1.16.0"
)

const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func dg(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }

var testSign = []SignItem{
	{Artifact: "device-management", Path: "device-management", Kind: KindImage},
	{Artifact: "operator", Path: "operator", Kind: KindImage},
	{Artifact: "frontend", Path: "frontend", Kind: KindImage},
	{Artifact: "chart", Path: "charts/devicechain", Kind: KindChart},
}

// writeRefs lays out the digest records the release's push jobs upload.
func writeRefs(t *testing.T, refs map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, ref := range refs {
		d := filepath.Join(dir, "ref-"+name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "ref.txt"), []byte(ref+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func goodRefs() map[string]string {
	return map[string]string{
		"device-management": testRegistry + "/device-management@" + dg('a'),
		"operator":          testRegistry + "/operator@" + dg('b'),
		"frontend":          testRegistry + "/frontend@" + dg('c'),
		"chart":             testRegistry + "/charts/devicechain@" + dg('d'),
	}
}

func TestGenerateRoundTrips(t *testing.T) {
	m, err := Generate(testRelease, testRegistry, testSign, writeRefs(t, goodRefs()))
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(stamp, testRelease)
	if err != nil {
		t.Fatal(err)
	}
	if c := got.Chart(); c.Repository != "charts/devicechain" || c.Digest != dg('d') {
		t.Errorf("chart = %+v", c)
	}
	imgs := got.Images()
	if len(imgs) != 3 || imgs[0].Name != "device-management" || imgs[1].Name != "frontend" || imgs[2].Name != "operator" {
		t.Errorf("images not every image in name order: %+v", imgs)
	}
	d1, _ := Digest(m)
	d2, _ := Digest(got)
	if d1 != d2 || !digestRE.MatchString(d1) {
		t.Errorf("digest changed across a round trip: %s vs %s", d1, d2)
	}
}

// The sign matrix's order is the workflow's business; the manifest is the same whatever it is.
func TestDigestIgnoresMatrixOrder(t *testing.T) {
	refs := writeRefs(t, goodRefs())
	a, err := Generate(testRelease, testRegistry, testSign, refs)
	if err != nil {
		t.Fatal(err)
	}
	rev := []SignItem{testSign[3], testSign[2], testSign[1], testSign[0]}
	b, err := Generate(testRelease, testRegistry, rev, refs)
	if err != nil {
		t.Fatal(err)
	}
	da, _ := Digest(a)
	db, _ := Digest(b)
	if da != db {
		t.Errorf("matrix order moved the digest: %s vs %s", da, db)
	}
	// ...and one digest changed is a different manifest.
	changed := goodRefs()
	changed["operator"] = testRegistry + "/operator@" + dg('e')
	c, err := Generate(testRelease, testRegistry, testSign, writeRefs(t, changed))
	if err != nil {
		t.Fatal(err)
	}
	if dc, _ := Digest(c); dc == da {
		t.Error("a changed image digest left the manifest digest unchanged")
	}
}

// Negative controls: each is the one-line change from the good layout that must refuse.
func TestGenerateRefuses(t *testing.T) {
	cases := map[string]struct {
		mutate func(refs map[string]string)
		sign   []SignItem
		want   string
	}{
		"missing record": {mutate: func(r map[string]string) { delete(r, "operator") }, want: "no digest record"},
		"record by tag": {mutate: func(r map[string]string) { r["operator"] = testRegistry + "/operator:v1.16.0" },
			want: "not by digest"},
		"record in another repository": {mutate: func(r map[string]string) { r["operator"] = testRegistry + "/frontend@" + dg('b') },
			want: "is not in"},
		"record in another registry": {mutate: func(r map[string]string) { r["operator"] = "docker.io/devicechain-io/operator@" + dg('b') },
			want: "is not in"},
		"short digest":       {mutate: func(r map[string]string) { r["operator"] = testRegistry + "/operator@sha256:abc" }, want: "not sha256"},
		"extra record":       {mutate: func(r map[string]string) { r["stowaway"] = testRegistry + "/stowaway@" + dg('f') }, want: "does not"},
		"no chart in matrix": {sign: testSign[:3], mutate: func(r map[string]string) { delete(r, "chart") }, want: "0 charts"},
		"two charts": {sign: append(append([]SignItem{}, testSign...), SignItem{Artifact: "chart2", Path: "charts/other", Kind: KindChart}),
			mutate: func(r map[string]string) { r["chart2"] = testRegistry + "/charts/other@" + dg('9') }, want: "2 charts"},
		"duplicate matrix item": {sign: append(append([]SignItem{}, testSign...), testSign[0]), want: "twice"},
		"unknown kind": {sign: []SignItem{testSign[0], testSign[1], testSign[2], {Artifact: "chart", Path: "charts/devicechain", Kind: "helm"}},
			want: "neither"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			refs := goodRefs()
			if tc.mutate != nil {
				tc.mutate(refs)
			}
			sign := tc.sign
			if sign == nil {
				sign = testSign
			}
			_, err := Generate(testRelease, testRegistry, sign, writeRefs(t, refs))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestGenerateRefusesABadRelease(t *testing.T) {
	for _, rel := range []string{"v1.16", "1.16.0", "v1.16.0-", "v1.16.0+build", "latest", ""} {
		if _, err := Generate(rel, testRegistry, testSign, writeRefs(t, goodRefs())); err == nil {
			t.Errorf("release %q accepted", rel)
		}
	}
	long := "v1.16.0-rc." + strings.Repeat("1", MaxReleaseLength-len("v1.16.0-rc."))
	if _, err := Generate(long, testRegistry, testSign, writeRefs(t, goodRefs())); err != nil {
		t.Errorf("a %d-character release refused: %v", len(long), err)
	}
	if _, err := Generate(long+"1", testRegistry, testSign, writeRefs(t, goodRefs())); err == nil {
		t.Errorf("a %d-character release accepted", len(long)+1)
	}
	// Every tag the release guard admits is accepted, or a release would fail after its pushes.
	for _, rel := range []string{"v1.16.0-rc.2", "v1.16.0-beta.1", "v2.0.0-alpha"} {
		if _, err := Generate(rel, testRegistry, testSign, writeRefs(t, goodRefs())); err != nil {
			t.Errorf("guard-admitted tag %q refused: %v", rel, err)
		}
	}
}

func TestDecodeRefuses(t *testing.T) {
	m, err := Generate(testRelease, testRegistry, testSign, writeRefs(t, goodRefs()))
	if err != nil {
		t.Fatal(err)
	}
	good, _ := Encode(m)
	raw, _ := base64.RawURLEncoding.DecodeString(good)

	if _, err := Decode("", testRelease); !errors.Is(err, ErrNotStamped) {
		t.Errorf("empty stamp: err = %v, want ErrNotStamped", err)
	}
	if _, err := Decode(good, "v1.15.0"); err == nil || !strings.Contains(err.Error(), "is for v1.16.0") {
		t.Errorf("another release's manifest: err = %v", err)
	}

	enc := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	withField := map[string]any{}
	for k, v := range generic {
		withField[k] = v
	}
	withField["extra"] = true
	unknown, _ := json.Marshal(withField)

	swapped := m
	swapped.Artifacts = append([]Artifact{}, m.Artifacts...)
	swapped.Artifacts[0], swapped.Artifacts[1] = swapped.Artifacts[1], swapped.Artifacts[0]
	unsorted, _ := json.Marshal(swapped)

	// Change only the schema so canonical artifact order cannot cause the refusal.
	unknownSchema := strings.Replace(string(raw), `"schema":1`, `"schema":3`, 1)

	for name, stamp := range map[string]string{
		"not base64":     "!!!",
		"padded":         base64.URLEncoding.EncodeToString(raw) + "==",
		"not json":       enc([]byte("{")),
		"unknown field":  enc(unknown),
		"trailing data":  enc(append(append([]byte{}, raw...), []byte(" {}")...)),
		"not canonical":  enc(append([]byte(" "), raw...)),
		"unsorted":       enc(unsorted),
		"another schema": enc([]byte(unknownSchema)),
	} {
		if _, err := Decode(stamp, testRelease); err == nil || errors.Is(err, ErrNotStamped) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
	if _, err := Decode(good, testRelease); err != nil {
		t.Errorf("control: the good stamp refused: %v", err)
	}
}

func TestLegacyManifestFixture(t *testing.T) {
	// Keep the canonical JSON and its digest from the original schema fixed independently
	// of the generator so changes to both writing and reading cannot move the fixture.
	const raw = `{"schema":1,"release":"v1.16.0","registry":"ghcr.io/devicechain-io","artifacts":[{"name":"chart","kind":"chart","repository":"charts/devicechain","digest":"sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"},{"name":"operator","kind":"image","repository":"operator","digest":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]}`
	const digest = "sha256:424ad3e4566b1803c8b95dfaac3da2943ff9f07521d1f317bf5f8ffba8e9a571"
	stamp := base64.RawURLEncoding.EncodeToString([]byte(raw))
	m, err := Decode(stamp, testRelease)
	if err != nil {
		t.Fatal(err)
	}
	images := m.Images()
	if m.Schema != 1 || m.Chart().Digest != dg('d') || len(images) != 1 || images[0].Digest != dg('b') || images[0].Index != nil {
		t.Fatalf("legacy fixture decoded as %+v", m)
	}
	if got, err := Encode(m); err != nil || got != stamp {
		t.Errorf("legacy stamp changed: %s (%v)", got, err)
	}
	if got, err := Digest(m); err != nil || got != digest {
		t.Errorf("legacy digest = %s (%v), want %s", got, err, digest)
	}
}

func TestEncodeDoesNotReorderTheCallersSlice(t *testing.T) {
	m := Manifest{Schema: Schema, Release: testRelease, Registry: testRegistry, Artifacts: []Artifact{
		{Name: "operator", Kind: KindImage, Repository: "operator", Digest: dg('b')},
		{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')},
	}}
	if _, err := Encode(m); err != nil {
		t.Fatal(err)
	}
	if m.Artifacts[0].Name != "operator" {
		t.Error("Encode reordered the caller's artifacts")
	}
}

// Shapes Generate cannot produce from a well-formed matrix but a stamp could carry.
func TestValidateRefuses(t *testing.T) {
	chart := Artifact{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')}
	op := Artifact{Name: "operator", Kind: KindImage, Repository: "operator", Digest: dg('b')}
	base := Manifest{Schema: Schema, Release: testRelease, Registry: testRegistry}
	for name, arts := range map[string][]Artifact{
		"only a chart":   {chart},
		"duplicate name": {chart, op, {Name: "operator", Kind: KindImage, Repository: "operator", Digest: dg('c')}},
	} {
		m := base
		m.Artifacts = arts
		if err := m.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := Encode(m); err == nil {
			t.Errorf("%s: encoded", name)
		}
	}
	m := base
	m.Artifacts = []Artifact{chart, op}
	if err := m.Validate(); err != nil {
		t.Errorf("control: one chart and one image refused: %v", err)
	}
}

// The bounds an approval holds: a name of MaxNameLength and MaxImages images are accepted, one
// more of either is refused.
func TestValidateHoldsTheApprovalBounds(t *testing.T) {
	chart := Artifact{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')}
	manifest := func(names ...string) Manifest {
		m := Manifest{Schema: Schema, Release: testRelease, Registry: testRegistry, Artifacts: []Artifact{chart}}
		for _, n := range names {
			m.Artifacts = append(m.Artifacts, Artifact{Name: n, Kind: KindImage, Repository: "images", Digest: dg('a')})
		}
		sort.Slice(m.Artifacts, func(i, j int) bool { return m.Artifacts[i].Name < m.Artifacts[j].Name })
		return m
	}
	for _, size := range []int{MaxNameLength, MaxNameLength + 1} {
		err := manifest("i" + strings.Repeat("a", size-1)).Validate()
		if (err == nil) != (size == MaxNameLength) {
			t.Errorf("name of %d: %v", size, err)
		}
	}
	for _, count := range []int{MaxImages, MaxImages + 1} {
		names := make([]string, count)
		for i := range names {
			names[i] = fmt.Sprintf("image-%03d", i)
		}
		err := manifest(names...).Validate()
		if (err == nil) != (count == MaxImages) {
			t.Errorf("%d images: %v", count, err)
		}
	}
}

// Unpadded base64 decodes a last character whose unused low bits differ to the same bytes, so
// one manifest has several stamp spellings. Only the canonical one is accepted.
func TestDecodeRefusesAnotherBase64Spelling(t *testing.T) {
	tested := 0
	// Three registries of consecutive lengths: at least two give JSON whose length leaves
	// unused bits in the last base64 character.
	for _, registry := range []string{"ghcr.io/a", "ghcr.io/ab", "ghcr.io/abc"} {
		m := Manifest{Schema: Schema, Release: testRelease, Registry: registry, Artifacts: []Artifact{
			{Name: "chart", Kind: KindChart, Repository: "charts/devicechain", Digest: dg('d')},
			{Name: "operator", Kind: KindImage, Repository: "operator", Digest: dg('b')},
		}}
		good, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := base64.RawURLEncoding.DecodeString(good)
		n := len(raw) % 3
		if n == 0 {
			continue
		}
		mask := 0x0f // one trailing byte leaves 4 unused bits
		if n == 2 {
			mask = 0x03 // two trailing bytes leave 2
		}
		last := strings.IndexByte(b64Alphabet, good[len(good)-1])
		alt := good[:len(good)-1] + string(b64Alphabet[last^mask])
		if b, err := base64.RawURLEncoding.DecodeString(alt); err != nil || string(b) != string(raw) {
			t.Fatalf("test premise: %q does not decode to the same bytes (%v)", alt, err)
		}
		if _, err := Decode(alt, testRelease); err == nil {
			t.Errorf("registry %s: a non-canonical base64 spelling of the stamp was accepted", registry)
		}
		if _, err := Decode(good, testRelease); err != nil {
			t.Errorf("registry %s: control: the canonical stamp refused: %v", registry, err)
		}
		tested++
	}
	if tested < 2 {
		t.Fatalf("only %d fixtures left unused bits", tested)
	}
}
