package api

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"

	"gitness-api/internal/httpx"
)

const (
	maxAvatar  = 200 << 10
	pngSide    = 512      // enough for a logo of 240 pixels on the finest screens
	maxDecoded = 24 << 20 // pixels: a small WebP file may hide a huge picture
)

// avatarTypes are GitLab's, without the ones which some browsers can't show.
var avatarTypes = []string{".png", ".jpg", ".jpeg", ".gif", ".bmp", ".ico", ".webp"}

// avatar is a sent picture. Without content, the picture is removed.
type avatar struct {
	sent    bool
	name    string
	content []byte
}

// avatarOf reads the picture of a request, and refuses a wrong one before anything is saved.
func avatarOf(c *C) (a avatar, err error) {
	h := c.P.File("avatar")
	if h == nil {
		a.sent = c.P.Has("avatar") && c.P.Str("avatar") == ""
		return a, nil
	}
	wrong := func(why string) (avatar, error) { return avatar{}, httpx.Invalid(M{"avatar": []string{why}}) }
	name := fileName(h.Filename)
	if !slices.Contains(avatarTypes, strings.ToLower(path.Ext(name))) {
		return wrong("file format is not supported. Please try one of the following supported formats: image/png, image/jpeg, image/gif, image/bmp, image/vnd.microsoft.icon, image/webp")
	}
	if h.Size > maxAvatar {
		return wrong("is too big (should be at most 200 KiB)")
	}
	f, err := h.Open()
	if err != nil {
		return a, err
	}
	defer f.Close()
	content, err := io.ReadAll(f)
	if err != nil {
		return a, err
	}
	if len(content) == 0 {
		return wrong("is empty")
	}
	name, content = webpAsPNG(name, content)
	return avatar{true, name, content}, nil
}

// webpAsPNG converts a WebP picture to PNG, which opens everywhere: mails, chats, old browsers.
// A large one is reduced, as a PNG is much heavier. The animated ones aren't converted.
func webpAsPNG(name string, content []byte) (string, []byte) {
	if http.DetectContentType(content) != "image/webp" {
		return name, content
	}
	size, err := webp.DecodeConfig(bytes.NewReader(content))
	if err != nil || size.Width*size.Height > maxDecoded {
		return name, content
	}
	img, err := webp.Decode(bytes.NewReader(content))
	if err != nil {
		return name, content
	}
	if side := max(size.Width, size.Height); side > pngSide {
		small := image.NewNRGBA(image.Rect(0, 0, max(1, size.Width*pngSide/side), max(1, size.Height*pngSide/side)))
		draw.CatmullRom.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = small
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return name, content
	}
	return strings.TrimSuffix(name, path.Ext(name)) + ".png", out.Bytes()
}
