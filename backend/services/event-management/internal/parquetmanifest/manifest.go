// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package parquetmanifest describes committed measurement exports. In one
// incarnation/export prefix, list manifests/<run>.manifest and verify each
// root and its linked pages before ingesting the named files. Checkpoint the
// root key and SHA-256 with ingestion. Later runs can add data to older days.
//
// V1 uses compact JSON in declaration order, lowercase hex, UTC microseconds
// and decimal strings for integers above 2^53. Expand each sorted batch number
// or inclusive [lo,hi] range. The corresponding gaps entry is null or
// [earliest,latest,expected,new,alreadyPublished,missing,reason] (1 means
// SOURCE_MISSING). File bounds are inclusive timestamp/payload-hex pairs.
// Follow next under indexes/<run>/<ordinal>-<sha256>, checking bytes and
// SHA-256 at every hop. All keys are relative to the authorized prefix.
package parquetmanifest

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const (
	inline   = 2354
	pageSize = 4096
	maxBytes = 16 << 20
	layout   = "2006-01-02T15:04:05.000000Z"
)

var (
	invalid  = errors.New("invalid Parquet manifest or object")
	rootName = regexp.MustCompile(`^manifests/[0-9a-f]{32}[.]manifest$`)
	token    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	runID    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex64    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Int int64

func (n Int) MarshalJSON() ([]byte, error) {
	if n < 0 {
		return nil, invalid
	}
	s := strconv.FormatInt(int64(n), 10)
	if n > 1<<53 {
		s = `"` + s + `"`
	}
	return []byte(s), nil
}

func (n *Int) UnmarshalJSON(b []byte) error {
	v, err := strconv.ParseInt(string(bytes.Trim(b, `"`)), 10, 64)
	*n = Int(v)
	return err
}

type Gap struct {
	Earliest, Latest                string
	Expected, New, Already, Missing Int
	Reason                          int
}

func (g Gap) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{g.Earliest, g.Latest, g.Expected, g.New, g.Already, g.Missing, g.Reason})
}

func (g *Gap) UnmarshalJSON(b []byte) error {
	fields := [...]any{&g.Earliest, &g.Latest, &g.Expected, &g.New, &g.Already, &g.Missing, &g.Reason}
	return json.Unmarshal(b, &fields)
}

type Batch struct {
	ID  Int
	Gap *Gap
}

type Run struct {
	Incarnation   string  `json:"incarnation"`
	ExportID      string  `json:"exportId"`
	DestinationID string  `json:"destinationId"`
	Generation    Int     `json:"generation"`
	RunID         string  `json:"runId"`
	Cycle         string  `json:"cycle"`
	Part          Int     `json:"part"`
	Encoder       Int     `json:"encoder"`
	Expected      Int     `json:"expected"`
	New           Int     `json:"new"`
	Already       Int     `json:"alreadyPublished"`
	Missing       Int     `json:"missing"`
	TotalBytes    Int     `json:"totalBytes"`
	Batches       []Batch `json:"-"`
	Files         []File  `json:"-"`
}

type File struct {
	Ordinal Int    `json:"ordinal"`
	Key     string `json:"key"`
	Day     string `json:"day"`
	First   string `json:"first"`
	Last    string `json:"last"`
	Rows    Int    `json:"rows"`
	Bytes   Int    `json:"bytes"`
	SHA256  string `json:"sha256"`
}

func (f File) Path(run string) string {
	return fmt.Sprintf("measurements/v1/day=%s/%s/%d-%s.parquet", f.Day, run, f.Ordinal, f.SHA256)
}

func (r Run) RootKey() string { return "manifests/" + r.RunID + ".manifest" }

type link struct {
	Ordinal Int    `json:"ordinal"`
	Bytes   Int    `json:"bytes"`
	SHA256  string `json:"sha256"`
}

func (l link) path(run string) string {
	return fmt.Sprintf("indexes/%s/%d-%s", run, l.Ordinal, l.SHA256)
}

type page struct {
	Files []File `json:"files"`
	Next  *link  `json:"next"`
}

type root struct {
	Version int `json:"version"`
	Schema  int `json:"schema"`
	Run
	Markers   int        `json:"markers"`
	FileCount Int        `json:"fileCount"`
	Pages     Int        `json:"pages"`
	Batches   membership `json:"batches"`
	Gaps      []*Gap     `json:"gaps"`
	Index     page       `json:"index"`
}

