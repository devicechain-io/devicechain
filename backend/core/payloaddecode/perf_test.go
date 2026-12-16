// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package payloaddecode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/calcfield"
)

// representativeDoc is the section 8 reference: a 12-row decoder with one let and one
// lpp.decode (11 scalar rows and one map row), guarded by fPort, decoding a LoRaWAN frame.
func representativeDoc() (string, Metrics) {
	rows := []string{
		`{"key":"temperature","expr":"double(i16be(frame, 1)) / 10.0"}`,
		`{"key":"humidity","expr":"double(u8(frame, 3)) / 2.0"}`,
		`{"key":"voltage","expr":"double(u16be(frame, 4)) / 1000.0"}`,
		`{"key":"door","expr":"bit(frame, 6, 0)"}`,
		`{"key":"tamper","expr":"bit(frame, 6, 1)","when":"hdr == 1"}`,
		`{"key":"counter","expr":"u32be(frame, 7)"}`,
		`{"key":"pressure","expr":"double(u16le(frame, 11)) / 10.0"}`,
		`{"key":"level","expr":"sbits(frame, 13, 2, 10)"}`,
		`{"key":"flow","expr":"f32be(frame, 15)"}`,
		`{"key":"rssi","expr":"link.rssi"}`,
		`{"key":"snr","expr":"link.snr"}`,
		`{"map":"m","prefix":"lpp.","maxKeys":4}`,
	}
	doc := `{"kind":"CEL","envVersion":1,"input":"FRAME",
	  "let":[{"name":"hdr","expr":"u8(frame, 0)"},{"name":"m","expr":"lpp.decode(slice(frame, 19, size(frame) - 19))"}],
	  "sections":[{"name":"telemetry","when":"fPort == 2","outputs":[` + strings.Join(rows, ",") + `]},{"name":"other","ignore":true}]}`
	keys := []string{"temperature", "humidity", "voltage", "door", "tamper", "counter", "pressure", "level", "flow", "rssi", "snr",
		"lpp.temperature_1", "lpp.humidity_2", "lpp.analog_in_3"}
	m := testMetrics{types: map[string]calcfield.Type{}}
	for _, k := range keys {
		m.types[k] = calcfield.Double
	}
	m.types["door"], m.types["tamper"], m.types["counter"] = calcfield.Boolean, calcfield.Boolean, calcfield.Integer
	return doc, m
}

func representativeInput() Input {
	// header | temp | hum | volt | flags | counter | pressure | level | flow | LPP tail
	in := frameOf("01" + "00d7" + "65" + "0ce4" + "01" + "0000002a" + "03f2" + "0140" + "41ac0000" +
		"01670110" + "026865" + "03020a0b")
	in.LoRa = &LoRa{FPort: 2, FCnt: 100}
	in.Link = map[string]float64{"rssi": -87, "snr": 7.5}
	return in
}

// maximalDoc is a 64-row decoder over a long frame, every row a different reader.
func maximalDoc() (string, Metrics) {
	fns := []string{"u8", "i8", "u16be", "u16le", "i16be", "i16le", "u24be", "u24le", "i24be", "i24le", "u32be", "u32le", "i32be", "i32le"}
	m := testMetrics{types: map[string]calcfield.Type{}}
	var rows []string
	for i := 0; i < 64; i++ {
		key := fmt.Sprintf("m%d", i)
		m.types[key] = calcfield.Double
		fn := fns[i%len(fns)]
		rows = append(rows, fmt.Sprintf(`{"key":%q,"expr":"double(%s(frame, %d)) / 10.0"}`, key, fn, i*3))
	}
	return `{"kind":"CEL","envVersion":1,"input":"FRAME","sections":[{"name":"s","outputs":[` + strings.Join(rows, ",") + `]}]}`, m
}

func maximalInput() Input {
	b := make([]byte, 242)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	return Input{Frame: b}
}

// maxFlattenRatio is the section 8 gate: the decode step may cost at most this multiple of
// Cut A's flatten of the same number of readings, measured in the same process.
const maxFlattenRatio = 1.5

