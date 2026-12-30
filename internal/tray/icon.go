package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// TrayIconICO generates a crisp 32x32 32-bit BGRA Windows .ico with bidirectional arrows.
func TrayIconICO() []byte {
	const size = 32
	img := renderIcon(size)

	// BITMAPINFOHEADER (40 bytes) + XOR bitmap (32*32*4) + AND mask (32*4)
	const headerSize = 40
	xorSize := size * size * 4
	andRowBytes := ((size + 31) / 32) * 4
	andSize := andRowBytes * size
	dibSize := headerSize + xorSize + andSize

	var buf bytes.Buffer
	// ICONDIR (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // type: icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // count: 1

	// ICONDIRENTRY (16 bytes)
	buf.WriteByte(byte(size))                                 // width
	buf.WriteByte(byte(size))                                 // height
	buf.WriteByte(0)                                          // color count
	buf.WriteByte(0)                                          // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))    // planes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))   // bit count
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dibSize))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(6+16)) // image offset

	// BITMAPINFOHEADER (40 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(headerSize))
	_ = binary.Write(&buf, binary.LittleEndian, int32(size))
	_ = binary.Write(&buf, binary.LittleEndian, int32(size*2)) // height doubled for XOR+AND
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))    // planes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))   // bit count
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))    // BI_RGB
	_ = binary.Write(&buf, binary.LittleEndian, uint32(xorSize+andSize))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))

	// XOR pixels (bottom-up, BGRA)
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			c := img.NRGBAAt(x, y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}

	// AND mask (1 bit per pixel, bottom-up; 1 where fully transparent)
	for y := size - 1; y >= 0; y-- {
		row := make([]byte, andRowBytes)
		for x := 0; x < size; x++ {
			if img.NRGBAAt(x, y).A == 0 {
				row[x/8] |= 0x80 >> uint(x%8)
			}
		}
		buf.Write(row)
	}

	return buf.Bytes()
}

// AppIconPNG generates a 192x192 PNG icon for the iOS Web App Manifest / Home Screen.
func AppIconPNG() []byte {
	img := renderIcon(192)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func renderIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fs := float64(size)
	corner := fs * 0.24

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5

			// Rounded square SDF for smooth antialiased edges.
			d := roundedRectSDF(px-fs/2, py-fs/2, fs*0.46, fs*0.46, corner)
			alpha := clamp01(0.5 - d)
			if alpha <= 0 {
				continue
			}

			// Gradient background: sky cyan (#0ea5e9) -> royal blue (#2563eb).
			t := clamp01((px + py) / (2 * fs))
			r := lerp(14, 37, t)
			g := lerp(165, 99, t)
			b := lerp(233, 235, t)

			// Draw crisp white bidirectional horizontal arrows.
			nx := px / fs
			ny := py / fs
			arrowA := arrowMask(nx, ny, true)
			if arrowMask(nx, ny, false) > arrowA {
				arrowA = arrowMask(nx, ny, false)
			}
			if arrowA > 0 {
				r = lerp(r, 255, arrowA)
				g = lerp(g, 255, arrowA)
				b = lerp(b, 255, arrowA)
			}

			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(r)),
				G: uint8(math.Round(g)),
				B: uint8(math.Round(b)),
				A: uint8(math.Round(alpha * 255)),
			})
		}
	}
	return img
}

func arrowMask(nx, ny float64, right bool) float64 {
	// Upper arrow points right; lower arrow points left.
	yCenter := 0.37
	if !right {
		yCenter = 0.63
		nx = 1.0 - nx
	}
	// Shaft: x in [0.23, 0.72], |y - yCenter| <= 0.055
	inShaft := nx >= 0.23 && nx <= 0.70 && math.Abs(ny-yCenter) <= 0.055
	if inShaft {
		return 1.0
	}
	// Arrowhead triangle: tip at (0.79, yCenter), base at x=0.61, half-height=0.145
	if nx >= 0.59 && nx <= 0.79 {
		progress := (0.79 - nx) / (0.79 - 0.59)
		halfH := progress * 0.145
		if math.Abs(ny-yCenter) <= halfH {
			return 1.0
		}
	}
	return 0.0
}

func roundedRectSDF(x, y, hx, hy, r float64) float64 {
	qx := math.Abs(x) - hx + r
	qy := math.Abs(y) - hy + r
	outX := math.Max(qx, 0)
	outY := math.Max(qy, 0)
	outside := math.Hypot(outX, outY)
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
