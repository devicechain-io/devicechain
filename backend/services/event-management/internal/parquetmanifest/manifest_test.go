// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquetmanifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const stamp = "2026-05-01T00:00:00.000001Z"

func sample(n int) Run {
	r := Run{Incarnation: "abc", ExportID: strings.Repeat("a", 32), DestinationID: "dest", Generation: 1,
		RunID: strings.Repeat("b", 32), Cycle: stamp, Encoder: 1, Expected: Int(n + 3), New: Int(n), Missing: 1, Already: 2,
		Batches: []Batch{{ID: 1}, {ID: 2, Gap: &Gap{stamp, stamp, 2, 0, 1, 1, 1}}, {ID: 3}}}
	for i := 1; i <= n; i++ {
		key := fmt.Sprintf("%s/%064x", stamp, i)
		f := File{Int(i), "", stamp[:10], key, key, 1, 1, digest([]byte("x"))}
		f.Key = f.Path(r.RunID)
		r.Files = append(r.Files, f)
		r.TotalBytes++
	}
	return r
}

func TestStableOrder(t *testing.T) {
	r := sample(2)
	r.Part, r.Generation = 1<<53, 1<<53+1
	want, _, err := Encode(r)
	require.NoError(t, err)
	require.Contains(t, string(want), `"part":9007199254740992`)
	require.Contains(t, string(want), `"generation":"9007199254740993"`)
	require.Contains(t, string(want), `"batches":[[1,3]]`)
	slices.Reverse(r.Batches)
	slices.Reverse(r.Files)
	got, _, err := Encode(r)
	require.NoError(t, err)
	require.Equal(t, want, got)
	_, err = Decode(got, nil)
	require.NoError(t, err)
}

func TestLastGap(t *testing.T) {
	// Sparse membership costs <=22 bytes/ID. Gap tuple costs 58 (two
	// timestamps) + 10 (brackets, commas, reason, separator) + 4*16.
	// At most 2*MaxInt64/10^15 counts have 16+ digits (sum <= twice
	// expected), each adding <=5 bytes. Header includes array brackets.
	const bound = 2048 + 100000*(22+58+10+64) + 18446*5 + 2354*545
	require.Equal(t, 16777208, bound)
	require.Less(t, bound, 16<<20)
	require.Less(t, 2048+pageSize*545, 16<<20)
	f := File{Ordinal: math.MaxInt64, Day: stamp[:10], SHA256: strings.Repeat("f", 64),
		First: stamp + "/" + strings.Repeat("0", 64), Last: stamp + "/" + strings.Repeat("f", 64),
		Rows: math.MaxInt64, Bytes: 16 << 20}
	f.Key = f.Path(strings.Repeat("f", 32))
	entry, err := json.Marshal(f)
	require.NoError(t, err)
	require.Equal(t, 545, len(entry)+1)
	require.Equal(t, 2354, inline)
	r := sample(inline + 1)
	r.Batches = nil
	for i := range 100000 {
		id := Int(math.MaxInt64 - 200000 + 2*i)
		r.Batches = append(r.Batches, Batch{id, &Gap{stamp, stamp, 1, 0, 0, 1, 1}})
	}
	r.Batches[0].Gap.Expected += r.New + r.Already
	r.Batches[0].Gap.New, r.Batches[0].Gap.Already = r.New, r.Already
	r.Missing, r.Expected = 100000, 100000+r.New+r.Already
	root, pages, err := Encode(r)
	require.NoError(t, err)
	require.LessOrEqual(t, len(root), bound)
	require.Len(t, pages, 1)
	got, err := Decode(root, func(string, int64) ([]byte, error) { return pages[0].Data, nil })
	require.NoError(t, err)
	require.Len(t, got.Batches, 100000)
	require.Equal(t, r.Batches[99999], got.Batches[99999])
}

