// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package buildingpictures checks normalized floor plan uploads.
package buildingpictures

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"io"
)

const (
	MaxBytes  = 20_000_000
	MaxPixels = 40_000_000
	MaxSide   = 16_384
)

var (
	ErrTooLarge   = errors.New("picture exceeds byte limit")
	ErrDimensions = errors.New("picture exceeds dimension limits")
	ErrInvalidPNG = errors.New("invalid PNG")
	ErrMetadata   = errors.New("PNG metadata refused")
	ErrAnimation  = errors.New("animated PNG refused")
	ErrTrailing   = errors.New("data after PNG end")
)

// Picture describes the re-encoded PNG. SHA256 is lowercase hex over Bytes.
type Picture struct {
	Bytes  []byte
	Width  int
	Height int
	SHA256 string
}

// CheckPNG accepts one still PNG. An exact-limit body requires one EOF probe
// to distinguish it from a longer stream. Never trust a declared length.
//
// Per call, the input and output share one buffer capped at 20 MB. At most
// 40 million pixels at 8 bytes each (16-bit RGBA) cost 320 MB. Even counting
// all Adam7 pass images together adds at most another 320 MB. Budget 660 MB
// for bulk data plus codec state and scanlines bounded by MaxSide. Callers
// must limit concurrent checks and set read deadlines.
func CheckPNG(r io.Reader) (Picture, error) {
	return checkPNG(r, png.Decode)
}

func checkPNG(r io.Reader, decode func(io.Reader) (image.Image, error)) (Picture, error) {
	var buf pngBuffer
	if _, err := io.Copy(&buf, io.LimitReader(r, MaxBytes+1)); err != nil {
		return Picture{}, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(buf))
	if err != nil {
		return Picture{}, ErrInvalidPNG
	}
	if cfg.Width > MaxSide || cfg.Height > MaxSide || int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return Picture{}, ErrDimensions
	}
	if err := checkChunks(buf); err != nil {
		return Picture{}, err
	}
	img, err := decode(bytes.NewReader(buf))
	if err != nil {
		return Picture{}, ErrInvalidPNG
	}

	// Decode owns its pixels. Reuse the upload space and expose only the
	// newly encoded portion, including in the capacity of the result.
	buf = buf[:0]
	if err := png.Encode(&buf, img); err != nil {
		return Picture{}, err
	}
	sum := sha256.Sum256(buf)
	return Picture{
		Bytes:  buf[:len(buf):len(buf)],
		Width:  cfg.Width,
		Height: cfg.Height,
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

// image/png checks critical chunk order, CRCs and the inflated scanlines,
// but skips unknown chunks and stops at IEND. Allow only rendering chunks.
func checkChunks(data []byte) error {
	// DecodeConfig has already verified the signature and the first IHDR.
	rest := data[33:]
	for len(rest) >= 12 {
		size := binary.BigEndian.Uint32(rest)
		if size > uint32(len(rest)-12) {
			return ErrInvalidPNG
		}
		end := 8 + int(size)
		if crc32.ChecksumIEEE(rest[4:end]) != binary.BigEndian.Uint32(rest[end:]) {
			return ErrInvalidPNG
		}
		kind := string(rest[4:8])
		rest = rest[end+4:]
		switch kind {
		case "PLTE", "tRNS", "IDAT":
		case "IEND":
			if len(rest) != 0 {
				return ErrTrailing
			}
			return nil
		case "acTL", "fcTL", "fdAT":
			return ErrAnimation
		default:
			if kind[0]&0x20 != 0 {
				return ErrMetadata
			}
			return ErrInvalidPNG
		}
	}
	return ErrInvalidPNG
}

// Limit both writes and backing capacity, including when a small upload
// expands beyond the byte limit during re-encoding.
type pngBuffer []byte

func (b *pngBuffer) Write(p []byte) (int, error) {
	if len(p) > MaxBytes-len(*b) {
		return 0, ErrTooLarge
	}
	need := len(*b) + len(p)
	if need > cap(*b) {
		next := make([]byte, len(*b), min(MaxBytes, max(need, 2*cap(*b))))
		copy(next, *b)
		*b = next
	}
	*b = append(*b, p...)
	return len(p), nil
}