func instant(s string) bool {
	t, err := time.Parse(layout, s)
	return err == nil && t.Format(layout) == s
}

func validKey(s, day string) bool {
	return len(s) == 92 && len(day) == 10 && s[:10] == day && s[27] == '/' && instant(s[:27]) && hex64.MatchString(s[28:])
}

// Debit each gap separately. The remaining positive markers must cover
// exactly the residual new and already-published rows.
func (r Run) valid() bool {
	if !token.MatchString(r.Incarnation) || !runID.MatchString(r.ExportID) || !token.MatchString(r.DestinationID) ||
		!runID.MatchString(r.RunID) || r.Generation <= 0 || r.Encoder <= 0 || !instant(r.Cycle) ||
		len(r.Batches) == 0 || len(r.Batches) > 100000 || r.Expected <= 0 ||
		r.New < 0 || r.Already < 0 || r.New > r.Expected || r.Already > r.Expected-r.New || r.Missing != r.Expected-r.New-r.Already {
		return false
	}
	expected, fresh, already, missing := r.Expected, r.New, r.Already, r.Missing
	var prev Int
	var complete Int
	for _, b := range r.Batches {
		if b.ID <= prev {
			return false
		}
		prev = b.ID
		g := b.Gap
		if g == nil {
			complete++
			continue
		}
		if g.Reason != 1 || !instant(g.Earliest) || !instant(g.Latest) || g.Latest < g.Earliest ||
			g.Missing <= 0 || g.New < 0 || g.Already < 0 || g.New > g.Expected || g.Already > g.Expected-g.New || g.Missing != g.Expected-g.New-g.Already ||
			g.Expected > expected || g.New > fresh || g.Already > already || g.Missing > missing {
			return false
		}
		expected -= g.Expected
		fresh -= g.New
		already -= g.Already
		missing -= g.Missing
	}
	if missing != 0 || expected < complete || (complete == 0 && expected != 0) {
		return false
	}
	rows, size := r.New, r.TotalBytes
	var last string
	var ordinal Int = -1
	for _, f := range r.Files {
		if f.Ordinal <= ordinal || !hex64.MatchString(f.SHA256) || f.Key != f.Path(r.RunID) ||
			!validKey(f.First, f.Day) || !validKey(f.Last, f.Day) || f.First <= last || f.Last < f.First ||
			f.Rows <= 0 || f.Rows > rows || (f.Rows == 1) != (f.First == f.Last) ||
			f.Bytes <= 0 || f.Bytes > maxBytes || f.Bytes > size {
			return false
		}
		ordinal, last = f.Ordinal, f.Last
		rows -= f.Rows
		size -= f.Bytes
	}
	return rows == 0 && size == 0
}

