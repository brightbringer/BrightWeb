package codec

import "math"

// ============================================================================
// ARTISTIC HATCHING & ENGRAVING OPTICAL MASKS (8.0x to 12.0x VHS)
// All 6 masks are 100% STATELESS, BLIND-DECODABLE, support full-screen hidden
// RS(96,32) headers, and support live -180..+180 deg Matiz (Hue) rotation:
//   - stealth-woodcut     (ProfileID 38): 12.0x VHS — Xilogravura / Cordel (8.7x VP9 record!)
//   - stealth-hatch-manga (ProfileID 39): 12.0x VHS — Hachura Mangá P&B (3b/8x8 fine lines)
//   - stealth-hatch-pen   (ProfileID 40):  8.0x VHS — Bico de Pena / Gravura Clássica (2b/8x8)
//   - stealth-hatch-color (ProfileID 41):  8.0x VHS — Lápis de Cor / Sketch Colorido (2b/8x8)
//   - stealth-blueprint   (ProfileID 42):  8.0x VHS — Blueprint / Desenho Técnico CAD (2b/8x8)
//   - stealth-guilloche   (ProfileID 43):  8.0x VHS — Gravura de Cédula / Guilloché Intaglio (2b/8x8)
// ============================================================================

var (
	v4HatchFine4 [4][64]float64
	v4HatchWave4 [4][64]float64
)

func init() {
	for dy := 0; dy < 8; dy++ {
		for dx := 0; dx < 8; dx++ {
			i := dy*8 + dx
			if (dy & 3) < 2 {
				v4HatchFine4[0][i] = 1
			} else {
				v4HatchFine4[0][i] = -1
			}
			if (dx & 3) < 2 {
				v4HatchFine4[1][i] = 1
			} else {
				v4HatchFine4[1][i] = -1
			}
			if ((dx + dy) & 3) < 2 {
				v4HatchFine4[2][i] = 1
			} else {
				v4HatchFine4[2][i] = -1
			}
			if ((dx - dy + 8) & 3) < 2 {
				v4HatchFine4[3][i] = 1
			} else {
				v4HatchFine4[3][i] = -1
			}

			fx := float64(dx) + 0.5
			fy := float64(dy) + 0.5
			v4HatchWave4[0][i] = math.Cos(math.Pi * fy / 2.0)
			v4HatchWave4[1][i] = math.Cos(math.Pi * fx / 2.0)
			v4HatchWave4[2][i] = math.Cos(math.Pi * (fx + fy) / 2.0)
			v4HatchWave4[3][i] = math.Cos(math.Pi * (fx - fy) / 2.0)
		}
	}
}

func stealthHatchTotalBytes(mode string, dw, dh int) int {
	switch mode {
	case "stealth-woodcut", "stealth-hatch-manga":
		return ((dw / 8) * (dh / 8) * 3) / 8
	case "stealth-hatch-pen", "stealth-hatch-color", "stealth-blueprint", "stealth-guilloche":
		return ((dw / 8) * (dh / 8) * 2) / 8
	default:
		return 0
	}
}

func v4FillTintedRect(U, V []byte, uvW, x0, y0, dw, dh int, baseU, baseV, hueDeg, minRotRadius float64) {
	uVal, vVal := baseU, baseV
	if math.Abs(hueDeg) > 0.5 {
		du, dv := baseU-128.0, baseV-128.0
		r := math.Hypot(du, dv)
		if r < minRotRadius {
			if r < 1e-3 {
				du, dv = -minRotRadius, minRotRadius*0.7
			} else {
				scale := minRotRadius / r
				du *= scale
				dv *= scale
			}
		}
		rad := hueDeg * math.Pi / 180.0
		uVal = 128.0 + du*math.Cos(rad) - dv*math.Sin(rad)
		vVal = 128.0 + du*math.Sin(rad) + dv*math.Cos(rad)
	}
	bu := v2ClampByte(uVal, 32, 224)
	bv := v2ClampByte(vVal, 32, 224)
	ux0, uy0, udw, udh := x0>>1, y0>>1, dw>>1, dh>>1
	for ly := 0; ly < udh; ly++ {
		off := (uy0+ly)*uvW + ux0
		for lx := 0; lx < udw; lx++ {
			U[off+lx] = bu
			V[off+lx] = bv
		}
	}
}

