// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package decode

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fxamacker/cbor/v2"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/stretchr/testify/require"
)

func TestPreviewJSONBudget(t *testing.T) {
	for _, n := range []int{300, 512, 513} {
		pack := senmlPack(n)
		all, _, err := Samples(message.AppSenmlJSON, pack, fixedNow)
		require.NoError(t, err)
		require.Len(t, all, n)
		got, _, err := PreviewSenMLJSON(pack, fixedNow)
		if n > 512 {
			require.Error(t, err)
			require.Empty(t, got)
		} else {
			require.NoError(t, err)
			require.Equal(t, all, got)
		}
	}
	for _, record := range []string{
		`{"v":1,"bn":"` + strings.Repeat("x", 129) + `"}`,
		`{"v":1,"n":"` + strings.Repeat("é", 65) + `"}`,
		`{"v":1,"bu":"` + strings.Repeat("x", 33) + `"}`,
		`{"vs":"` + strings.Repeat("x", 4097) + `"}`,
		`{"v":1.` + strings.Repeat("0", 63) + `}`,
		`{"v":9007199254740993.0}`, `{"v":1e309}`, `{"v":1,"vb":false}`,
		`{"v":1,"\u0076":2}`, `{"v":1,"ext_":1}`, `{"v":1,"x":[]}`, `{"v":null}`,
		`{"v":1,"vlo":"1:2"}`, `{"vd":"??"}`,
	} {
		got, skips, err := PreviewSenMLJSON([]byte(`[{"n":"ok","v":1},`+record+`]`), fixedNow)
		require.Error(t, err, "%.30s", record)
		require.Empty(t, got)
		require.Zero(t, skips)
	}
}

// RFC 8428 section 6, including the example's old base version.
const rfcPack = "87a721781b75726e3a6465763a6f773a3130653230373361303130383030363a" +
	"22fb41d303a15b00106223614120050067766f6c7461676501615602fb405e06" +
	"6666666666a3006763757272656e74062402fb3ff3333333333333a300676375" +
	"7272656e74062302fb3ff4cccccccccccda3006763757272656e74062202fb3f" +
	"f6666666666666a3006763757272656e74062102f93e00a3006763757272656e" +
	"74062002fb3ff999999999999aa3006763757272656e74060002fb3ffb333333" +
	"333333"

func TestSenMLCBORRFC8428(t *testing.T) {
	body, err := hex.DecodeString(rfcPack)
	require.NoError(t, err)
	_, _, err = SenMLCBOR(body, fixedNow)
	require.ErrorIs(t, err, ErrUnsupportedSenmlVersion)
	body[46] = 10
	got, skips, err := SenMLCBOR(body, fixedNow)
	require.NoError(t, err)
	require.Zero(t, skips)
	require.Len(t, got, 7)
	for i, value := range []float64{120.1, 1.2, 1.3, 1.4, 1.5, 1.6, 1.7} {
		name, delta := "current", i-6
		if i == 0 {
			name, delta = "voltage", 0
		}
		require.Equal(t, "/urn:dev:ow:10e2073a0108006:"+name, got[i].Name)
		require.Equal(t, value, got[i].Value)
		require.Equal(t, int64(1276020076001+1000*delta), got[i].Time)
	}
}

func TestSenMLCBORStickyClock(t *testing.T) {
	body, err := hex.DecodeString("82a321622f6124090201a10202")
	require.NoError(t, err)
	calls := 0
	got, _, err := SenMLCBOR(body, func() time.Time {
		calls++
		return fixedNow().Add(time.Duration(calls) * time.Second)
	})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, 11.0, got[1].Value)
	require.Equal(t, "/a", got[1].Name)
	require.Equal(t, 1, calls)
	require.Equal(t, got[0].Time, got[1].Time)
}

func TestSenMLCBORTruncatedLength(t *testing.T) {
	body := []byte{0x99, 2, 0} // 512 records declared, no bytes left for even one map
	allocs := testing.AllocsPerRun(10, func() {
		_, _, _ = SenMLCBOR(body, fixedNow)
	})
	require.Zero(t, allocs)
}

