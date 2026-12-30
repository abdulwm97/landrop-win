package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// TrayIconICO generates a multi-size 32-bit BGRA Windows .ico containing crisp 16x16 and 32x32 icons.
func TrayIconICO() []byte {
	sizes := []int{16, 32}
	dibs := make([][]byte, len(sizes))
	for i, sz := range sizes {
		dibs[i] = buildIconDIB(renderIcon(sz), sz)
	}

	var buf bytes.Buffer
	// ICONDIR (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))          // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))          // type: icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes))) // count

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		dibLen := uint32(len(dibs[i]))
		buf.WriteByte(byte(sz))                               // width
		buf.WriteByte(byte(sz))                               // height
		buf.WriteByte(0)                                      // color count
		buf.WriteByte(0)                                      // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))  // planes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32)) // bit count
		_ = binary.Write(&buf, binary.LittleEndian, dibLen)
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += dibLen
	}
	for _, dib := range dibs {
		buf.Write(dib)
	}
	return buf.Bytes()
}

func buildIconDIB(img *image.NRGBA, size int) []byte {
	const headerSize = 40
	xorSize := size * size * 4
	andRowBytes := ((size + 31) / 32) * 4
	andSize := andRowBytes * size

	var buf bytes.Buffer
	// BITMAPINFOHEADER (40 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(headerSize))
	_ = binary.Write(&buf, binary.LittleEndian, int32(size))
	_ = binary.Write(&buf, binary.LittleEndian, int32(size*2)) // height doubled for XOR+AND
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))     // planes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))    // bit count
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))     // BI_RGB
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
	return RenderIconPNG(192)
}

// RenderIconPNG renders the LanDrop icon at the requested square pixel size as PNG bytes.
func RenderIconPNG(size int) []byte {
	img := renderIcon(size)
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func renderIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fs := float64(size)
	corner := fs * 0.25
	half := fs * 0.47
	rimWidth := math.Max(1.0, fs*0.045)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5

			// Rounded squircle SDF for crisp antialiased edges.
			d := roundedRectSDF(px-fs/2, py-fs/2, half, half, corner)
			alpha := clamp01(0.5 - d)
			if alpha <= 0 {
				continue
			}

			// Vibrant diagonal gradient: electric cyan (#06b6d4) -> deep indigo (#4f46e5).
			t := clamp01((px*0.55 + py*0.45) / fs)
			r := lerp(6, 79, t)
			g := lerp(182, 70, t)
			b := lerp(212, 229, t)

			// Subtle top-left gloss glow for depth at larger sizes.
			distTL := math.Hypot(px/fs-0.25, py/fs-0.2)
			glow := clamp01(1.0-distTL*1.6) * 0.18
			r = lerp(r, 255, glow)
			g = lerp(g, 255, glow)
			b = lerp(b, 255, glow)

			// Crisp luminous rim highlight so the icon pops on both dark and light Windows themes.
			if d > -rimWidth && d <= 0.5 {
				rim := clamp01(1.0-math.Abs(d+rimWidth*0.5)/(rimWidth*0.7)) * 0.42
				r = lerp(r, 165, rim)
				g = lerp(g, 243, rim)
				b = lerp(b, 252, rim)
			}

			nx := px / fs
			ny := py / fs

			// Supersampled 2x2 antialiasing for bold bidirectional arrows.
			upperA, lowerA := 0.0, 0.0
			step := 0.25 / fs
			for sy := -1; sy <= 1; sy += 2 {
				for sx := -1; sx <= 1; sx += 2 {
					ux := nx + float64(sx)*step
					uy := ny + float64(sy)*step
					upperA += arrowMask(ux, uy, true)
					lowerA += arrowMask(ux, uy, false)
				}
			}
			upperA /= 4.0
			lowerA /= 4.0

			// Upper right-pointing arrow in pure white (#ffffff).
			if upperA > 0 {
				r = lerp(r, 255, upperA)
				g = lerp(g, 255, upperA)
				b = lerp(b, 255, upperA)
			}
			// Lower left-pointing arrow in bright ice-cyan (#a5f3fc).
			if lowerA > 0 {
				r = lerp(r, 165, lowerA)
				g = lerp(g, 243, lowerA)
				b = lerp(b, 252, lowerA)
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
	// Upper arrow points right; lower arrow points left. Bold strokes stay razor-sharp at 16x16.
	yCenter := 0.34
	if !right {
		yCenter = 0.66
		nx = 1.0 - nx
	}
	// Shaft
	if nx >= 0.17 && nx <= 0.69 && math.Abs(ny-yCenter) <= 0.072 {
		return 1.0
	}
	// Arrowhead triangle
	if nx >= 0.56 && nx <= 0.84 {
		progress := (0.84 - nx) / (0.84 - 0.56)
		halfH := progress * 0.195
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
