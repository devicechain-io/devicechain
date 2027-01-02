// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package decode

import (
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/fxamacker/cbor/v2"
)

// RFC 8428 Table 4, indexed from -6 through 8.
var labels = [...]string{"bs", "bv", "bu", "bt", "bn", "bver", "n", "u", "v", "vs", "vb", "s", "t", "ut", "vd"}

// SenMLCBOR decodes a Preview application/senml+cbor pack (Content-Format 112).
// Only the outer array and record maps may be containers. Charge their
// lengths here and give fxamacker only bounded scalars, including extensions.
func SenMLCBOR(body []byte, now func() time.Time) ([]adapter.Sample, Skips, error) {
	if len(body) > int(session.MaxBodyBytes) {
		return nil, Skips{}, errPack
	}
	data := cborPack(body)
	count, ok := data.length(4, maxRecords)
	if !ok {
		return nil, Skips{}, errPack
	}
	records := make([]senmlRecord, count)
	for i := range records {
		n, ok := data.length(5, maxFields)
		if !ok {
			return nil, Skips{}, errPack
		}
		fields := make(map[string]any, n)
		for range n {
			key, err := data.label()
			if err != nil {
				return nil, Skips{}, err
			}
			if _, duplicate := fields[key]; duplicate {
				return nil, Skips{}, errPack
			}
			if len(data) == 0 || key == "bver" && data[0]>>5 != 0 || key == "vd" && data[0]>>5 != 2 {
				return nil, Skips{}, errPack
			}
			value, err := data.scalar(textLimit(key))
			if err != nil {
				return nil, Skips{}, err
			}
			fields[key] = value
		}
		r, err := previewRecord(fields)
		if err != nil {
			return nil, Skips{}, err
		}
		records[i] = r
	}
	if len(data) != 0 {
		return nil, Skips{}, errPack
	}
	return resolveSenML(records, now)
}

type cborPack []byte

func (p *cborPack) label() (string, error) {
	if len(*p) == 0 {
		return "", errPack
	}
	major := (*p)[0] >> 5
	v, err := p.scalar(maxString)
	if err != nil {
		return "", err
	}
	switch k := v.(type) {
	case float64:
		if major <= 1 && k >= -6 && k <= 8 {
			return labels[int(k)+6], nil
		}
	case string:
		// Extensions alone use text labels. Reject aliases of standard keys.
		if !slices.Contains(labels[:], k) {
			return k, nil
		}
	}
	return "", errPack
}

// length consumes only the header. Even an empty map takes a byte, and
// every map pair needs at least two. Compare in uint64 before narrowing.
func (p *cborPack) length(major byte, limit int) (int, bool) {
	b := *p
	if len(b) == 0 || b[0]>>5 != major {
		return 0, false
	}
	n := uint64(b[0] & 31)
	b = b[1:]
	if n >= 24 {
		if n > 27 || len(b) < 1<<(n-24) {
			return 0, false
		}
		width := 1 << (n - 24)
		n = 0
		for _, octet := range b[:width] {
			n = n<<8 | uint64(octet)
		}
		b = b[width:]
	}
	if n > uint64(limit) || n > uint64(len(b)) || major == 5 && n > uint64(len(b)/2) {
		return 0, false
	}
	*p = b
	return int(n), true
}

func (p *cborPack) scalar(limit int) (any, error) {
	b := *p
	if len(b) == 0 {
		return nil, errPack
	}
	switch major := b[0] >> 5; major {
	case 0, 1:
	case 2, 3:
		if _, ok := p.length(major, limit); !ok {
			return nil, errPack
		}
	case 7:
		switch b[0] {
		case 0xf4, 0xf5, 0xf9, 0xfa, 0xfb:
		default:
			return nil, errPack
		}
	default:
		return nil, errPack
	}
	var value any
	rest, err := cbor.UnmarshalFirst(b, &value)
	if err != nil {
		return nil, errPack
	}
	*p = rest
	var integer big.Int
	switch v := value.(type) {
	case int64:
		integer.SetInt64(v)
	case uint64:
		integer.SetUint64(v)
	case big.Int:
		integer = v
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return nil, errPack
		}
		return v, nil
	default:
		return v, nil
	}
	f, accuracy := integer.Float64()
	if accuracy != big.Exact {
		return nil, errPack
	}
	return f, nil
}