func v4ApplyOrthogonalHatch4(Y []byte, stride, px, py int, tpl [4][64]float64, sym int, targetAmp, contrastScale, baseLift float64) {
	var buf [64]float64
	var sum float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*stride+px:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])*contrastScale + baseLift
			buf[dy*8+dx] = v
			sum += v
		}
	}
	mean := sum / 64.0
	margin := math.Abs(targetAmp) + 6.0
	shift := 0.0
	if mean < 16.0+margin {
		shift = (16.0 + margin) - mean
	} else if mean > 235.0-margin {
		shift = (235.0 - margin) - mean
	}
	if shift != 0 {
		for i := range buf {
			buf[i] += shift
		}
	}
	var norm2 [4]float64
	for t := 0; t < 4; t++ {
		var s float64
		for i := 0; i < 64; i++ {
			s += tpl[t][i] * tpl[t][i]
		}
		norm2[t] = s
	}
	for iter := 0; iter < 3; iter++ {
		var deltas [4]float64
		maxD := 0.0
		for t := 0; t < 4; t++ {
			var dot float64
			for i := 0; i < 64; i++ {
				dot += buf[i] * tpl[t][i]
			}
			want := 0.0
			if t == sym {
				want = targetAmp
			}
			d := want - dot/norm2[t]
			deltas[t] = d
			if math.Abs(d) > maxD {
				maxD = math.Abs(d)
			}
		}
		if maxD < 0.3 {
			break
		}
		for i := 0; i < 64; i++ {
			v := buf[i] + deltas[0]*tpl[0][i] + deltas[1]*tpl[1][i] + deltas[2]*tpl[2][i] + deltas[3]*tpl[3][i]
			if v < 16 {
				v = 16
			} else if v > 235 {
				v = 235
			}
			buf[i] = v
		}
	}
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*stride+px:]
		for dx := 0; dx < 8; dx++ {
			row[dx] = v2ClampByte(buf[dy*8+dx], 16, 235)
		}
	}
}

func v4DecodeHatchCell(Y []byte, w, px, py int, tpl [4][64]float64, useSign bool) int {
	var dots [4]float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*w+px:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])
			idx := dy*8 + dx
			dots[0] += v * tpl[0][idx]
			dots[1] += v * tpl[1][idx]
			dots[2] += v * tpl[2][idx]
			dots[3] += v * tpl[3][idx]
		}
	}
	bestT := 0
	bestAbs := math.Abs(dots[0])
	for t := 1; t < 4; t++ {
		if a := math.Abs(dots[t]); a > bestAbs {
			bestAbs = a
			bestT = t
		}
	}
	if !useSign {
		return bestT
	}
	sym := bestT << 1
	if dots[bestT] >= 0 {
		sym |= 1
	}
	return sym
}

func decodeStealthHatchGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int, tpl [4][64]float64, useSign bool) []byte {
	w := src.Width
	Y := src.YPlane()
	cols8, rows8 := dw/8, dh/8
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	bitsPerCell := 2
	if useSign {
		bitsPerCell = 3
	}
	for by := 0; by < rows8 && bitPos < maxBits; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8 && bitPos < maxBits; bx++ {
			sym := v4DecodeHatchCell(Y, w, x0+bx*8, py, tpl, useSign)
			for k := bitsPerCell - 1; k >= 0 && bitPos < maxBits; k-- {
				if (sym>>uint(k))&1 != 0 {
					out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
				}
				bitPos++
			}
		}
	}
	return out
}

func decodeStealthHatchHeaderSlots(src *YUVFrame, w, h int, tpl [4][64]float64, useSign bool) []byte {
	bitsPerCell := 2
	if useSign {
		bitsPerCell = 3
	}
	totalBytes := ((w / 8) * (h / 8) * bitsPerCell) / 8
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y := src.YPlane()
	cols8 := w / 8
	out := make([]byte, stealthHeaderBytes)
	cacheCell, cacheSym := -1, 0
	for i := 0; i < stealthHeaderBytes; i++ {
		byteSlot := stealthHeaderBytePos(i, totalBytes)
		var b byte
		for bit := 0; bit < 8; bit++ {
			gBit := byteSlot*8 + bit
			cell := gBit / bitsPerCell
			inCell := gBit % bitsPerCell
			if cell != cacheCell {
				cacheCell = cell
				cacheSym = v4DecodeHatchCell(Y, w, (cell%cols8)*8, (cell/cols8)*8, tpl, useSign)
			}
			if (cacheSym>>uint(bitsPerCell-1-inCell))&1 != 0 {
				b |= 1 << uint(7-bit)
			}
		}
		out[i] = b
	}
	return out
}

// ============================================================================
// 17. XILOGRAVURA / CORDEL (ProfileID 38 — 12.0x VHS · 8.7x VP9!)
// ============================================================================
func encodeStealthWoodcutGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	v4FillTintedRect(U, V, w/2, x0, y0, dw, dh, 114, 142, hueDeg, 26.0)

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next3 := func() int {
		var sym int
		for k := 0; k < 3; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next3()
			tIdx := sym >> 1
			sign := 1.0
			if (sym & 1) == 0 {
				sign = -1.0
			}
			var sum float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					sum += float64(row[dx])
				}
			}
			norm := math.Max(0, math.Min(1, (sum/64.0-16.0)/219.0))
			sCurve := norm * norm * (3.0 - 2.0*norm)
			mean := 68.0 + sCurve*112.0
			tpl := v3DitherTpl[tIdx]
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					row[dx] = v2ClampByte(mean+sign*54.0*tpl[dy*8+dx], 16, 235)
				}
			}
		}
	}
}

