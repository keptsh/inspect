// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 kept contributors

package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"  // register decoder
	_ "image/jpeg" // register decoder
	_ "image/png"  // register decoder
	"math/bits"
)

// maxPixels bounds how much memory decoding one image can take. A small file
// can claim huge dimensions.
const maxPixels = 64_000_000

// thumbSize is the side of the grayscale thumbnail compared pixel by pixel.
const thumbSize = 16

// Features is the compact fingerprint stored for each image.
type Features struct {
	DHash uint64 `json:"dhash"` // 64-bit difference hash (9x8 gradient)
	Thumb []byte `json:"thumb"` // thumbSize*thumbSize grayscale pixels
}

// Extract decodes an image and computes its features. It returns the
// decoded format name ("png", "jpeg", "gif").
func Extract(data []byte) (Features, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Features{}, "", fmt.Errorf("decode image: %w", err)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return Features{}, "", fmt.Errorf("image is too large: %dx%d, the limit is 64 megapixels", cfg.Width, cfg.Height)
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Features{}, "", fmt.Errorf("decode image: %w", err)
	}
	b := img.Bounds()
	if b.Dx() < 1 || b.Dy() < 1 {
		return Features{}, "", fmt.Errorf("empty image")
	}
	h := gray(img, 9, 8)
	var hash uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			hash <<= 1
			if h[y*9+x] > h[y*9+x+1] {
				hash |= 1
			}
		}
	}
	return Features{DHash: hash, Thumb: gray(img, thumbSize, thumbSize)}, format, nil
}

// gray downsamples img to w x h luminance values by box averaging.
func gray(img image.Image, w, h int) []byte {
	b := img.Bounds()
	out := make([]byte, w*h)
	for ty := 0; ty < h; ty++ {
		y0 := b.Min.Y + ty*b.Dy()/h
		y1 := b.Min.Y + (ty+1)*b.Dy()/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for tx := 0; tx < w; tx++ {
			x0 := b.Min.X + tx*b.Dx()/w
			x1 := b.Min.X + (tx+1)*b.Dx()/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sum, n uint64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r, g, bl, _ := img.At(x, y).RGBA() // 16-bit channels
					sum += (299*uint64(r) + 587*uint64(g) + 114*uint64(bl)) / 1000
					n++
				}
			}
			out[ty*w+tx] = byte(sum / n >> 8)
		}
	}
	return out
}

// Distance compares two fingerprints. hashDist and pixelDist are each in
// [0,1]; score is their mean and is what the anomaly threshold applies to.
func Distance(a, b Features) (score, hashDist, pixelDist float64) {
	hashDist = float64(bits.OnesCount64(a.DHash^b.DHash)) / 64
	var sum int
	n := len(a.Thumb)
	if len(b.Thumb) < n {
		n = len(b.Thumb)
	}
	for i := 0; i < n; i++ {
		d := int(a.Thumb[i]) - int(b.Thumb[i])
		if d < 0 {
			d = -d
		}
		sum += d
	}
	if n > 0 {
		pixelDist = float64(sum) / float64(n*255)
	} else {
		pixelDist = 1
	}
	return (hashDist + pixelDist) / 2, hashDist, pixelDist
}
