// Package logos prepares channel artwork for local display and private tuners.
package logos

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const MaxBytes = 2 << 20
const maxEdge = 320

var ErrTooLarge = errors.New("choose a logo of 2 MiB or less")
var errImageRead = errors.New("could not read the image")
var errDimensions = errors.New("use a logo up to 8 megapixels and 4096 pixels per side")
var errInvalid = errors.New("choose a valid PNG, JPEG, or WebP image")

// Normalise checks dimensions before allocating a frame and emits only a
// freshly encoded PNG. Do not forward metadata, original bytes or MIME types.
func Normalise(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, errImageRead
	}
	if len(raw) > MaxBytes {
		return nil, ErrTooLarge
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") {
		return nil, errInvalid
	}
	if c.Width < 1 || c.Height < 1 || c.Width > 4096 || c.Height > 4096 || c.Width*c.Height > 8_000_000 {
		return nil, errDimensions
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil || src.Bounds().Dx() != c.Width || src.Bounds().Dy() != c.Height {
		return nil, errInvalid
	}
	if longest := max(c.Width, c.Height); longest > maxEdge {
		w, h := max(1, c.Width*maxEdge/longest), max(1, c.Height*maxEdge/longest)
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = dst
	}
	var out bytes.Buffer
	if err := png.Encode(&out, src); err != nil {
		return nil, errInvalid
	}
	return out.Bytes(), nil
}

// Serve uses a content revision for cache validation on both listeners.
func Serve(w http.ResponseWriter, r *http.Request, revision string, data []byte) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if w.Header().Get("Cache-Control") != "private, no-cache" {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	}
	w.Header().Set("ETag", `"`+revision+`"`)
	http.ServeContent(w, r, "logo.png", time.Time{}, bytes.NewReader(data))
}
