package appicon

import (
	"bytes"
	"image/png"
	"testing"
)

func TestEmbeddedPNG(t *testing.T) {
	if len(PNG) == 0 {
		t.Fatal("embedded PNG is empty")
	}
	img, err := png.Decode(bytes.NewReader(PNG))
	if err != nil {
		t.Fatalf("decode embedded PNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != 256 || b.Dy() != 256 {
		t.Fatalf("icon dimensions = %dx%d, want 256x256", b.Dx(), b.Dy())
	}
}
