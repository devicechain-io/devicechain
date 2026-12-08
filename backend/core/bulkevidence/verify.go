// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var (
	ErrFraming   = errors.New("invalid evidence framing")
	ErrSchema    = errors.New("invalid evidence schema")
	ErrLimit     = errors.New("evidence limit exceeded")
	ErrIntegrity = errors.New("evidence integrity check failed")
	ErrSignature = errors.New("invalid evidence signature")
	ErrTrust     = errors.New("evidence trust check failed")
	ErrIssuer    = errors.New("evidence issuer mismatch")
	ErrTenant    = errors.New("evidence tenant mismatch")
	ErrChange    = errors.New("evidence change mismatch")
)

// Expected pins the issuer and tenant independently of both supplied files.
// ChangeToken is optional.
type Expected struct {
	IssuerID    string
	TenantID    string
	ChangeToken string
}

// Result reports only authenticated facts. TrustBundleID identifies the
// canonical trust document used for verification.
type Result struct {
	Manifest      Manifest
	EvidenceState string
	Unsettled     bool
	TrustBundleID string
}

// Verify reads and verifies exactly one v1 evidence file. It holds at most one
// record and the bounded contract and event references while hashing the body.
func Verify(r io.Reader, trust Trust, expected Expected) (Result, error) {
	return readBundle(r, expected, &trust)
}

// CheckFraming validates completeness, body integrity and the requested tenant
// and change. Verify authenticates the signature against independent trust.
func CheckFraming(r io.Reader, tenant, change string) error {
	_, err := readBundle(r, Expected{TenantID: tenant, ChangeToken: change}, nil)
	return err
}

func readBundle(r io.Reader, expected Expected, trust *Trust) (Result, error) {
	f := frameReader{reader: bufio.NewReaderSize(r, 64<<10)}
	magic, err := f.line()
	if err != nil {
		return Result{}, err
	}
	if string(magic)+"\n" != Magic {
		return Result{}, fmt.Errorf("%w: unknown magic or format version", ErrFraming)
	}
	h := sha256.New()
	h.Write([]byte(Magic))

	line, err := f.line()
	if err != nil {
		return Result{}, err
	}
	var state bodyState
	if err := state.readHeader(line); err != nil {
		return Result{}, err
	}
	state.counts.Headers = 1
	h.Write(line)
	h.Write([]byte{'\n'})

	for {
		bodyBytes := f.total
		line, err := f.line()
		if err != nil {
			return Result{}, err
		}
		if err := checkJSON(line); err != nil {
			return Result{}, err
		}
		var record struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			return Result{}, fmt.Errorf("%w: invalid record", ErrSchema)
		}
		if record.Type == "trailer" {
			var trailer Trailer
			if err := decodeCanonical(line, &trailer); err != nil {
				return Result{}, err
			}
			if _, err := f.reader.Peek(1); err != io.EOF {
				return Result{}, fmt.Errorf("%w: expected EOF after trailer", ErrFraming)
			}
			bodySHA256 := digestString([sha256.Size]byte(h.Sum(nil)))
			return state.finish(trailer, expected, trust, bodyBytes, bodySHA256)
		}
		if err := state.readRecord(record.Type, line); err != nil {
			return Result{}, err
		}
		h.Write(line)
		h.Write([]byte{'\n'})
	}
}

func (s *bodyState) finish(t Trailer, expected Expected, trust *Trust, bodyBytes int64, bodySHA256 string) (Result, error) {
	m := t.Manifest
	if m.Version != Version || m.Algorithm != Algorithm {
		return Result{}, fmt.Errorf("%w: unsupported manifest version or signature algorithm", ErrSchema)
	}
	// The writer's own invariant (SignedTrailer): nothing is signed before it was captured.
	// Without it here, a retained retired key could date its signature inside its interval
	// while the header claims a capture after its retirement.
	if m.SignedAt < m.CapturedAt {
		return Result{}, fmt.Errorf("%w: signed before captured", ErrSchema)
	}
	if trust != nil && (m.IssuerID != expected.IssuerID || m.IssuerID != trust.issuer) {
		return Result{}, ErrIssuer
	}
	if m.TenantID != expected.TenantID {
		return Result{}, ErrTenant
	}
	if expected.ChangeToken != "" && m.ChangeToken != expected.ChangeToken {
		return Result{}, ErrChange
	}
	header := s.header
	if m.IssuerID != header.IssuerID || m.TenantID != header.TenantID ||
		m.ChangeToken != header.ChangeToken || m.CapturedAt != header.CapturedAt {
		return Result{}, fmt.Errorf("%w: manifest and header identity or capture time differ", ErrIntegrity)
	}
	if m.BodyBytes != bodyBytes {
		return Result{}, fmt.Errorf("%w: body byte count", ErrIntegrity)
	}
	if m.BodySHA256 != bodySHA256 {
		return Result{}, fmt.Errorf("%w: body digest", ErrIntegrity)
	}
	if m.Counts != s.counts {
		return Result{}, fmt.Errorf("%w: record counts", ErrIntegrity)
	}
	if err := s.complete(); err != nil {
		return Result{}, err
	}

	signature, err := decodeBase64URL(t.Signature, ed25519.SignatureSize)
	if err != nil {
		return Result{}, ErrSignature
	}
	if trust == nil {
		return Result{}, nil
	}
	public, err := trust.keyFor(m)
	if err != nil {
		return Result{}, err
	}
	input, err := SigningInput(m)
	if err != nil {
		return Result{}, err
	}
	if !ed25519.Verify(public, input, signature) {
		return Result{}, ErrSignature
	}
	return Result{Manifest: m, EvidenceState: header.EvidenceState, Unsettled: header.Unsettled, TrustBundleID: trust.id}, nil
}