func TestStrictRoot(t *testing.T) {
	r := sample(2)
	b, _, err := Encode(r)
	require.NoError(t, err)
	for _, change := range [][2]string{
		{`"version":1`, `"version":2`}, {`"schema":1`, `"schema":1,"x":0`},
		{`"version":1,"schema":1`, `"schema":1,"version":1`}, {"measurements/", "../"},
		{"[1,3]", "1,2,3"}, {"[1,3]", "[1,100001]"}, {"000001Z", "0000010Z"},
		{`"ordinal":2`, `"ordinal":1`}, {"0002\"", "0001\""},
	} {
		bad := bytes.ReplaceAll(b, []byte(change[0]), []byte(change[1]))
		require.False(t, bytes.Equal(b, bad))
		_, err := Decode(bad, nil)
		require.Error(t, err, change)
	}
	_, err = Decode(make([]byte, 16<<20), nil)
	require.Error(t, err)
}

func TestBalance(t *testing.T) {
	r := sample(1)
	b, _, err := Encode(r)
	require.NoError(t, err)
	for _, field := range []string{`"expected":4`, `"missing":1`, `"alreadyPublished":2`, `"new":1`, `"totalBytes":1`, `000001Z",2,0,1,1,1`} {
		bad := bytes.Replace(b, []byte(field), []byte(field[:len(field)-1]+"9"), 1)
		require.False(t, bytes.Equal(b, bad))
		_, err := Decode(bad, nil)
		require.Error(t, err, field)
	}
}

func walk(t *testing.T, r Run, edit func(map[string][]byte)) error {
	t.Helper()
	root, pages, err := Encode(r)
	require.NoError(t, err)
	objects := map[string][]byte{r.RootKey(): root, "measurements/orphan.parquet": []byte("orphan")}
	for _, page := range pages {
		objects[page.Key] = page.Data
	}
	for _, f := range r.Files {
		objects[f.Key] = []byte("x")
	}
	edit(objects)
	reader := Reader{r.Incarnation, r.ExportID, func(prefix string) ([]string, error) {
		require.Equal(t, "manifests/", prefix)
		var keys []string
		for k := range objects {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		return keys, nil
	}, func(key string, limit int64) ([]byte, error) {
		require.NotContains(t, key, "orphan")
		return objects[key], nil
	}}
	seen := 0
	err = reader.Walk(func(got Run, hash [32]byte) error {
		seen++
		require.Equal(t, r.Files, got.Files)
		require.Equal(t, sha256.Sum256(root), hash)
		return nil
	})
	if err == nil {
		require.Equal(t, 1, seen)
	} else {
		require.Zero(t, seen)
	}
	return err
}

func TestOrphan(t *testing.T) {
	require.NoError(t, walk(t, sample(1), func(map[string][]byte) {}))
}

func TestPageDigest(t *testing.T) {
	r := sample(inline + pageSize + 1)
	require.NoError(t, walk(t, r, func(map[string][]byte) {}))
	require.Error(t, walk(t, r, func(objects map[string][]byte) {
		for k, data := range objects {
			if strings.HasPrefix(k, "indexes/") {
				objects[k] = bytes.ReplaceAll(data, []byte(`000001Z`), []byte(`000002Z`))
			}
		}
	}))
}

func TestGapBalance(t *testing.T) {
	r := sample(2)
	r.Batches = []Batch{{1, &Gap{stamp, stamp, 3, 1, 1, 1, 1}}, {2, &Gap{stamp, stamp, 3, 1, 1, 1, 1}}}
	r.Expected, r.Missing = 6, 2
	b, _, err := Encode(r)
	require.NoError(t, err)
	// Keep all totals identical while moving one expected row across batches.
	bad := bytes.Replace(b, []byte("Z\",3,1"), []byte("Z\",2,1"), 1)
	bad = bytes.Replace(bad, []byte("Z\",3,1"), []byte("Z\",4,1"), 1)
	_, err = Decode(bad, nil)
	require.Error(t, err)
}

func TestFileDigest(t *testing.T) {
	r := sample(1)
	require.Error(t, walk(t, r, func(objects map[string][]byte) { objects[r.Files[0].Key] = []byte("y") }))
	require.Error(t, walk(t, r, func(objects map[string][]byte) { delete(objects, r.Files[0].Key) }))
}