// verdict is one gate's outcome: the decode step against Cut A's flatten of the same readings,
// in two forms. Flatten proper takes an object the codec already parsed (walk); a decoder that
// reads JSON parses it itself, so parse+walk is the like-for-like cost for a JSON decoder. The
// gate is the strict one, walk against decode, for a frame decoder (which parses nothing).
type verdict struct {
	name                 string
	decode, walk, parsed time.Duration
	ratioWalk, ratioFull float64
	// ratioResolve is the gate: (resolve + decode) / (resolve + flatten walk).
	ratioResolve float64
}

func (v verdict) ok() bool { return v.ratioResolve <= maxFlattenRatio }

func (v verdict) String() string {
	return fmt.Sprintf("%s: decode p50 %v; Cut A flatten walk %v (step ratio %.2fx), parse+walk %v (%.2fx); resolve ratio %.2fx (gate %.1fx)",
		v.name, v.decode, v.walk, v.ratioWalk, v.parsed, v.ratioFull, v.ratioResolve, maxFlattenRatio)
}

// skipUnlessPerfGate skips a timing gate unless DECODE_PERF_GATE=1. The shared `go test ./...`
// runs forty packages at once and a paired timing comparison needs a quiet machine, so CI runs
// these in their own step (-p 1) with the variable set; that step is where they are enforced.
func skipUnlessPerfGate(t *testing.T) {
	t.Helper()
	if testing.Short() || raceEnabled {
		t.Skip("timing gate: skipped under -short and -race")
	}
	if os.Getenv("DECODE_PERF_GATE") != "1" {
		t.Skip("perf gate: set DECODE_PERF_GATE=1 (CI runs it in its own step)")
	}
}

// cutAFlatten is Cut A's flatten (event-sources/integration.Flatten) reproduced for the
// section 8 comparison, because that module cannot be imported here: parse the decoded
// object with json.Number, walk it in sorted order, validate each path against the key
// grammar, format each number, keep the first of a duplicate. The real function runs in
// event-sources; its cost on a given object is this walk plus the same parse. It is a PROXY:
// the whole-resolve comparison belongs to the device-management harness once the decode step
// is wired in.
var flatKey = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func cutAFlatten(raw []byte) map[string]string { return cutAWalk(cutAParse(raw)) }

// cutAParse is what the ingest codec does to the decoded object before Flatten sees it.
func cutAParse(raw []byte) map[string]any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil
	}
	return obj
}

// cutAWalk is Flatten itself: it takes the already-parsed object.
func cutAWalk(obj map[string]any) map[string]string {
	out := make(map[string]string, len(obj))
	var walk func(node any, path string, depth int)
	put := func(path, text string) {
		if !flatKey.MatchString(path) {
			return
		}
		if _, taken := out[path]; !taken {
			out[path] = text
		}
	}
	walk = func(node any, path string, depth int) {
		if depth > MaxJSONDepth {
			return
		}
		switch v := node.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				p := k
				if path != "" {
					p = path + "." + k
				}
				walk(v[k], p, depth+1)
			}
		case json.Number:
			if f, err := v.Float64(); err == nil {
				put(path, strconv.FormatFloat(f, 'g', -1, 64))
			}
		case bool:
			if v {
				put(path, "1")
			} else {
				put(path, "0")
			}
		}
	}
	walk(obj, "", 0)
	return out
}

// flatObject is an n-leaf decoded object, two levels deep, as a network server would send.
func flatObject(n int) []byte {
	groups := map[string]any{}
	for i := 0; i < n; i++ {
		g := fmt.Sprintf("g%d", i%4)
		if groups[g] == nil {
			groups[g] = map[string]any{}
		}
		groups[g].(map[string]any)[fmt.Sprintf("v%d", i)] = float64(i) + 0.5
	}
	raw, _ := json.Marshal(groups)
	return raw
}

