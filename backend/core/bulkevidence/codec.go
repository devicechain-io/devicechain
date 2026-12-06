// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/ledger"
)

const (
	maxJSONDepth   = 16
	maxNumberToken = 20 // Every numeric field in this schema is a signed 64-bit integer.
)

type frameReader struct {
	reader *bufio.Reader
	total  int64
}

func (f *frameReader) line() ([]byte, error) {
	var line []byte
	for {
		part, err := f.reader.ReadSlice('\n')
		f.total += int64(len(part))
		if f.total > MaxFileSize || len(line)+len(part) > MaxRecordSize+1 {
			return nil, ErrLimit
		}
		line = append(line, part...)
		switch err {
		case nil:
			return line[:len(line)-1], nil
		case bufio.ErrBufferFull:
			continue
		default:
			return nil, fmt.Errorf("%w: record lacks a terminating LF: %v", ErrFraming, err)
		}
	}
}

// checkJSON bounds work before any canonicalization. The typed round trip in
// decodeCanonical requires the exact schema spelling, including all nulls;
// it also rejects duplicate keys, invalid escapes and equivalent encodings.
func checkJSON(raw []byte) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("%w: invalid UTF-8", ErrSchema)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	depth := 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: malformed JSON", ErrSchema)
		}
		switch t := token.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				depth++
				if depth > maxJSONDepth {
					return fmt.Errorf("%w: JSON nesting", ErrLimit)
				}
			case '}', ']':
				depth--
			}
		case json.Number:
			if len(t) > maxNumberToken {
				return fmt.Errorf("%w: JSON number length", ErrLimit)
			}
		}
	}
}

func decodeCanonical(raw []byte, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: invalid record field or type", ErrSchema)
	}
	out, err := ledger.Canonical(dst)
	if err != nil || !bytes.Equal(out, raw) {
		return fmt.Errorf("%w: record differs from its canonical schema encoding", ErrSchema)
	}
	return nil
}

func decodeBase64URL(s string, size int) ([]byte, error) {
	if len(s) != base64.RawURLEncoding.EncodedLen(size) {
		return nil, errors.New("wrong base64url length")
	}
	out, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || base64.RawURLEncoding.EncodeToString(out) != s {
		return nil, errors.New("invalid unpadded base64url")
	}
	return out, nil
}
