// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"runtime"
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

// A single pixel occupies only the first pass even with Adam7. Each row
// starts with filter zero and holds transparent black RGBA samples.
func rgbaPNG(t *testing.T, width, height, rows int, depth, interlace byte) []byte {
	t.Helper()
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header, uint32(width))
	binary.BigEndian.PutUint32(header[4:], uint32(height))
	header[8], header[9], header[12] = depth, 6, interlace

	var data bytes.Buffer
	w, err := zlib.NewWriterLevel(&data, zlib.BestSpeed)
	if err != nil {
		t.Fatal(err)
	}
	row := make([]byte, 1+width*4*int(depth)/8)
	for range rows {
		if _, err := w.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.Join([][]byte{
		[]byte("\x89PNG\r\n\x1a\n"), chunk("IHDR", header),
		chunk("IDAT", data.Bytes()), chunk("IEND", nil),
	}, nil)
}

func refuseBeforeDecode(t *testing.T, body []byte, want error) {
	t.Helper()
	_, err := checkPNG(bytes.NewReader(body), func(io.Reader) (image.Image, error) {
		t.Fatalf("pixel decoder called, want %v before decode", want)
		return nil, ErrInvalidPNG
	})
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestReject16BitBeforeDecode(t *testing.T) {
	refuseBeforeDecode(t, rgbaPNG(t, 1, 1, 1, 16, 0), ErrBitDepth)
}

func TestRejectInterlacedBeforeDecode(t *testing.T) {
	refuseBeforeDecode(t, rgbaPNG(t, 1, 1, 1, 8, 1), ErrInterlaced)
}

func TestPixelLimitAllocations(t *testing.T) {
	// Measure only CheckPNG. TotalAlloc includes discarded buffers even
	// if a collection runs while the picture is being re-encoded.
	body := rgbaPNG(t, 4000, 5000, 5000, 8, 0)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := CheckPNG(bytes.NewReader(body))
	runtime.ReadMemStats(&after)
	if err != nil || got.Width != 4000 || got.Height != 5000 || len(got.Bytes) == 0 {
		t.Fatalf("at pixel limit: got %dx%d, %d bytes, %v", got.Width, got.Height, len(got.Bytes), err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n >= 130_000_000 {
		t.Fatalf("CheckPNG allocated %d bytes, want under 130 MB", n)
	}
}

func TestRejectExcessScanlines(t *testing.T) {
	// One 1x1 scanline is five bytes. Supply 10 MB of valid scanlines in
	// one zlib stream, with a valid checksum and no bytes after IEND.
	body := rgbaPNG(t, 1, 1, 2_000_000, 8, 0)
	refuse(t, bytes.NewReader(body), ErrInvalidPNG)

	// Check that the decoder stops early, even allowing for read-ahead.
	r := bytes.NewReader(body)
	if _, err := png.Decode(r); err == nil || r.Len() < len(body)/2 {
		t.Fatalf("decoder left %d of %d bytes unread, error %v", r.Len(), len(body), err)
	}
}

func TestDimensionsBeforeDecode(t *testing.T) {
	raw := samplePNG(t)
	for _, size := range [][2]uint32{
		{16_385, 1}, {1, 16_385}, {4000, 5001}, {65_536, 65_536},
	} {
		header := bytes.Clone(raw[16:29])
		binary.BigEndian.PutUint32(header, size[0])
		binary.BigEndian.PutUint32(header[4:], size[1])
		body := bytes.Join([][]byte{raw[:8], chunk("IHDR", header), raw[33:]}, nil)
		refuseBeforeDecode(t, body, ErrDimensions)
	}
}

func TestHeaderAtLimits(t *testing.T) {
	raw := samplePNG(t)
	for _, size := range [][2]uint32{{16_384, 1}, {1, 16_384}, {4000, 5000}} {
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
