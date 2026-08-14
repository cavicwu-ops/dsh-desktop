// Command icon renders the DeepSeek Harness app icon (a blue rounded square
// with a white "D" monogram) and writes both a PNG and a multi-size ICO.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	out := "."
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	_ = os.MkdirAll(out, 0o755)

	pngPath := filepath.Join(out, "DeepSeekHarness.png")
	if err := writePNG(pngPath, renderIcon(256)); err != nil {
		fmt.Fprintln(os.Stderr, "png:", err)
		os.Exit(1)
	}

	sizes := []int{256, 64, 48, 32, 16}
	var entries []icoEntry
	var blobs [][]byte
	offset := 6 + 16*len(sizes)
	for _, s := range sizes {
		img := renderIcon(s)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			fmt.Fprintln(os.Stderr, "encode:", err)
			os.Exit(1)
		}
		blobs = append(blobs, buf.Bytes())
		entries = append(entries, icoEntry{
			width:  uint8(s % 256), // 256 -> 0
			height: uint8(s % 256),
			planes: 1,
			bitcnt: 32,
			size:   uint32(buf.Len()),
			offset: uint32(offset),
		})
		offset += buf.Len()
	}

	icoPath := filepath.Join(out, "DeepSeekHarness.ico")
	if err := writeICO(icoPath, entries, blobs); err != nil {
		fmt.Fprintln(os.Stderr, "ico:", err)
		os.Exit(1)
	}
	fmt.Println("wrote", pngPath, "and", icoPath)
}

type icoEntry struct {
	width, height  uint8
	planes, bitcnt uint16 // WORD per ICONDIRENTRY — must be 2 bytes, not 1
	size, offset   uint32
}

func writeICO(path string, entries []icoEntry, blobs [][]byte) error {
	var buf bytes.Buffer
	// ICONDIR
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // type: icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(entries)))
	for _, e := range entries {
		_ = binary.Write(&buf, binary.LittleEndian, e.width)
		_ = binary.Write(&buf, binary.LittleEndian, e.height)
		_ = binary.Write(&buf, binary.LittleEndian, uint8(0)) // color count
		_ = binary.Write(&buf, binary.LittleEndian, uint8(0)) // reserved
		_ = binary.Write(&buf, binary.LittleEndian, e.planes)
		_ = binary.Write(&buf, binary.LittleEndian, e.bitcnt)
		_ = binary.Write(&buf, binary.LittleEndian, e.size)
		_ = binary.Write(&buf, binary.LittleEndian, e.offset)
	}
	for _, b := range blobs {
		buf.Write(b)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// renderIcon draws the icon at the given size (square) with anti-aliasing
// via 4x supersampling.
func renderIcon(size int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	ss := 4
	step := 1.0 / float64(ss)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					fx := (float64(x) + (float64(sx)+0.5)*step) / float64(size)
					fy := (float64(y) + (float64(sy)+0.5)*step) / float64(size)
					cr, cg, cb, ca := sample(fx, fy)
					r += cr
					g += cg
					b += cb
					a += ca
				}
			}
			n := float64(ss * ss)
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(math.Round(r / n)),
				G: uint8(math.Round(g / n)),
				B: uint8(math.Round(b / n)),
				A: uint8(math.Round(a / n)),
			})
		}
	}
	return img
}

// sample returns RGBA (0..255) for normalized coordinates (0..1).
func sample(fx, fy float64) (float64, float64, float64, float64) {
	bgR, bgG, bgB, bgA := background(fx, fy)
	fgR, fgG, fgB, fgA := 255.0, 255.0, 255.0, monogramCoverage(fx, fy)
	// composite white monogram over background
	a := fgA + bgA*(1-fgA)
	if a == 0 {
		return 0, 0, 0, 0
	}
	r := (fgR*fgA + bgR*bgA*(1-fgA)) / a
	g := (fgG*fgA + bgG*bgA*(1-fgA)) / a
	b := (fgB*fgA + bgB*bgA*(1-fgA)) / a
	return r, g, b, a * 255
}

// background returns the rounded-square gradient with soft corners.
func background(fx, fy float64) (float64, float64, float64, float64) {
	// vertical gradient, DeepSeek blue family
	topR, topG, topB := 0x5B, 0x7F, 0xFF // #5B7FFF
	botR, botG, botB := 0x2E, 0x4A, 0xDE // #2E4ADE
	t := clamp(fy, 0, 1)
	r := lerp(float64(topR), float64(botR), t)
	g := lerp(float64(topG), float64(botG), t)
	b := lerp(float64(topB), float64(botB), t)

	cr := 0.22 // corner radius as fraction of size
	a := roundedRectCoverage(fx, fy, cr)
	return r, g, b, a
}

// roundedRectCoverage returns 0..1 coverage of the unit rounded square.
func roundedRectCoverage(fx, fy, cr float64) float64 {
	half := 0.5
	// distance from center clamped into the "straight" region
	dx := math.Abs(fx-0.5) - (half - cr)
	dy := math.Abs(fy-0.5) - (half - cr)
	dx = math.Max(dx, 0)
	dy = math.Max(dy, 0)
	d := math.Sqrt(dx*dx+dy*dy) - cr
	// soft edge of 1.5px in normalized units (approximate, scaled by caller's ss)
	return clamp(0.5-d/0.012, 0, 1)
}

// monogramCoverage returns 0..1 coverage of the white "D" shape.
func monogramCoverage(fx, fy float64) float64 {
	// coordinates in unit square, but glyph defined in a 256 reference box
	x := fx * 256
	y := fy * 256

	// stem
	stem := roundedBox(x, y, 70, 60, 100, 196, 12)

	// bowl: annulus around (112,128), radii 38..74, right half only
	dx := x - 112
	dy := y - 128
	d := math.Sqrt(dx*dx + dy*dy)
	bowl := 0.0
	if x >= 100 {
		outer := smoothBand(d, 74, 2.5)
		inner := smoothBand(d, 38, 2.5)
		bowl = outer - inner
	}

	c := clamp(stem+bowl, 0, 1)
	return c
}

// roundedBox returns 0..1 coverage of an axis-aligned rounded rectangle.
func roundedBox(x, y, x0, y0, x1, y1, rad float64) float64 {
	cx := clamp(x, x0+rad, x1-rad)
	cy := clamp(y, y0+rad, y1-rad)
	// inside the straight region?
	if x >= x0+rad && x <= x1-rad && y >= y0 && y <= y1 {
		return 1
	}
	if y >= y0+rad && y <= y1-rad && x >= x0 && x <= x1 {
		return 1
	}
	dx := x - cx
	dy := y - cy
	d := math.Sqrt(dx*dx + dy*dy)
	return clamp(rad-d, 0, 1)
}

func smoothBand(d, center, width float64) float64 {
	// 1 inside (d < center-width), 0 outside (d > center+width)
	return clamp((center + width - d) / (2 * width), 0, 1)
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