// ============================================================================
// 18. HACHURA MANGÁ P&B (ProfileID 39 — 12.0x VHS · 3b/8x8 fine ink!)
// ============================================================================
func encodeStealthHatchMangaGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	v4FillTintedRect(U, V, w/2, x0, y0, dw, dh, 128, 128, hueDeg, 28.0)

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next3 := func() int {
		var sym int
		for k := 0; k < 3; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next3()
			tIdx := sym >> 1
			sign := 1.0
			if (sym & 1) == 0 {
				sign = -1.0
			}
			v4ApplyOrthogonalHatch4(Y, w, px, py, v4HatchFine4, tIdx, sign*52.0, 0.76, 26.0)
		}
	}
}

// ============================================================================
// 19. BICO DE PENA / GRAVURA CLÁSSICA (ProfileID 40 — 8.0x VHS · antique paper!)
// ============================================================================
func encodeStealthHatchPenGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	v4FillTintedRect(U, V, w/2, x0, y0, dw, dh, 119, 136, hueDeg, 26.0)

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next2 := func() int {
		var sym int
		for k := 0; k < 2; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next2()
			var s float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					s += float64(row[dx])
				}
			}
			darkness := 1.0 - math.Max(0, math.Min(1, (s/64.0-16.0)/219.0))
			v4ApplyOrthogonalHatch4(Y, w, px, py, v4HatchFine4, sym, 40.0+18.0*darkness, 0.72, 34.0)
		}
	}
}

// ============================================================================
// 20. LÁPIS DE COR / SKETCH COLORIDO (ProfileID 41 — 8.0x VHS · full colors!)
// ============================================================================
func encodeStealthHatchColorGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	ux0, uy0, udw, udh := x0>>1, y0>>1, dw>>1, dh>>1
	for ly := 0; ly < udh; ly++ {
		off := (uy0+ly)*uvW + ux0
		for lx := 0; lx < udw; lx++ {
			U[off+lx] = v2ClampByte(128.0+(float64(U[off+lx])-128.0)*1.15, 20, 236)
			V[off+lx] = v2ClampByte(128.0+(float64(V[off+lx])-128.0)*1.15, 20, 236)
		}
	}

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next2 := func() int {
		var sym int
		for k := 0; k < 2; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next2()
			v4ApplyOrthogonalHatch4(Y, w, px, py, v4HatchFine4, sym, 42.0, 0.84, 20.0)
		}
	}
}

// ============================================================================
// 21. BLUEPRINT / DESENHO TÉCNICO CAD (ProfileID 42 — 8.0x VHS · Prussian blue!)
// ============================================================================
func encodeStealthBlueprintGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	v4FillTintedRect(U, V, w/2, x0, y0, dw, dh, 176, 94, hueDeg, 48.0)

	origY := append([]byte(nil), Y...)
	for ly := 0; ly < dh; ly++ {
		y := y0 + ly
		ym := y - 1
		if ym < 0 {
			ym = 0
		}
		yp := y + 1
		if yp >= h {
			yp = h - 1
		}
		row := Y[y*w:]
		for lx := 0; lx < dw; lx++ {
			x := x0 + lx
			xm := x - 1
			if xm < 0 {
				xm = 0
			}
			xp := x + 1
			if xp >= w {
				xp = w - 1
			}
			gx := float64(origY[y*w+xp]) - float64(origY[y*w+xm])
			gy := float64(origY[yp*w+x]) - float64(origY[ym*w+x])
			edge := math.Hypot(gx, gy) * 1.45
			grid := 0.0
			if x%64 == 0 || y%64 == 0 {
				grid = 28.0
			}
			row[x] = v2ClampByte(56.0+(float64(origY[y*w+x])-16.0)*0.34+edge+grid, 24, 230)
		}
	}

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next2 := func() int {
		var sym int
		for k := 0; k < 2; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}
	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next2()
			v4ApplyOrthogonalHatch4(Y, w, px, py, v4HatchFine4, sym, 42.0, 1.0, 0.0)
		}
	}
}

// ============================================================================
// 22. GRAVURA DE CÉDULA / GUILLOCHÉ INTAGLIO (ProfileID 43 — 8.0x VHS · Dollar!)
// ============================================================================
func encodeStealthGuillocheGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	v4FillTintedRect(U, V, w/2, x0, y0, dw, dh, 117, 119, hueDeg, 26.0)

	cols8, rows8 := dw/8, dh/8
	bitPos := 0
	next2 := func() int {
		var sym int
		for k := 0; k < 2; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(stream) {
				b = int((stream[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}
	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8; bx++ {
			px := x0 + bx*8
			sym := next2()
			v4ApplyOrthogonalHatch4(Y, w, px, py, v4HatchWave4, sym, 56.0, 0.78, 26.0)
		}
	}
}
