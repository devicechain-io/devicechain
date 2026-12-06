// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkevidence

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestWriteBodyMatchesGolden(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(goldenBundle, "\n"), "\n")
	var header Header
	if err := json.Unmarshal([]byte(lines[1]), &header); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	summary, err := WriteBody(&out, header, func(yield func(any) error) error {
		for _, line := range lines[2 : len(lines)-1] {
			var record struct{ Type string }
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				return err
			}
			var value any
			switch record.Type {
			case "contract":
				var v Contract
				if err := json.Unmarshal([]byte(line), &v); err != nil {
					return err
				}
				value = v
			case "target":
				var v Target
				if err := json.Unmarshal([]byte(line), &v); err != nil {
					return err
				}
				value = v
			case "event":
				var v Event
				if err := json.Unmarshal([]byte(line), &v); err != nil {
					return err
				}
				value = v
			}
			if err := yield(value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != strings.Join(lines[:len(lines)-1], "\n")+"\n" {
		t.Fatal("body differs from the pinned v1 bytes")
	}
	var trailer Trailer
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &trailer); err != nil {
		t.Fatal(err)
	}
	m := trailer.Manifest
	want := BodySummary{IssuerID: m.IssuerID, TenantID: m.TenantID, ChangeToken: m.ChangeToken,
		CapturedAt: m.CapturedAt, Counts: m.Counts, BodyBytes: m.BodyBytes, BodySHA256: m.BodySHA256}
	if summary != want {
		t.Fatalf("got summary %+v, want %+v", summary, want)
	}
	seed, err := hex.DecodeString(testSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := summary.SignedTrailer(m.SignedAt, ed25519.NewKeyFromSeed(seed))
	if err != nil || out.String()+string(signed) != goldenBundle {
		t.Fatalf("issued evidence differs from the pinned v1 bytes: %v", err)
	}
	// Increasing the original four-digit body length to nine digits makes
	// the trailer five bytes longer. The complete file includes its final LF.
	summary.BodyBytes = MaxFileSize - int64(len(lines[len(lines)-1])) - 5 - 1
	if err := summary.checkFileSize(); err != nil {
		t.Fatalf("exact file limit: %v", err)
	}
	summary.BodyBytes++
	if err := summary.checkFileSize(); !errors.Is(err, ErrLimit) {
		t.Fatalf("one byte over file limit: %v", err)
	}
}

func TestWriteBodyRejectsOversizedRecord(t *testing.T) {
	var header Header
	if err := json.Unmarshal([]byte(strings.Split(goldenBundle, "\n")[1]), &header); err != nil {
		t.Fatal(err)
	}
	header.Name = strings.Repeat("x", MaxRecordSize)
	_, err := WriteBody(io.Discard, header, func(func(any) error) error {
		t.Fatal("requested records after exceeding the header size limit")
		return nil
	})
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized record: %v", err)
	}
}