type Object struct {
	Key  string
	Data []byte
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Encode returns the root and any pages in publication order (tail first).
func Encode(r Run) ([]byte, []Object, error) {
	r.Batches = slices.SortedFunc(slices.Values(r.Batches), func(a, b Batch) int { return cmp.Compare(a.ID, b.ID) })
	r.Files = slices.SortedFunc(slices.Values(r.Files), func(a, b File) int { return cmp.Compare(a.Ordinal, b.Ordinal) })
	if !r.valid() {
		return nil, nil, invalid
	}
	h := root{Version: 1, Schema: 1, Run: r, Markers: len(r.Batches), FileCount: Int(len(r.Files))}
	for _, b := range r.Batches {
		h.Batches = append(h.Batches, b.ID)
		h.Gaps = append(h.Gaps, b.Gap)
	}
	h.Index.Files = append([]File{}, r.Files[:min(len(r.Files), inline)]...)
	var pages []Object
	for end := len(r.Files); end > inline; {
		start := inline + (end-inline-1)/pageSize*pageSize
		data, err := json.Marshal(page{r.Files[start:end], h.Index.Next})
		if err != nil || len(data) >= maxBytes {
			return nil, nil, invalid
		}
		h.Index.Next = &link{Int(1 + (start-inline)/pageSize), Int(len(data)), digest(data)}
		pages = append(pages, Object{h.Index.Next.path(r.RunID), data})
		h.Pages++
		end = start
	}
	b, err := json.Marshal(h)
	if err != nil || len(b) >= maxBytes {
		return nil, nil, invalid
	}
	return b, pages, nil
}

// A pair of consecutive IDs costs two extra brackets as a range. Three save space once
// the middle ID has at least two digits. Prefer a range on ties.
type membership []Int

func (ids membership) MarshalJSON() ([]byte, error) {
	var spans []any
	for len(ids) > 0 {
		n := 1
		for n < len(ids) && ids[n]-1 == ids[n-1] {
			n++
		}
		if n >= 3 {
			spans = append(spans, [2]Int{ids[0], ids[n-1]})
		} else {
			for _, id := range ids[:n] {
				spans = append(spans, id)
			}
		}
		ids = ids[n:]
	}
	return json.Marshal(spans)
}

func (ids *membership) UnmarshalJSON(data []byte) error {
	var spans []json.RawMessage
	if json.Unmarshal(data, &spans) != nil || len(spans) > 100000 {
		return invalid
	}
	for _, raw := range spans {
		var lo, hi Int
		if raw[0] == '[' {
			var pair [2]Int
			if json.Unmarshal(raw, &pair) != nil {
				return invalid
			}
			lo, hi = pair[0], pair[1]
		} else {
			if json.Unmarshal(raw, &lo) != nil {
				return invalid
			}
			hi = lo
		}
		if lo <= 0 || hi < lo || hi-lo >= Int(100000-len(*ids)) {
			return invalid
		}
		for i := Int(0); i <= hi-lo; i++ {
			*ids = append(*ids, lo+i)
		}
	}
	return nil
}

// Comparing against the typed encoding also rejects duplicate fields,
// unknown fields, alternate numeric spellings and reordered members.
func exact(data []byte, dst any) bool {
	if len(data) >= maxBytes || json.Unmarshal(data, dst) != nil {
		return false
	}
	b, err := json.Marshal(dst)
	return err == nil && bytes.Equal(data, b)
}

type Get func(key string, limit int64) ([]byte, error)

// Decode validates a root and its complete index. Data verification belongs to Reader.
func Decode(data []byte, get Get) (Run, error) {
	var h root
	if !exact(data, &h) || h.Version != 1 || h.Schema != 1 || !runID.MatchString(h.RunID) ||
		h.Markers != len(h.Batches) || h.Markers != len(h.Gaps) || h.FileCount > h.New ||
		h.Pages != max(h.FileCount-inline+pageSize-1, 0)/pageSize ||
		Int(len(h.Index.Files)) != min(h.FileCount, inline) || h.Index.Files == nil {
		return Run{}, invalid
	}
	r := h.Run
	for i, id := range h.Batches {
		r.Batches = append(r.Batches, Batch{id, h.Gaps[i]})
	}
	r.Files = h.Index.Files
	next := h.Index.Next
	for i := Int(1); i <= h.Pages; i++ {
		if next == nil || next.Ordinal != i || next.Bytes <= 0 || next.Bytes >= maxBytes || !hex64.MatchString(next.SHA256) || get == nil {
			return Run{}, invalid
		}
		data, err := get(next.path(r.RunID), int64(next.Bytes))
		var p page
		if err != nil || Int(len(data)) != next.Bytes || digest(data) != next.SHA256 || !exact(data, &p) ||
			Int(len(p.Files)) != min(pageSize, h.FileCount-Int(len(r.Files))) {
			return Run{}, invalid
		}
		r.Files = append(r.Files, p.Files...)
		next = p.Next
	}
	if next != nil || !r.valid() {
		return Run{}, invalid
	}
	return r, nil
}

// Reader takes prefix-relative callbacks. List returns all pages of the
// requested listing. Get must enforce the supplied byte ceiling while reading.
type Reader struct {
	Incarnation, ExportID string
	List                  func(prefix string) ([]string, error)
	Get                   Get
}

// Walk calls visit once per complete root after verifying every referenced object.
func (reader Reader) Walk(visit func(Run, [32]byte) error) error {
	keys, err := reader.List("manifests/")
	if err != nil {
		return invalid
	}
	for _, key := range keys {
		if !rootName.MatchString(key) {
			return invalid
		}
		data, err := reader.Get(key, maxBytes-1)
		if err != nil {
			return invalid
		}
		hash := sha256.Sum256(data)
		r, err := Decode(data, reader.Get)
		if err != nil || key != r.RootKey() || r.Incarnation != reader.Incarnation || r.ExportID != reader.ExportID {
			return invalid
		}
		for _, f := range r.Files {
			b, err := reader.Get(f.Key, int64(f.Bytes))
			if err != nil || Int(len(b)) != f.Bytes || digest(b) != f.SHA256 {
				return invalid
			}
		}
		if err := visit(r, hash); err != nil {
			return err
		}
	}
	return nil
}
