package browser

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
)

var (
	maskFillColor   = color.RGBA{R: 0x11, G: 0x13, B: 0x18, A: 0xff} // #111318
	maskBorderColor = color.RGBA{R: 0xe0, G: 0x5d, B: 0x5d, A: 0xff} // #e05d5d
)

// MaskScreenshotPNG paints an opaque #111318 rectangle with a #e05d5d border
// over every rect (scaled by dpr) in the supplied PNG image.
// Always returns a valid PNG; if len(rects) == 0 returns pngBytes unchanged.
func MaskScreenshotPNG(pngBytes []byte, rects []Rect, dpr float64) ([]byte, error) {
	if len(rects) == 0 || len(pngBytes) == 0 {
		return pngBytes, nil
	}
	if dpr <= 0 {
		dpr = 1
	}

	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, fmt.Errorf("browser: decode screenshot PNG: %w", err)
	}

	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)

	fillImg := image.NewUniform(maskFillColor)
	borderImg := image.NewUniform(maskBorderColor)

	for _, r := range rects {
		if r.Width <= 0 || r.Height <= 0 {
			continue
		}
		x0 := int(math.Floor(r.X * dpr))
		y0 := int(math.Floor(r.Y * dpr))
		x1 := int(math.Ceil((r.X + r.Width) * dpr))
		y1 := int(math.Ceil((r.Y + r.Height) * dpr))

		// Small safety padding around password/tainted fields.
		pad := int(math.Round(2 * dpr))
		if pad < 1 {
			pad = 1
		}
		box := image.Rect(x0-pad, y0-pad, x1+pad, y1+pad).Intersect(bounds)
		if box.Empty() {
			continue
		}

		draw.Draw(dst, box, fillImg, image.Point{}, draw.Src)

		// Draw crisp 2px border (scaled by dpr, clamped to box dimensions).
		bt := int(math.Round(2 * dpr))
		if bt < 1 {
			bt = 1
		}
		top := image.Rect(box.Min.X, box.Min.Y, box.Max.X, minInt(box.Min.Y+bt, box.Max.Y))
		bottom := image.Rect(box.Min.X, maxInt(box.Max.Y-bt, box.Min.Y), box.Max.X, box.Max.Y)
		left := image.Rect(box.Min.X, box.Min.Y, minInt(box.Min.X+bt, box.Max.X), box.Max.Y)
		right := image.Rect(maxInt(box.Max.X-bt, box.Min.X), box.Min.Y, box.Max.X, box.Max.Y)

		draw.Draw(dst, top, borderImg, image.Point{}, draw.Src)
		draw.Draw(dst, bottom, borderImg, image.Point{}, draw.Src)
		draw.Draw(dst, left, borderImg, image.Point{}, draw.Src)
		draw.Draw(dst, right, borderImg, image.Point{}, draw.Src)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, fmt.Errorf("browser: encode masked screenshot PNG: %w", err)
	}
	return buf.Bytes(), nil
}

// CropScreenshotPNG crops pngBytes to rect (scaled by dpr).
func CropScreenshotPNG(pngBytes []byte, rect Rect, dpr float64) ([]byte, int, int, error) {
	if dpr <= 0 {
		dpr = 1
	}
	src, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("browser: decode screenshot PNG for crop: %w", err)
	}
	bounds := src.Bounds()
	crop := image.Rect(
		int(math.Floor(rect.X*dpr)),
		int(math.Floor(rect.Y*dpr)),
		int(math.Ceil((rect.X+rect.Width)*dpr)),
		int(math.Ceil((rect.Y+rect.Height)*dpr)),
	).Intersect(bounds)
	if crop.Empty() {
		return pngBytes, bounds.Dx(), bounds.Dy(), nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(dst, dst.Bounds(), src, crop.Min, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, 0, 0, fmt.Errorf("browser: encode cropped screenshot PNG: %w", err)
	}
	return buf.Bytes(), crop.Dx(), crop.Dy(), nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
