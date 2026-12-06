// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"hash"
	"io"
	"strings"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// BodySummary describes a complete, unsigned v1 body for later issuance.
type BodySummary struct {
	IssuerID    string
	TenantID    string
	ChangeToken string
	CapturedAt  Timestamp
	Counts      Counts
	BodyBytes   int64
	BodySHA256  string
}

// WriteBody writes the magic and validated body records to a staging writer.
// Supply synchronously yields Contract, Target and Event values in wire order.
// On any error the caller must discard the staging output.
func WriteBody(dst io.Writer, header Header, supply func(yield func(any) error) error) (BodySummary, error) {
	w := bodyWriter{dst: dst, hash: sha256.New()}
	if err := w.write([]byte(Magic)); err != nil {
		return BodySummary{}, err
	}
	if err := w.record(header, w.state.readHeader); err != nil {
		return BodySummary{}, err
	}
	w.state.counts.Headers = 1
	var recordErr error
	err := supply(func(value any) error {
		if recordErr == nil {
			recordErr = w.add(value)
		}
		return recordErr
	})
	if err != nil {
		return BodySummary{}, err
	}
	if recordErr != nil {
		return BodySummary{}, recordErr
	}
	if err := w.state.complete(); err != nil {
		return BodySummary{}, err
	}
	summary := BodySummary{
		IssuerID: header.IssuerID, TenantID: header.TenantID, ChangeToken: header.ChangeToken,
		CapturedAt: header.CapturedAt, Counts: w.state.counts, BodyBytes: w.size,
		BodySHA256: digestString([sha256.Size]byte(w.hash.Sum(nil))),
	}
	if err := summary.checkFileSize(); err != nil {
		return BodySummary{}, err
	}
	return summary, nil
}

type bodyWriter struct {
	dst   io.Writer
	hash  hash.Hash
	size  int64
	state bodyState
}

func (w *bodyWriter) add(value any) error {
	var kind string
	switch r := value.(type) {
	case Contract:
		if r.Type == "contract" {
			kind = r.Type
		}
	case Target:
		if r.Type == "target" {
			kind = r.Type
		}
	case Event:
		if r.Type == "event" {
			kind = r.Type
		}
	}
	return w.record(value, func(raw []byte) error { return w.state.readRecord(kind, raw) })
}

func (w *bodyWriter) record(value any, validate func([]byte) error) error {
	raw, err := ledger.Canonical(value)
	if err != nil {
		return err
	}
	if len(raw) > MaxRecordSize {
		return ErrLimit
	}
	if err := validate(raw); err != nil {
		return err
	}
	return w.write(append(raw, '\n'))
}

func (w *bodyWriter) write(raw []byte) error {
	if w.size+int64(len(raw)) > MaxFileSize {
		return ErrLimit
	}
	n, err := w.dst.Write(raw)
	if err != nil {
		return err
	}
	if n != len(raw) {
		return io.ErrShortWrite
	}
	w.hash.Write(raw)
	w.size += int64(n)
	return nil
}

func (s BodySummary) checkFileSize() error {
	// The unsigned body already determines the trailer length. The future
	// key ID, signing timestamp and signature have fixed encoded widths.
	raw, err := ledger.Canonical(Trailer{
		Type:      "trailer",
		Manifest:  s.manifest(s.CapturedAt, "sha256:"+strings.Repeat("0", 64)),
		Signature: strings.Repeat("A", base64.RawURLEncoding.EncodedLen(ed25519.SignatureSize)),
	})
	if err != nil {
		return err
	}
	if len(raw) > MaxRecordSize || s.BodyBytes+int64(len(raw))+1 > MaxFileSize {
		return ErrLimit
	}
	return nil
}

func (s BodySummary) manifest(signedAt Timestamp, keyID string) Manifest {
	return Manifest{
		Version: Version, Algorithm: Algorithm, KeyID: keyID,
		IssuerID: s.IssuerID, TenantID: s.TenantID, ChangeToken: s.ChangeToken,
		CapturedAt: s.CapturedAt, SignedAt: signedAt, Counts: s.Counts,
		BodyBytes: s.BodyBytes, BodySHA256: s.BodySHA256,
	}
}

// SignedTrailer issues the canonical trailer, including its final LF, for a
// successfully staged body.
func (s BodySummary) SignedTrailer(signedAt Timestamp, key ed25519.PrivateKey) ([]byte, error) {
	if signedAt < s.CapturedAt {
		return nil, ErrSchema
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, ErrSignature
	}
	m := s.manifest(signedAt, KeyID(key.Public().(ed25519.PublicKey)))
	input, err := SigningInput(m)
	if err != nil {
		return nil, err
	}
	raw, err := ledger.Canonical(Trailer{
		Type: "trailer", Manifest: m,
		Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, input)),
	})
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxRecordSize || s.BodyBytes+int64(len(raw))+1 > MaxFileSize {
		return nil, ErrLimit
	}
	return append(raw, '\n'), nil
}
