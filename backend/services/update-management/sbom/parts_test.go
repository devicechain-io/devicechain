// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	cdx  = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[`
	spdx = `{"spdxVersion":"SPDX-2.3","packages":[`
	toy  = `{"name":"widget","version":"1","purl":"pkg:example/widget@1"}`
)

func parts(t *testing.T, doc string) *Parts {
	t.Helper()
	got, err := ParseParts(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func refuse(t *testing.T, doc string) {
	t.Helper()
	got, err := ParseParts(strings.NewReader(doc))
	if err == nil || got != nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("expected atomic redacted rejection of %.110q, got %v", doc, err)
	}
}

func TestDuplicateKeys(t *testing.T) {
	refuse(t, cdx+`{"name":"first","na\u006de":"second"}]}`)
	refuse(t, cdx+toy+`],"other":[{"a":0,"a":1}]}`)
	reject(t, strings.Replace(fixture(t), `"source"`, `"sour\u0063e":"first","source"`, 1), "duplicate")
}

func TestStrictParts(t *testing.T) {
	doc := cdx + toy + `]}`
	for _, bad := range []string{
		doc + "{}", doc + " null", doc + "x", doc[:len(doc)-1], "PK\x03\x04" + doc, "\x1f\x8b" + doc,
		strings.Replace(doc, "widget", "\xff", 1), strings.Replace(doc, "1.5", "1.4", 1),
		cdx + `{}]}`, cdx + `null]}`, cdx + `{"name":"\ud800"}]}`, cdx + `{"name":"private","components":null}]}`,
		cdx + `{"name":"toy","purl":"private"}]}`, spdx + `{"name":"x","externalRefs":[{}]}]}`,
		`{"spdxVersion":"SPDX-2.2","packages":[]}`, `{"spdxVersion":"SPDX-2.3"}`,
		cdx + `],"spdxVersion":"SPDX-2.3","packages":[]}`,
	} {
		refuse(t, bad)
	}
	if got, err := ParseParts(io.MultiReader(strings.NewReader(doc), failedRead{})); got != nil || err == nil {
		t.Fatal("accepted a failed read")
	}
}

func TestNestedComponents(t *testing.T) {
	doc := cdx + `{"components":[{"name":"gear","components":[` + toy + `]}],"name":"box"},` + toy + `]}`
	for _, v := range []string{"1.5", "1.6"} {
		got := parts(t, strings.Replace(doc, "1.5", v, 1))
		if got.Format != "CycloneDX "+v || len(got.Entries) != 4 || got.Identified != 2 {
			t.Fatalf("lost nested or repeated entries: %+v", got)
		}
		for i, name := range []string{"box", "gear", "widget", "widget"} {
			e := got.Entries[i]
			if e.Ordinal != i || e.Name != name || (i < 2 && e.UnmatchedReason != "missing_purl") ||
				(i >= 2 && (e.PackageURL != "pkg:example/widget@1" || e.Version != "1" || e.UnmatchedReason != "")) {
				t.Errorf("entry %d: %+v", i, e)
			}
		}
	}
}

func TestOfflinePackages(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	doc := spdx + `{"name":"wheel","versionInfo":"1","externalRefs":[
		{"referenceType":"other","referenceLocator":"` + server.URL + `"},
		{"referenceLocator":"pkg:example/wheel@1","referenceType":"purl"},
		{"referenceLocator":"pkg:EXAMPLE/wheel@1","referenceType":"purl"}]},
		{"name":"toy","externalRefs":[{"referenceType":"purl","referenceLocator":"pkg:example/toy"}]},
		{"name":"box"}],"externalDocumentRefs":[{"spdxDocument":"` + server.URL + `"}]}`
	got := parts(t, doc)
	parts(t, cdx+toy+`],"externalReferences":[{"type":"bom","url":"`+server.URL+`"}]}`)
	if calls.Load() != 0 || got.Format != "SPDX-2.3" || len(got.Entries) != 3 || got.Identified != 1 ||
		got.Entries[0].PackageURL != "pkg:example/wheel@1" || got.Entries[1].UnmatchedReason != "missing_version" ||
		got.Entries[2].UnmatchedReason != "missing_purl" {
		t.Fatalf("requests %d, inventory %+v", calls.Load(), got)
	}
}

func TestVersionConflict(t *testing.T) {
	refuse(t, cdx+toy+`,{"name":"gear","components":[{"name":"box","purl":"pkg:example/box@1","version":"2"}]}]}`)
	refuse(t, spdx+`{"name":"toy","versionInfo":"2","externalRefs":[{"referenceType":"purl","referenceLocator":"pkg:example/toy@1"}]}]}`)
	refuse(t, spdx+`{"name":"toy","externalRefs":[{"referenceType":"purl","referenceLocator":"pkg:example/toy@1"},
		{"referenceType":"purl","referenceLocator":"pkg:example/toy@2"}]}]}`)
	refuse(t, cdx+`{"name":"a","bom-ref":"x","version":"1"},{"name":"a","bom-ref":"x","version":"2"}]}`)
}

// What common generators write must not cost the whole document.
func TestUnstatedAndEpochVersions(t *testing.T) {
	for _, doc := range []string{
		cdx + `{"name":"widget","group":"","version":"","purl":"pkg:example/widget@1"}]}`,
		cdx + `{"name":"widget","version":"0:1","purl":"pkg:rpm/example/widget@1?epoch=0"}]}`,
		spdx + `{"name":"widget","versionInfo":"NOASSERTION","externalRefs":[{"referenceType":"purl","referenceLocator":"pkg:example/widget@1"}]}]}`,
	} {
		if got := parts(t, doc); got.Identified != 1 || got.Entries[0].Version != "1" {
			t.Errorf("%s: %+v", doc, got)
		}
	}
	refuse(t, cdx+`{"name":"widget","version":"1:1","purl":"pkg:rpm/example/widget@1?epoch=0"}]}`)
	refuse(t, cdx+`{"name":"widget","version":":1","purl":"pkg:example/widget@1"}]}`)
}

func TestPartsByteLimit(t *testing.T) {
	doc := cdx + toy + `]}`
	const limit = 5 << 20
	pad := new(padding)
	got, err := ParseParts(io.MultiReader(strings.NewReader(doc), io.LimitReader(pad, int64(limit-len(doc)))))
	if err != nil || got.Identified != 1 {
		t.Fatalf("exact byte limit: %v", err)
	}
	pad.read = 0
	got, err = ParseParts(io.MultiReader(strings.NewReader(doc), pad))
	if got != nil || err == nil || pad.read+len(doc) != limit+1 {
		t.Fatalf("byte limit: read %d padding bytes, err %v", pad.read, err)
	}
}

func TestPartsDepth(t *testing.T) {
	nested := func(depth int) string {
		return cdx + toy + `],"extra":` + strings.Repeat("[", depth-1) + "0" + strings.Repeat("]", depth-1) + "}"
	}
	parts(t, nested(32))
	refuse(t, nested(33))
}

func TestComponentLimit(t *testing.T) {
	doc := cdx + strings.Repeat(toy+",", 9999) + `{"name":"box","components":[`
	got := parts(t, doc+`]}]}`)
	if len(got.Entries) != 10_000 {
		t.Fatal("wrong count at limit")
	}
	refuse(t, doc+toy+`]}]}`)
}

func TestIdentifierBytes(t *testing.T) {
	for _, field := range []string{"name", "version", "bom-ref", "group", "purl"} {
		value := strings.Repeat("\u00e9", 512)
		if field == "purl" {
			value = "pkg:example/widget@" + strings.Repeat("a", 1024-len("pkg:example/widget@"))
		}
		prefix := cdx + `{"name":"toy",`
		if field == "name" {
			prefix = cdx + `{`
		}
		doc := fmt.Sprintf(prefix+`"%s":"%s"}]}`, field, value)
		parts(t, doc)
		refuse(t, strings.Replace(doc, value, value+"a", 1))
	}
}

func TestQualifiers(t *testing.T) {
	const raw = "pkg:EXAMPLE/bench/widget@1?Z=Case&arch=toy#lib"
	const want = "pkg:example/bench/widget@1?arch=toy&z=Case#lib"
	doc := strings.Replace(fixture(t), "pkg:example/madeup@1", raw, 1)
	feed, err := ParseFeed(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	got := parts(t, cdx+strings.Replace(toy, "pkg:example/widget@1", want, 1)+`]}`)
	if feed.Pairs[0].Package != want || got.Entries[0].PackageURL != want {
		t.Fatalf("lost identity: %q, %q", feed.Pairs[0].Package, got.Entries[0].PackageURL)
	}
	for _, change := range []string{"arch=other", "arch=Toy"} {
		key, err := CanonicalPackage(strings.Replace(raw, "arch=toy", change, 1))
		if err != nil || key == want {
			t.Fatalf("lost qualifier %s: %q, %v", change, key, err)
		}
	}
}

func TestExactPackage(t *testing.T) {
	const pre = "pkg:example/widget@1.2~rc1"
	if key, err := CanonicalPackage(pre); err != nil || key != pre {
		t.Fatalf("lost exact prerelease: %q, %v", key, err)
	}
	for _, raw := range []string{
		"pkg:example/toy", "pkg:example/toy@", "pkg:example/@1", "pkg:example/toy@%FF",
		"pkg:example/toy@*", "pkg:example/toy@~1", "pkg:example/toy@%3E%3D1", "pkg:example/toy@1?arch=",
		"pkg:example/toy@1?arch=a&ARCH=b", "pkg:example/toy@1%00", "pkg:example/toy@1%zz",
		"pkg:example/toy@" + strings.Repeat("a", 1025-len("pkg:example/toy@")),
		"pkg:example/toy@" + strings.Repeat("\u00e9", 200),
	} {
		if key, err := CanonicalPackage(raw); err == nil || key != "" {
			t.Errorf("accepted %.40q", raw)
		}
	}
}
