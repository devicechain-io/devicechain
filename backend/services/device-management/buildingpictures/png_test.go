// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"
	"testing/iotest"
)

func samplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.SetNRGBA(2, 1, color.NRGBA{R: 200, G: 42, B: 3, A: 100})
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func chunk(kind string, data []byte) []byte {
	b := make([]byte, len(data)+12)
	binary.BigEndian.PutUint32(b, uint32(len(data)))
	copy(b[4:], kind)
	copy(b[8:], data)
	binary.BigEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[4:len(b)-4]))
	return b
}

func refuse(t *testing.T, r io.Reader, want error) {
	t.Helper()
	got, err := CheckPNG(r)
	if !errors.Is(err, want) || got.Bytes != nil || got.Width != 0 || got.Height != 0 || got.SHA256 != "" {
		t.Fatalf("got %d bytes, %dx%d, hash %q, error %v, want empty result and %v",
			len(got.Bytes), got.Width, got.Height, got.SHA256, err, want)
	}
}

func TestCleanPNG(t *testing.T) {
	src := samplePNG(t)
	got, err := CheckPNG(iotest.OneByteReader(bytes.NewReader(src)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 3 || got.Height != 2 || bytes.Equal(got.Bytes, src) {
		t.Fatal("expected a freshly encoded 3x2 PNG")
	}
	sum := sha256.Sum256(got.Bytes)
	if got.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("digest must identify the returned bytes")
	}
	img, err := png.Decode(bytes.NewReader(got.Bytes))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 3, 2) || img.At(2, 1) != (color.NRGBA{R: 200, G: 42, B: 3, A: 100}) {
		t.Fatal("re-encoding changed dimensions or pixels")
	}
}

func TestRejectTextChunk(t *testing.T) {
	raw := samplePNG(t)
	text := chunk("tEXt", []byte("Comment\x00hidden"))
	withText := bytes.Join([][]byte{raw[:33], text, raw[33:]}, nil)
	refuse(t, bytes.NewReader(withText), ErrMetadata)
}

func TestRejectAfterIEND(t *testing.T) {
	raw := samplePNG(t)
	for _, tail := range [][]byte{{0}, []byte("junk"), raw} {
		refuse(t, io.MultiReader(bytes.NewReader(raw), bytes.NewReader(tail)), ErrTrailing)
	}
}

func TestCountStreamedBytes(t *testing.T) {
	// No size hint. A valid prefix followed by a long body must hit the byte
	// limit even if a caller declared only the length of the prefix.
	raw := samplePNG(t)
	body := bytes.NewReader(make([]byte, 20_000_000+8192))
	stream := io.MultiReader(bytes.NewReader(raw), body)
	refuse(t, stream, ErrTooLarge)
	if n := len(raw) + int(body.Size()) - body.Len(); n != 20_000_001 {
		t.Fatalf("consumed %d bytes, want exactly the limit plus one overflow probe", n)
	}
	refuse(t, bytes.NewReader(make([]byte, 20_000_000)), ErrInvalidPNG)
}

func TestDimensionsBeforeDecode(t *testing.T) {
	raw := samplePNG(t)
	for _, size := range [][2]uint32{
		{16_385, 1}, {1, 16_385}, {8000, 5001}, {65_536, 65_536},
	} {
		header := bytes.Clone(raw[16:29])
		binary.BigEndian.PutUint32(header, size[0])
		binary.BigEndian.PutUint32(header[4:], size[1])
		body := bytes.Join([][]byte{raw[:8], chunk("IHDR", header), raw[33:]}, nil)
		_, err := checkPNG(bytes.NewReader(body), func(io.Reader) (image.Image, error) {
			t.Fatalf("pixel decoder called for %dx%d", size[0], size[1])
			return nil, ErrInvalidPNG
		})
		if !errors.Is(err, ErrDimensions) {
			t.Fatalf("%dx%d: got %v, want dimension refusal", size[0], size[1], err)
		}
	}
}

func TestHeaderAtLimits(t *testing.T) {
	raw := samplePNG(t)
	for _, size := range [][2]uint32{{16_384, 1}, {1, 16_384}, {8000, 5000}} {
		header := bytes.Clone(raw[16:29])
		binary.BigEndian.PutUint32(header, size[0])
		binary.BigEndian.PutUint32(header[4:], size[1])
		body := bytes.Join([][]byte{raw[:8], chunk("IHDR", header), raw[33:]}, nil)
		called := false
		_, err := checkPNG(bytes.NewReader(body), func(io.Reader) (image.Image, error) {
			called = true
			return nil, ErrInvalidPNG
		})
		if !called || !errors.Is(err, ErrInvalidPNG) {
			t.Fatalf("%dx%d: expected to reach pixel decoding, got %v", size[0], size[1], err)
		}
	}
}

func TestRejectMalformedPNG(t *testing.T) {
	raw := samplePNG(t)
	badCRC := bytes.Clone(raw)
	badCRC[len(raw)-1] ^= 1
	badData := bytes.Clone(raw[41 : len(raw)-16])
	badData[0] ^= 1
	for name, body := range map[string][]byte{
		"empty":         nil,
		"other format":  []byte("<svg/>"),
		"signature":     raw[:8],
		"no IEND":       raw[:len(raw)-12],
		"truncated":     raw[:len(raw)-1],
		"CRC":           badCRC,
		"duplicate":     bytes.Join([][]byte{raw[:33], raw[8:]}, nil),
		"bad zlib":      bytes.Join([][]byte{raw[:33], chunk("IDAT", badData), raw[len(raw)-12:]}, nil),
		"huge chunk":    bytes.Join([][]byte{raw[:33], {255, 255, 255, 255}, raw[37:]}, nil),
		"unknown chunk": bytes.Join([][]byte{raw[:33], chunk("ABCD", nil), raw[33:]}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			refuse(t, bytes.NewReader(body), ErrInvalidPNG)
		})
	}
}

func TestRejectAnimation(t *testing.T) {
	raw := samplePNG(t)
	for _, kind := range []string{"acTL", "fcTL", "fdAT"} {
		body := bytes.Join([][]byte{raw[:33], chunk(kind, make([]byte, 8)), raw[33:]}, nil)
		refuse(t, bytes.NewReader(body), ErrAnimation)
	}
}

func TestReadFailureAfterValidPNG(t *testing.T) {
	fault := errors.New("interrupted")
	refuse(t, io.MultiReader(bytes.NewReader(samplePNG(t)), iotest.ErrReader(fault)), fault)
}

func TestOutputByteLimit(t *testing.T) {
	var dst pngBuffer
	if n, err := dst.Write(make([]byte, 20_000_000)); n != 20_000_000 || err != nil {
		t.Fatalf("at limit: %d, %v", n, err)
	}
	if n, err := dst.Write([]byte{1}); n != 0 || !errors.Is(err, ErrTooLarge) || len(dst) != 20_000_000 {
		t.Fatalf("over limit: %d, %v, stored %d bytes", n, err, len(dst))
	}
}