func BenchmarkDecodeRepresentative(b *testing.B) {
	js, m := representativeDoc()
	p := mustCompile(b, js, m)
	in := representativeInput()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decode(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeMaximal64(b *testing.B) {
	js, m := maximalDoc()
	p := mustCompile(b, js, m)
	in := maximalInput()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decode(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeJSONReshape12(b *testing.B) {
	var rows []string
	obj := map[string]any{}
	for i := 0; i < 12; i++ {
		rows = append(rows, fmt.Sprintf(`{"key":"k%d","expr":"double(json.s.v%d) * 1.8 + 32.0"}`, i, i))
		if obj["s"] == nil {
			obj["s"] = map[string]any{}
		}
		obj["s"].(map[string]any)[fmt.Sprintf("v%d", i)] = float64(i) + 0.5
	}
	p := mustCompile(b, `{"kind":"CEL","envVersion":1,"input":"JSON","sections":[{"name":"s","outputs":[`+strings.Join(rows, ",")+`]}]}`, nil)
	raw, _ := json.Marshal(obj)
	in := Input{JSON: raw}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decode(in); err != nil {
			b.Fatal(err)
		}
	}
}

func benchFlatten(b *testing.B, n int) {
	raw := flatObject(n)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(cutAFlatten(raw)) != n {
			b.Fatal("flatten")
		}
	}
}

// The Cut A comparison for the section 8 gate: the same number of readings as a decoded object.
func BenchmarkFlatten14(b *testing.B) { benchFlatten(b, 14) }
func BenchmarkFlatten64(b *testing.B) { benchFlatten(b, 64) }

func BenchmarkCompileRepresentative(b *testing.B) {
	js, m := representativeDoc()
	benchCompile(b, js, m)
}

func BenchmarkCompileMaximal64(b *testing.B) {
	js, m := maximalDoc()
	benchCompile(b, js, m)
}

func benchCompile(b *testing.B, js string, m Metrics) {
	doc := mustDoc(b, js)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Compile(doc, m); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkDecodeRepresentativeTrackAll is the representative decoder with the runtime
// CostLimit on EVERY expression (the policy before trackedExpression): what the tracker costs.
func BenchmarkDecodeRepresentativeTrackAll(b *testing.B) {
	trackEveryExpression = true
	defer func() { trackEveryExpression = false }()
	js, m := representativeDoc()
	p := mustCompile(b, js, m)
	in := representativeInput()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decode(in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecodeMaximal64TrackAll(b *testing.B) {
	trackEveryExpression = true
	defer func() { trackEveryExpression = false }()
	js, m := maximalDoc()
	p := mustCompile(b, js, m)
	in := maximalInput()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.Decode(in); err != nil {
			b.Fatal(err)
		}
	}
}

// TestVerdictArithmeticGoesRed is the per-PR half of the timing gate, with no clock in it: the
// verdict goes red above the 1.5x ratio and stays green at and below it, so the gate cannot
// pass vacuously. The paired timing itself runs in the perf lane (TestPerfGate).
func TestVerdictArithmeticGoesRed(t *testing.T) {
	for _, c := range []struct {
		ratio float64
		ok    bool
	}{{1.0, true}, {maxFlattenRatio, true}, {maxFlattenRatio + 0.01, false}, {1.6, false}, {3, false}} {
		if got := (verdict{ratioResolve: c.ratio}).ok(); got != c.ok {
			t.Errorf("verdict at ratio %.2f: ok=%v, want %v", c.ratio, got, c.ok)
		}
	}
}

// TestRepresentativeDecodersCompileAndProduceTheirReadings keeps the correctness half of the perf
// gate per PR: the representative and maximal reference decoders compile and decode to 14 and 64 readings.
func TestRepresentativeDecodersCompileAndProduceTheirReadings(t *testing.T) {
	rjs, rm := representativeDoc()
	if r := decodeOK(t, mustCompile(t, rjs, rm), representativeInput()); len(r.Readings) != 14 {
		t.Fatalf("the representative decoder should produce 14 readings, got %d: %v", len(r.Readings), r.Readings)
	}
	mjs, mm := maximalDoc()
	if r := decodeOK(t, mustCompile(t, mjs, mm), maximalInput()); len(r.Readings) != 64 {
		t.Fatalf("the maximal decoder should produce 64 readings, got %d", len(r.Readings))
	}
}
