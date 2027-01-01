// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package payloaddecode_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/calcfield"
	"github.com/devicechain-io/dc-microservice/payloaddecode"
	"github.com/devicechain-io/dc-microservice/semantic/packs"
)

// examplesDir is the starter library of ready decoders, outside this module. CI runs this
// test when it changes (hack/ci-select.py names it).
const examplesDir = "../../../examples/decoders"

type exampleMeta struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
	Kind   string `json:"kind"`
	// FPort is the LoRaWAN port the datasheet names, or null when it names none.
	FPort   *int `json:"fPort"`
	Metrics []struct {
		Key  string `json:"key"`
		Type string `json:"type"`
		Unit string `json:"unit,omitempty"`
	} `json:"metrics"`
	Datasheet struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"datasheet"`
	Notes []string `json:"notes,omitempty"`
	// Vectors says where each saved vector's frame came from.
	Vectors map[string]string `json:"vectors"`
}

// declared is the metadata's metrics as the compiler sees a profile's.
type declared map[string]calcfield.Type

func (d declared) MetricType(k string) (calcfield.Type, bool) { t, ok := d[k]; return t, ok }
func (d declared) ValidateMeasurement(string, string) error   { return nil }

var folderName = regexp.MustCompile(`[^a-z0-9]+`)

// checkExample returns everything wrong with one decoder folder.
func checkExample(dir string) []string {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{err.Error()}
	}
	for _, e := range entries {
		if n := e.Name(); n != "decoder.json" && n != "metadata.json" {
			fail("unexpected file %s: a folder holds decoder.json and metadata.json", n)
		}
	}

	raw, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		return append(problems, err.Error())
	}
	var meta exampleMeta
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&meta); err != nil {
		return append(problems, "metadata.json: "+err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		fail("metadata.json has trailing data")
	}
	if meta.Vendor == "" || meta.Model == "" || meta.Kind == "" {
		fail("metadata.json needs vendor, model and kind")
	}
	want := strings.Trim(folderName.ReplaceAllString(strings.ToLower(meta.Vendor+"-"+meta.Model), "-"), "-")
	if got := filepath.Base(dir); got != want {
		fail("the folder is %q, the metadata says %q", got, want)
	}
	if meta.Datasheet.Title == "" || !regexp.MustCompile(`^https?://`).MatchString(meta.Datasheet.URL) {
		fail("metadata.json needs a datasheet title and link")
	}

	metrics := declared{}
	units := packs.MustDefault()
	for _, m := range meta.Metrics {
		typ, ok := calcfield.ParseType(m.Type)
		if !ok {
			fail("metric %s: unknown type %q", m.Key, m.Type)
		}
		if _, dup := metrics[m.Key]; dup || m.Key == "" {
			fail("metric %q is empty or declared twice", m.Key)
		}
		metrics[m.Key] = typ
		if m.Unit != "" {
			if _, ok := units.UnitByUCUM(m.Unit); !ok {
				fail("metric %s: unknown unit %q (use a UCUM code)", m.Key, m.Unit)
			}
		}
	}

	raw, err = os.ReadFile(filepath.Join(dir, "decoder.json"))
	if err != nil {
		return append(problems, err.Error())
	}
	doc, err := payloaddecode.ParseDocument(raw)
	if err != nil {
		return append(problems, "decoder.json: "+err.Error())
	}
	plan, err := payloaddecode.Compile(doc, metrics)
	if err != nil {
		return append(problems, "decoder.json: "+err.Error())
	}
	if len(doc.Vectors) == 0 {
		fail("decoder.json has no test vectors")
	}

	covered := map[string]bool{}
	named := map[string]bool{}
	for _, v := range doc.Vectors {
		if named[v.Name] {
			fail("two vectors are named %q", v.Name)
		}
		named[v.Name] = true
		if src := meta.Vectors[v.Name]; src != "datasheet" && src != "built" {
			fail(`vector %q: metadata.json must say "datasheet" or "built"`, v.Name)
		}
		for k := range v.Expect {
			covered[k] = true
		}
	}
	for name := range meta.Vectors {
		if !named[name] {
			fail("metadata.json names a vector %q that decoder.json does not have", name)
		}
	}
	for _, r := range plan.RunVectors() {
		if !r.OK {
			fail("vector %q: %s", r.Name, r.Error)
		}
	}
	for k := range metrics {
		if !covered[k] {
			fail("no vector expects the metric %s", k)
		}
	}
	sort.Strings(problems)
	return problems
}

