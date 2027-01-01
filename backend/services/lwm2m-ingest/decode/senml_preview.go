// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package decode

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"io"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/session"
)

const (
	maxRecords = 512
	maxFields  = 16
	maxString  = 4096
)

var errPack = errors.New("lwm2m: malformed or over-budget Preview SenML")

func textLimit(key string) int {
	switch key {
	case "bn", "n":
		return 128
	case "bu", "u":
		return 32
	}
	return maxString
}

// PreviewSenMLJSON bounds a Preview Notify independently of the legacy Samples path.
// Peek before reading a value so even ignored extensions cannot expand a subtree.
func PreviewSenMLJSON(body []byte, now func() time.Time) ([]adapter.Sample, Skips, error) {
	if len(body) > int(session.MaxBodyBytes) {
		return nil, Skips{}, errPack
	}
	d := jsontext.NewDecoder(bytes.NewReader(body))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != '[' {
		return nil, Skips{}, errPack
	}
	var records []senmlRecord
	for d.PeekKind() != ']' {
		if len(records) >= maxRecords || d.PeekKind() != '{' {
			return nil, Skips{}, errPack
		}
		_, _ = d.ReadToken()
		fields := make(map[string]any)
		for d.PeekKind() != '}' {
			if len(fields) >= maxFields || d.PeekKind() != '"' {
				return nil, Skips{}, errPack
			}
			key, err := jsonScalar(d, maxString)
			if err != nil {
				return nil, Skips{}, err
			}
			name := key.(string)
			value, err := jsonScalar(d, textLimit(name))
			if err != nil {
				return nil, Skips{}, err
			}
			if name == "vd" {
				str, ok := value.(string)
				if !ok {
					return nil, Skips{}, errPack
				}
				if _, err := base64.RawURLEncoding.Strict().DecodeString(str); err != nil {
					return nil, Skips{}, errPack
				}
			}
			fields[name] = value
		}
		_, _ = d.ReadToken()
		r, err := previewRecord(fields)
		if err != nil {
			return nil, Skips{}, err
		}
		records = append(records, r)
	}
	_, _ = d.ReadToken()
	if _, err := d.ReadToken(); err != io.EOF {
		return nil, Skips{}, errPack
	}
	return resolveSenML(records, now)
}

func jsonScalar(d *jsontext.Decoder, limit int) (any, error) {
	switch d.PeekKind() {
	case '"', '0', 't', 'f':
	default:
		return nil, errPack
	}
	raw, err := d.ReadValue()
	if err != nil {
		return nil, errPack
	}
	switch raw[0] {
	case '"':
		// Decode escapes into fixed scratch before allocating the retained string.
		if bytes.IndexByte(raw, 0x5c) < 0 {
			if len(raw) > limit+2 {
				return nil, errPack
			}
			return string(raw[1 : len(raw)-1]), nil
		}
		if len(raw) > 6*limit+2 {
			return nil, errPack
		}
		var buf [6 * maxString]byte
		s, err := jsontext.AppendUnquote(buf[:0], raw)
		if err != nil || len(s) > limit {
			return nil, errPack
		}
		return string(s), nil
	case 't', 'f':
		return raw[0] == 't', nil
	}
	if len(raw) > 64 {
		return nil, errPack
	}
	v, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return nil, errPack
	}
	// Check integer spellings including decimal points and exponents. A
	// finite nonzero float and the token cap bound the exponent here.
	if math.Abs(v) >= 1<<53 {
		n, ok := new(big.Rat).SetString(string(raw))
		if !ok || n.IsInt() && n.Cmp(new(big.Rat).SetFloat64(v)) != 0 {
			return nil, errPack
		}
	}
	return v, nil
}

// previewRecord checks the same scalar types and value exclusivity for both
// encodings. Sum can accompany a value. Unknown optional fields are ignored.
func previewRecord(fields map[string]any) (senmlRecord, error) {
	var r senmlRecord
	values := 0
	for key, value := range fields {
		number, numeric := value.(float64)
		str, text := value.(string)
		switch key {
		case "bn", "n", "bu", "u", "vs", "vlo":
			if !text {
				return r, errPack
			}
			switch key {
			case "bn":
				r.BaseName = &str
			case "n":
				r.Name = str
			case "vs", "vlo":
				values++
			}
		case "v", "bt", "bv", "bs", "s", "t", "ut", "bver":
			if !numeric {
				return r, errPack
			}
			switch key {
			case "v":
				r.Value = &number
				values++
			case "bt":
				r.BaseTime = &number
			case "bv":
				r.BaseValue = &number
			case "t":
				r.Time = &number
			case "bver":
				version := int(number)
				if float64(version) != number {
					return r, errPack
				}
				r.BaseVersion = &version
			}
		case "vb":
			if _, ok := value.(bool); !ok {
				return r, errPack
			}
			values++
		case "vd":
			if _, ok := value.([]byte); !text && !ok {
				return r, errPack
			}
			values++
		default:
			if strings.HasSuffix(key, "_") {
				return r, errPack
			}
		}
	}
	if values > 1 || values == 0 && fields["s"] == nil {
		return r, errPack
	}
	return r, nil
}
