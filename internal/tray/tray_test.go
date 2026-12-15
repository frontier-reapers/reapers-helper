package tray

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPngToARGBPixmap(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 0xFF, G: 0x10, B: 0x20, A: 0xFF})
	img.SetNRGBA(1, 0, color.NRGBA{R: 0x00, G: 0x80, B: 0x40, A: 0xFF})
	img.SetNRGBA(0, 1, color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x00})
	img.SetNRGBA(1, 1, color.NRGBA{R: 0xFA, G: 0xFA, B: 0xE5, A: 0xFF})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	px, err := pngToARGBPixmap(buf.Bytes())
	if err != nil {
		t.Fatalf("pngToARGBPixmap: %v", err)
	}
	if px.Width != 2 || px.Height != 2 {
		t.Fatalf("got dimensions %dx%d, want 2x2", px.Width, px.Height)
	}
	want := []byte{
		0xFF, 0xFF, 0x10, 0x20,
		0xFF, 0x00, 0x80, 0x40,
		0x00, 0x00, 0x00, 0x00,
		0xFF, 0xFA, 0xFA, 0xE5,
	}
	if !bytes.Equal(px.Pixels, want) {
		t.Fatalf("pixels = %x, want %x", px.Pixels, want)
	}

	if _, err := pngToARGBPixmap([]byte("not-a-png")); err == nil {
		t.Fatalf("expected error for invalid png data")
	}
}

func TestHandleStopNilAndIdempotent(t *testing.T) {
	var nilHandle *Handle
	nilHandle.Stop()

	calls := 0
	h := &Handle{stopFn: func() { calls++ }}
	h.Stop()
	h.Stop()
	if calls != 1 {
		t.Fatalf("stopFn called %d times, want 1", calls)
	}
}