func exampleFolders(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatalf("read the decoder library: %v", err)
	}
	var out []string
	for _, e := range entries {
		switch {
		case e.IsDir():
			out = append(out, e.Name())
		case e.Name() != "README.md":
			t.Errorf("unexpected file %s in the decoder library", e.Name())
		}
	}
	if len(out) == 0 {
		t.Fatal("the decoder library is empty")
	}
	return out
}

func TestExampleDecoders(t *testing.T) {
	for _, name := range exampleFolders(t) {
		t.Run(name, func(t *testing.T) {
			for _, p := range checkExample(filepath.Join(examplesDir, name)) {
				t.Error(p)
			}
		})
	}
}

// TestExampleDecoderCheckRefuses plants one defect at a time in a copy of a real folder:
// TestExampleDecoders is only worth something if each of these would turn it red.
func TestExampleDecoderCheckRefuses(t *testing.T) {
	const folder = "dragino-lht65n"
	replace := func(file, old, new string) func(map[string]string) {
		return func(files map[string]string) {
			if !strings.Contains(files[file], old) {
				t.Fatalf("the planted defect no longer applies: %s has no %q", file, old)
			}
			files[file] = strings.Replace(files[file], old, new, 1)
		}
	}
	cases := []struct {
		name  string
		plant func(map[string]string)
		want  string
	}{
		{"byte order swapped", replace("decoder.json", "u16be(frame, 4)", "u16le(frame, 4)"), "humidity: expected"},
		{"signed value read as unsigned", replace("decoder.json", "i16be(frame, 2)", "u16be(frame, 2)"), "temperature: expected"},
		{"no vectors", func(files map[string]string) {
			i := strings.Index(files["decoder.json"], ",\n  \"vectors\"")
			files["decoder.json"] = files["decoder.json"][:i] + "\n}\n"
		}, "no test vectors"},
		{"expression over the length limit", replace("decoder.json", `"double(i16be(frame, 2)) / 100.0"`,
			`"double(i16be(frame, 2)) / 100.0`+strings.Repeat(" ", payloaddecode.MaxExpressionBytes)+`"`), "above the maximum"},
		{"document over the length limit", func(files map[string]string) {
			files["decoder.json"] += strings.Repeat(" ", payloaddecode.MaxDocumentBytes)
		}, "above the maximum"},
		{"unknown unit", replace("metadata.json", `"Cel"`, `"celsius"`), "unknown unit"},
		{"vector with no stated source", replace("metadata.json", `"built"`, `"guessed"`), `must say "datasheet" or "built"`},
		{"undeclared metric", replace("decoder.json", `"key": "humidity"`, `"key": "humidty"`), "not a declared"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for _, f := range []string{"decoder.json", "metadata.json"} {
				b, err := os.ReadFile(filepath.Join(examplesDir, folder, f))
				if err != nil {
					t.Fatal(err)
				}
				files[f] = strings.ReplaceAll(string(b), "\r\n", "\n")
			}
			c.plant(files)
			dir := filepath.Join(t.TempDir(), folder)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for f, body := range files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := strings.Join(checkExample(dir), "\n")
			if !strings.Contains(got, c.want) {
				t.Fatalf("want a problem containing %q, got:\n%s", c.want, got)
			}
		})
	}
}
