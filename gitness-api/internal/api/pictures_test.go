package api

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"testing"
)

// Red pictures of 4 × 4 pixels, whose first one is transparent, made by cwebp.
const (
	webpLossless = "UklGRh4AAABXRUJQVlA4TBIAAAAvA8AAEA8Q8x/zH4w7PET0Pxw="
	webpLossy    = "UklGRmQAAABXRUJQVlA4WAoAAAAQAAAAAwAAAwAAQUxQSA0AAAABDzD/ERHiDg8R/Q8HAFZQOCAwAAAA0AEAnQEqBAAEAAFAJiWgAnS6AfgAA7AA/vLrf/zYFc1z7/f/0uD9Lg/S4P/SkAAA"
)

func TestWebpAsPNG(t *testing.T) {
	for kind, text := range map[string]string{"lossless": webpLossless, "lossy": webpLossy} {
		in, _ := base64.StdEncoding.DecodeString(text)
		name, out := webpAsPNG("logo.webp", in)
		if name != "logo.png" {
			t.Fatalf("%s: %s", kind, name)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 4 {
			t.Fatalf("%s: size %v", kind, b)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Fatalf("%s: the transparency is lost", kind)
		}
		if r, _, _, a := img.At(2, 2).RGBA(); a == 0 || r < 0xe000 {
			t.Fatalf("%s: the color is lost", kind)
		}
	}
	for name, content := range map[string]string{"a.jpg": "\xff\xd8\xff\xe0 a JPEG", "b.webp": "RIFF\x10\x00\x00\x00WEBPVP8 broken"} {
		if got, out := webpAsPNG(name, []byte(content)); got != name || string(out) != content {
			t.Fatalf("%s has changed", name)
		}
	}
}
