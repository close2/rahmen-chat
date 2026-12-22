package web

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png"

	"github.com/close2/rahmen-chat/internal/store"
)

const (
	maxUpload = 8 << 20 // bytes
	maxSide   = 800     // pixels, longer side as stored
	maxPixels = 40e6    // refuse to unpack anything larger
)

var errImage = errors.New("not a usable image")

// cleanImage decodes and re-encodes an uploaded PNG or JPEG. That limits its
// size and drops hidden data such as the place where a photo was taken. The
// browser has already turned photos upright (editor.js).
func cleanImage(data []byte) (store.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || float64(cfg.Width)*float64(cfg.Height) > maxPixels {
		return store.Image{}, errImage
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return store.Image{}, errImage
	}
	// JPEG has no transparency; put the picture on white.
	flat := image.NewRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, src.Bounds().Min, draw.Over)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, shrink(flat), &jpeg.Options{Quality: 85}); err != nil {
		return store.Image{}, err
	}
	return store.Image{Type: "image/jpeg", Data: out.Bytes()}, nil
}

// shrink averages source pixels so that the longer side is at most maxSide.
func shrink(src *image.RGBA) *image.RGBA {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	long := max(w, h)
	if long <= maxSide {
		return src
	}
	nw, nh := max(1, w*maxSide/long), max(1, h*maxSide/long)
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0, y1 := y*h/nh, (y+1)*h/nh
		for x := range nw {
			x0, x1 := x*w/nw, (x+1)*w/nw
			var r, g, b, n int
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					i := src.PixOffset(sx, sy)
					r, g, b, n = r+int(src.Pix[i]), g+int(src.Pix[i+1]), b+int(src.Pix[i+2]), n+1
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(b / n), 255})
		}
	}
	return dst
}