func TestPreviewFieldLimit(t *testing.T) {
	fields := map[string]any{"v": 1}
	for _, key := range "abcdefghijklmopq" {
		fields[string(key)+"x"] = true
	}
	body, err := json.Marshal([]any{fields})
	require.NoError(t, err)
	_, _, err = PreviewSenMLJSON(body, fixedNow)
	require.Error(t, err)
	delete(fields, "qx")
	body, err = json.Marshal([]any{fields})
	require.NoError(t, err)
	_, _, err = PreviewSenMLJSON(body, fixedNow)
	require.NoError(t, err)
}

func TestSenMLCBORReject(t *testing.T) {
	for name, tail := range map[string]string{
		"duplicate":     "a20201180202",
		"duplicateText": "a30201617801617802",
		"trailing":      "a1020100",
		"short":         "a102",
		"tag":           "a102c101",
		"indefinite":    "bf0201ff",
		"length":        "a1037bffffffffffffffff",
		"blob":          "a108591001" + strings.Repeat("00", 4097),
		"nested":        "a2020109" + strings.Repeat("81", 300) + "01",
		"mandatory":     "a2020162785f01",
		"utf8":          "a10361ff",
		"unit":          "a20201017821" + strings.Repeat("00", 33),
		"objectLink":    "a2020163766c6f63313a32",
		"floatKey":      "a1f9400001",
		"alias":         "a1617601",
		"conflict":      "a2020104f4",
		"wrongType":     "a1026131",
		"null":          "a102f6",
		"lossy":         "a1021b0020000000000001",
		"infinite":      "a102f97c00",
		"version":       "a12009",
		"fields":        "b1" + strings.Repeat("0201", 17),
	} {
		t.Run(name, func(t *testing.T) {
			body, err := hex.DecodeString("82a20061780201" + tail)
			require.NoError(t, err)
			got, skips, err := SenMLCBOR(body, fixedNow)
			require.Error(t, err)
			require.Empty(t, got)
			require.Zero(t, skips)
		})
	}
}

func FuzzSenMLCBOR(f *testing.F) {
	for _, seed := range []string{rfcPack, "81a20061780201", "9fff", "81a1025affffffff", "81a102"} {
		b, _ := hex.DecodeString(seed)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		got, skips, err := SenMLCBOR(body, fixedNow)
		if err != nil {
			require.Empty(t, got)
			require.Zero(t, skips)
		} else {
			require.LessOrEqual(t, len(got)+skips.Total(), 512)
		}
	})
}

func FuzzSenMLJSONBudget(f *testing.F) {
	f.Add(senmlPack(300))
	f.Add([]byte(`[{"x":[[]]}]`))
	f.Fuzz(func(t *testing.T, body []byte) {
		got, skips, err := PreviewSenMLJSON(body, fixedNow)
		if err == nil {
			require.True(t, json.Valid(body))
			require.LessOrEqual(t, len(body), 65536)
			require.LessOrEqual(t, len(got)+skips.Total(), 512)
		}
	})
}

func FuzzSenMLParity(f *testing.F) {
	f.Add("/3303/0/", "5700", int32(12), int32(-4), 0.125)
	f.Add("", "", int32(0), int32(0), 0.0)
	f.Fuzz(func(t *testing.T, bn, n string, bv, v int32, offset float64) {
		// json.Marshal repairs invalid UTF-8, which the CBOR side rightly refuses.
		if len(bn) > 128 || len(n) > 128 || !utf8.ValidString(bn) || !utf8.ValidString(n) {
			return
		}
		j, err := json.Marshal([]any{
			map[string]any{"bn": bn, "bv": bv, "bt": 1700000000, "v": v},
			map[string]any{"n": n, "v": 0, "t": offset}, map[string]any{"vb": true},
		})
		if err != nil {
			return
		}
		b, err := cbor.Marshal([]any{
			map[int]any{-2: bn, -5: bv, -3: 1700000000, 2: v},
			map[int]any{0: n, 2: 0, 6: offset}, map[int]any{4: true},
		})
		require.NoError(t, err)
		want, counts, err := PreviewSenMLJSON(j, fixedNow)
		if err != nil {
			return
		}
		legacy, oldSkips, err := Samples(message.AppSenmlJSON, j, fixedNow)
		require.NoError(t, err)
		require.Equal(t, legacy, want)
		require.Equal(t, oldSkips, counts)
		got, skips, err := SenMLCBOR(b, fixedNow)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, counts, skips)
	})
}
