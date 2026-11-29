package codec

import "math"

// ============================================================================
// HIGH-DENSITY STYLED OPTICAL MASKS V3 (4.0x to 12.0x capacity vs stealth-vhs)
// All 7 masks are 100% STATELESS, BLIND-DECODABLE, support full-screen hidden
// RS(96,32) headers, and support live -180..+180 deg Matiz (Hue) rotation:
//   - stealth-dither   (ProfileID 31): 12.0x VHS — Obra Dinn / Woodcut 1-bit engraving (3b/8x8)
//   - stealth-cctv     (ProfileID 32): 10.0x VHS — Security CCTV / Night Vision (Walsh 2D Y + 2b chroma)
//   - stealth-halftone (ProfileID 33):  8.0x VHS — Ben-Day Comic Book / Pop-Art halftone dots (2b/8x8)
//   - stealth-thermal  (ProfileID 34):  8.0x VHS — Scientific FLIR Ironbow thermal camera (4b Y + 4b UV)
//   - stealth-anaglyph (ProfileID 35):  8.0x VHS — Cyberpunk 3D Anaglyph chromatic aberration (4b Y + 4b UV)
//   - stealth-glass    (ProfileID 36):  6.0x VHS — Fluted Frosted Glass / Water pure DCT(1,0) (4b Y + 2b UV)
//   - stealth-snow     (ProfileID 37):  4.0x VHS — Falling Snow / Embers / Dust PPM (16-pos/16x16, stealth!)
// ============================================================================

var (
	v3DitherTpl   [4][64]float64
	v3Cos8        [8]float64
	v3Cos8Norm    float64
	v3DotKernel   [4][4]float64
	v3DotMean     float64
)

func init() {
	for dy := 0; dy < 8; dy++ {
		for dx := 0; dx < 8; dx++ {
			i := dy*8 + dx
			if dy < 4 {
				v3DitherTpl[0][i] = 1
			} else {
				v3DitherTpl[0][i] = -1
			}
			if dx < 4 {
				v3DitherTpl[1][i] = 1
			} else {
				v3DitherTpl[1][i] = -1
			}
			if (dx < 4) == (dy < 4) {
				v3DitherTpl[2][i] = 1
			} else {
				v3DitherTpl[2][i] = -1
			}
			if dx+dy < 7 || (dx+dy == 7 && dx < 4) {
				v3DitherTpl[3][i] = 1
			} else {
				v3DitherTpl[3][i] = -1
			}
		}
	}
	var s2 float64
	for i := 0; i < 8; i++ {
		c := math.Cos(math.Pi * (float64(i) + 0.5) / 8.0)
		v3Cos8[i] = c
		s2 += c * c
	}
	v3Cos8Norm = s2 * 8.0

	var ds float64
	for dy := 0; dy < 4; dy++ {
		for dx := 0; dx < 4; dx++ {
			r := math.Hypot(float64(dx)-1.5, float64(dy)-1.5)
			m := math.Exp(-r * r / 2.2)
			v3DotKernel[dy][dx] = m
			ds += m
		}
	}
	v3DotMean = ds / 16.0
}

func stealthV3TotalBytes(mode string, dw, dh int) int {
	switch mode {
	case "stealth-dither":
		return ((dw / 8) * (dh / 8) * 3) / 8
	case "stealth-cctv":
		return ((dw / 16) * (dh / 16) * 10) / 8
	case "stealth-halftone":
		return ((dw / 8) * (dh / 8) * 2) / 8
	case "stealth-thermal", "stealth-anaglyph":
		return ((dw / 16) * (dh / 16) * 8) / 8
	case "stealth-glass":
		return ((dw / 16) * (dh / 16) * 6) / 8
	case "stealth-snow":
		return ((dw / 16) * (dh / 16) * 4) / 8
	default:
		return 0
	}
}

func v3ProdWalsh2DY(Y []byte, stride, x0, y0 int, targetH, targetV float64, texFn func(dx, dy int) float64) {
	var buf [64]float64
	var sum float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(y0+dy)*stride+x0:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])
			if texFn != nil {
				v += texFn(dx, dy)
			}
			buf[dy*8+dx] = v
			sum += v
		}
	}
	mean := sum / 64.0
	margin := math.Abs(targetH) + math.Abs(targetV) + 4.0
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
	for iter := 0; iter < 3; iter++ {
		var pH, pV float64
		for dy := 0; dy < 8; dy++ {
			sv := 1.0
			if dy >= 4 {
				sv = -1.0
			}
			for dx := 0; dx < 8; dx++ {
				sh := 1.0
				if dx >= 4 {
					sh = -1.0
				}
				v := buf[dy*8+dx]
				pH += v * sh
				pV += v * sv
			}
		}
		dH := targetH - pH/64.0
		dV := targetV - pV/64.0
		if math.Abs(dH) < 0.3 && math.Abs(dV) < 0.3 {
			break
		}
		for dy := 0; dy < 8; dy++ {
			sv := 1.0
			if dy >= 4 {
				sv = -1.0
			}
			for dx := 0; dx < 8; dx++ {
				sh := 1.0
				if dx >= 4 {
					sh = -1.0
				}
				v := buf[dy*8+dx] + dH*sh + dV*sv
				if v < 16 {
					v = 16
				} else if v > 235 {
					v = 235
				}
				buf[dy*8+dx] = v
			}
		}
	}
	for dy := 0; dy < 8; dy++ {
		row := Y[(y0+dy)*stride+x0:]
		for dx := 0; dx < 8; dx++ {
			row[dx] = v2ClampByte(buf[dy*8+dx], 16, 235)
		}
	}
}

func v3ProdSmoothCosine(plane []byte, stride, x0, y0 int, targetAmp, lo, hi float64) {
	var buf [64]float64
	var sum float64
	for dy := 0; dy < 8; dy++ {
		row := plane[(y0+dy)*stride+x0:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])
			buf[dy*8+dx] = v
			sum += v
		}
	}
	mean := sum / 64.0
	margin := math.Abs(targetAmp) + 4.0
	shift := 0.0
	if mean < lo+margin {
		shift = (lo + margin) - mean
	} else if mean > hi-margin {
		shift = (hi - margin) - mean
	}
	if shift != 0 {
		for i := range buf {
			buf[i] += shift
		}
	}
	for iter := 0; iter < 3; iter++ {
		var dot float64
		for dy := 0; dy < 8; dy++ {
			for dx := 0; dx < 8; dx++ {
				dot += buf[dy*8+dx] * v3Cos8[dx]
			}
		}
		delta := targetAmp - dot/v3Cos8Norm
		if math.Abs(delta) < 0.25 {
			break
		}
		for dy := 0; dy < 8; dy++ {
			for dx := 0; dx < 8; dx++ {
				v := buf[dy*8+dx] + delta*v3Cos8[dx]
				if v < lo {
					v = lo
				} else if v > hi {
					v = hi
				}
				buf[dy*8+dx] = v
			}
		}
	}
	for dy := 0; dy < 8; dy++ {
		row := plane[(y0+dy)*stride+x0:]
		for dx := 0; dx < 8; dx++ {
			row[dx] = v2ClampByte(buf[dy*8+dx], lo, hi)
		}
	}
}

// ============================================================================
// 10. DITHER OBRA DINN (ProfileID 31 — 12.0x VHS: 3b/8x8 engraving + Hue tint!)
// ============================================================================
func encodeStealthDitherGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2

	// Default warm antique parchment (120, 135); rotating Matiz creates Game Boy green, amber CRT, cyber cyan, etc.!
	var tintU, tintV byte = 120, 135
	if math.Abs(hueDeg) > 0.5 {
		rad := hueDeg * math.Pi / 180.0
		tintU = v2ClampByte(128.0-26.0*math.Cos(rad)-22.0*math.Sin(rad), 48, 208)
		tintV = v2ClampByte(128.0-26.0*math.Sin(rad)+22.0*math.Cos(rad), 48, 208)
	}
	ux0, uy0, udw, udh := x0>>1, y0>>1, dw>>1, dh>>1
	for ly := 0; ly < udh; ly++ {
		off := (uy0+ly)*uvW + ux0
		for lx := 0; lx < udw; lx++ {
			U[off+lx] = tintU
			V[off+lx] = tintV
		}
	}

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

	const amp = 56.0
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
			mean := 74.0 + ((sum/64.0)-16.0)*102.0/219.0
			if mean < 74 {
				mean = 74
			} else if mean > 176 {
				mean = 176
			}
			tpl := v3DitherTpl[tIdx]
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					bayer := 5.0
					if ((dx + dy) & 1) == 1 {
						bayer = -5.0
					}
					row[dx] = v2ClampByte(mean+sign*amp*tpl[dy*8+dx]+bayer, 16, 235)
				}
			}
		}
	}
}

func decodeStealthDitherCell(Y []byte, w, px, py int) int {
	var dots [4]float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*w+px:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])
			idx := dy*8 + dx
			dots[0] += v * v3DitherTpl[0][idx]
			dots[1] += v * v3DitherTpl[1][idx]
			dots[2] += v * v3DitherTpl[2][idx]
			dots[3] += v * v3DitherTpl[3][idx]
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
	sym := bestT << 1
	if dots[bestT] >= 0 {
		sym |= 1
	}
	return sym
}

func decodeStealthDitherGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y := src.YPlane()
	cols8, rows8 := dw/8, dh/8
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for by := 0; by < rows8 && bitPos < maxBits; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8 && bitPos < maxBits; bx++ {
			sym := decodeStealthDitherCell(Y, w, x0+bx*8, py)
			for k := 2; k >= 0 && bitPos < maxBits; k-- {
				if (sym>>uint(k))&1 != 0 {
					out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
				}
				bitPos++
			}
		}
	}
	return out
}

func decodeStealthDitherHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-dither", w, h)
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
			cell := gBit / 3
			inCell := gBit % 3
			if cell != cacheCell {
				cacheCell = cell
				cacheSym = decodeStealthDitherCell(Y, w, (cell%cols8)*8, (cell/cols8)*8)
			}
			if (cacheSym>>uint(2-inCell))&1 != 0 {
				b |= 1 << uint(7-bit)
			}
		}
		out[i] = b
	}
	return out
}

// ============================================================================
// 11. CCTV / VISÃO NOTURNA (ProfileID 32 — 10.0x VHS: 4x 8x8 Walsh 2D Y + 2b chroma)
// ============================================================================
func encodeStealthCCTVGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	// Night-vision emerald phosphor (104, 96) rotated freely by Matiz!
	rad := hueDeg * math.Pi / 180.0
	du0, dv0 := -24.0, -32.0
	baseU := 128.0 + du0*math.Cos(rad) - dv0*math.Sin(rad)
	baseV := 128.0 + du0*math.Sin(rad) + dv0*math.Cos(rad)

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(stream) {
			bitPos++
			return 0
		}
		b := (stream[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}
	barY := y0 + ((frameIdx * 36) % dh)

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
			vig := 1.0 - 0.20*(nx*nx+ny*ny)
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					cx, cy := px+sx*8, py+sy*8
					hAmp := 20.0
					if nextBit() == 0 {
						hAmp = -20.0
					}
					vAmp := 20.0
					if nextBit() == 0 {
						vAmp = -20.0
					}
					tex := func(dx, dy int) float64 {
						yy := cy + dy
						t := (vig - 1.0) * 60.0
						if dy%2 == 1 {
							t -= 7.0
						}
						if d := yy - barY; d >= 0 && d < 14 {
							t += 12.0 * math.Sin(float64(d)*math.Pi/14.0)
						}
						t += float64(int(stealthMixHash(uint64(cx+dx), uint64(yy), uint64(frameIdx)*5)%9) - 4)
						return t
					}
					v3ProdWalsh2DY(Y, w, cx, cy, hAmp, vAmp, tex)
				}
			}
			uH := 16.0
			if nextBit() == 0 {
				uH = -16.0
			}
			vH := 16.0
			if nextBit() == 0 {
				vH = -16.0
			}
			v2ApplyWalsh2DChroma(U, uvW, cx0, cy0, baseU, uH, 0)
			v2ApplyWalsh2DChroma(V, uvW, cx0, cy0, baseV, vH, 0)
		}
	}
}

func decodeStealthCCTVMacro(Y, U, V []byte, w, uvW, x0, y0, mx, my int) [10]byte {
	var bits [10]byte
	px, py := x0+mx*16, y0+my*16
	idx := 0
	for sy := 0; sy < 2; sy++ {
		for sx := 0; sx < 2; sx++ {
			cx, cy := px+sx*8, py+sy*8
			var pH, pV float64
			for dy := 0; dy < 8; dy++ {
				sv := 1.0
				if dy >= 4 {
					sv = -1.0
				}
				row := Y[(cy+dy)*w+cx:]
				for dx := 0; dx < 8; dx++ {
					sh := 1.0
					if dx >= 4 {
						sh = -1.0
					}
					v := float64(row[dx])
					pH += v * sh
					pV += v * sv
				}
			}
			if pH >= 0 {
				bits[idx] = 1
			}
			if pV >= 0 {
				bits[idx+1] = 1
			}
			idx += 2
		}
	}
	cx0, cy0 := px>>1, py>>1
	var uL, uR, vL, vR float64
	for dy := 0; dy < 8; dy++ {
		off := (cy0 + dy) * uvW
		for dx := 0; dx < 4; dx++ {
			uL += float64(U[off+cx0+dx])
			uR += float64(U[off+cx0+4+dx])
			vL += float64(V[off+cx0+dx])
			vR += float64(V[off+cx0+4+dx])
		}
	}
	if uL >= uR {
		bits[8] = 1
	}
	if vL >= vR {
		bits[9] = 1
	}
	return bits
}

func decodeStealthCCTVGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for my := 0; my < rows16 && bitPos < maxBits; my++ {
		for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
			bits := decodeStealthCCTVMacro(Y, U, V, w, uvW, x0, y0, mx, my)
			for i := 0; i < 10 && bitPos < maxBits; i++ {
				if bits[i] != 0 {
					out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
				}
				bitPos++
			}
		}
	}
	return out
}

func decodeStealthCCTVHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-cctv", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW, cols16 := w/2, w/16
	out := make([]byte, stealthHeaderBytes)
	cacheCell := -1
	var cacheBits [10]byte
	for i := 0; i < stealthHeaderBytes; i++ {
		byteSlot := stealthHeaderBytePos(i, totalBytes)
		var b byte
		for bit := 0; bit < 8; bit++ {
			gBit := byteSlot*8 + bit
			cell := gBit / 10
			inCell := gBit % 10
			if cell != cacheCell {
				cacheCell = cell
				cacheBits = decodeStealthCCTVMacro(Y, U, V, w, uvW, 0, 0, cell%cols16, cell/cols16)
			}
			if cacheBits[inCell] != 0 {
				b |= 1 << uint(7-bit)
			}
		}
		out[i] = b
	}
	return out
}

// ============================================================================
// 12. RETÍCULA HQ / HALFTONE POP-ART (ProfileID 33 — 8.0x VHS: 2b/8x8 Ben-Day PPM!)
// ============================================================================
func encodeStealthHalftoneGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	// Pop-Art comic vibrancy boost inside active rect
	ux0, uy0, udw, udh := x0>>1, y0>>1, dw>>1, dh>>1
	for ly := 0; ly < udh; ly++ {
		off := (uy0+ly)*uvW + ux0
		for lx := 0; lx < udw; lx++ {
			U[off+lx] = v2ClampByte(128.0+(float64(U[off+lx])-128.0)*1.18, 20, 236)
			V[off+lx] = v2ClampByte(128.0+(float64(V[off+lx])-128.0)*1.18, 20, 236)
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
			var qMean [4]float64
			var tot float64
			for q := 0; q < 4; q++ {
				qx, qy := (q&1)*4, (q>>1)*4
				var qs float64
				for dy := 0; dy < 4; dy++ {
					row := Y[(py+qy+dy)*w+px+qx:]
					for dx := 0; dx < 4; dx++ {
						qs += float64(row[dx])
					}
				}
				qMean[q] = qs / 16.0
				tot += qs
			}
			cellMean := tot / 64.0
			if cellMean < 58 {
				cellMean = 58
			} else if cellMean > 210 {
				cellMean = 210
			}
			dotStrength := 44.0 + (1.0-(cellMean-58.0)/152.0)*22.0
			liftOther := dotStrength / 3.0
			for q := 0; q < 4; q++ {
				qx, qy := (q&1)*4, (q>>1)*4
				for dy := 0; dy < 4; dy++ {
					row := Y[(py+qy+dy)*w+px+qx:]
					for dx := 0; dx < 4; dx++ {
						detail := (float64(row[dx]) - qMean[q]) * 0.45
						if q == sym {
							ink := (v3DotKernel[dy][dx] / v3DotMean) * dotStrength
							row[dx] = v2ClampByte(cellMean+detail-ink, 16, 235)
						} else {
							row[dx] = v2ClampByte(cellMean+detail+liftOther, 16, 235)
						}
					}
				}
			}
		}
	}
}

func decodeStealthHalftoneCell(Y []byte, w, px, py int) int {
	bestQ := 0
	minS := 1e18
	for q := 0; q < 4; q++ {
		qx, qy := (q&1)*4, (q>>1)*4
		var s float64
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+qy+dy)*w+px+qx:]
			for dx := 0; dx < 4; dx++ {
				s += float64(row[dx])
			}
		}
		if s < minS {
			minS = s
			bestQ = q
		}
	}
	return bestQ
}

func decodeStealthHalftoneGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y := src.YPlane()
	cols8, rows8 := dw/8, dh/8
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for by := 0; by < rows8 && bitPos < maxBits; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8 && bitPos < maxBits; bx++ {
			q := decodeStealthHalftoneCell(Y, w, x0+bx*8, py)
			if (q>>1)&1 != 0 {
				out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
			}
			bitPos++
			if bitPos < maxBits && q&1 != 0 {
				out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
			}
			bitPos++
		}
	}
	return out
}

func decodeStealthHalftoneHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-halftone", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y := src.YPlane()
	cols8 := w / 8
	out := make([]byte, stealthHeaderBytes)
	for i := 0; i < stealthHeaderBytes; i++ {
		byteSlot := stealthHeaderBytePos(i, totalBytes)
		var b byte
		for k := 0; k < 4; k++ {
			cell := byteSlot*4 + k
			q := decodeStealthHalftoneCell(Y, w, (cell%cols8)*8, (cell/cols8)*8)
			b |= byte(q) << uint(6-k*2)
		}
		out[i] = b
	}
	return out
}

// ============================================================================
// 13. CÂMERA TÉRMICA FLIR (ProfileID 34 — 8.0x VHS: Ironbow + 4b Y + 4b Walsh UV!)
// ============================================================================
func v3ProdIronbowYUV(t float64) (float64, float64, float64) {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	type rgb struct{ r, g, b float64 }
	stops := [6]rgb{
		{10, 6, 48}, {78, 12, 146}, {186, 28, 114},
		{242, 108, 22}, {254, 212, 46}, {255, 250, 228},
	}
	f := t * 5.0
	i := int(f)
	if i >= 5 {
		i = 4
	}
	u := f - float64(i)
	a, b := stops[i], stops[i+1]
	r := a.r + (b.r-a.r)*u
	g := a.g + (b.g-a.g)*u
	bl := a.b + (b.b-a.b)*u
	return 16.0 + (65.481*r+128.553*g+24.966*bl)/255.0,
		128.0 + (-37.797*r-74.203*g+112.0*bl)/255.0,
		128.0 + (112.0*r-93.786*g-18.214*bl)/255.0
}

func encodeStealthThermalGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	pulse := 0.025 * math.Sin(float64(frameIdx)*0.35)
	cosH := math.Cos(hueDeg * math.Pi / 180.0)
	sinH := math.Sin(hueDeg * math.Pi / 180.0)
	rotHue := math.Abs(hueDeg) > 0.25

	for ly := 0; ly < dh; ly++ {
		yy := y0 + ly
		row := yy * w
		uvOff := (yy >> 1) * uvW
		evenY := (yy & 1) == 0
		for lx := 0; lx < dw; lx++ {
			xx := x0 + lx
			heat := (float64(Y[row+xx]) - 16.0) / 219.0
			heat = math.Pow(math.Max(0, math.Min(1, heat+pulse)), 0.92)
			ty, tu, tv := v3ProdIronbowYUV(heat)
			Y[row+xx] = v2ClampByte(ty, 16, 235)
			if evenY && (xx&1) == 0 {
				if rotHue {
					du, dv := tu-128.0, tv-128.0
					tu = 128.0 + du*cosH - dv*sinH
					tv = 128.0 + du*sinH + dv*cosH
				}
				U[uvOff+(xx>>1)] = v2ClampByte(tu, 24, 232)
				V[uvOff+(xx>>1)] = v2ClampByte(tv, 24, 232)
			}
		}
	}

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(stream) {
			bitPos++
			return 0
		}
		b := (stream[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					bx, by := mx*2+sx, my*2+sy
					horiz := ((bx + by) & 1) == 0
					amp := 22.0
					if nextBit() == 0 {
						amp = -22.0
					}
					v2ApplyOrthogonalDipole(Y, w, px+sx*8, py+sy*8, 8, 8, 1.0, amp, 16, 235, horiz, nil)
				}
			}
			var sU, sV float64
			for dy := 0; dy < 8; dy++ {
				off := (cy0 + dy) * uvW
				for dx := 0; dx < 8; dx++ {
					sU += float64(U[off+cx0+dx])
					sV += float64(V[off+cx0+dx])
				}
			}
			const cAmp = 17.0
			uH, uV, vH, vV := cAmp, cAmp, cAmp, cAmp
			if nextBit() == 0 {
				uH = -cAmp
			}
			if nextBit() == 0 {
				uV = -cAmp
			}
			if nextBit() == 0 {
				vH = -cAmp
			}
			if nextBit() == 0 {
				vV = -cAmp
			}
			v2ApplyWalsh2DChroma(U, uvW, cx0, cy0, sU/64.0, uH, uV)
			v2ApplyWalsh2DChroma(V, uvW, cx0, cy0, sV/64.0, vH, vV)
		}
	}
}

func decodeStealthThermalMacroByte(Y, U, V []byte, w, uvW, x0, y0, mx, my int) byte {
	px, py := x0+mx*16, y0+my*16
	var out byte
	bitIdx := 0
	for sy := 0; sy < 2; sy++ {
		for sx := 0; sx < 2; sx++ {
			bx, by := mx*2+sx, my*2+sy
			horiz := ((bx + by) & 1) == 0
			cx, cy := px+sx*8, py+sy*8
			var posS, negS float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(cy+dy)*w+cx:]
				for dx := 0; dx < 8; dx++ {
					if (!horiz && dy >= 4) || (horiz && dx >= 4) {
						negS += float64(row[dx])
					} else {
						posS += float64(row[dx])
					}
				}
			}
			if posS >= negS {
				out |= 1 << uint(7-bitIdx)
			}
			bitIdx++
		}
	}
	cx0, cy0 := px>>1, py>>1
	var uH, uV, vH, vV float64
	for dy := 0; dy < 8; dy++ {
		sv := 1.0
		if dy >= 4 {
			sv = -1.0
		}
		off := (cy0 + dy) * uvW
		for dx := 0; dx < 8; dx++ {
			sh := 1.0
			if dx >= 4 {
				sh = -1.0
			}
			fu, fv := float64(U[off+cx0+dx]), float64(V[off+cx0+dx])
			uH += fu * sh
			uV += fu * sv
			vH += fv * sh
			vV += fv * sv
		}
	}
	if uH >= 0 {
		out |= 1 << 3
	}
	if uV >= 0 {
		out |= 1 << 2
	}
	if vH >= 0 {
		out |= 1 << 1
	}
	if vV >= 0 {
		out |= 1
	}
	return out
}

func decodeStealthThermalGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	idx := 0
	for my := 0; my < rows16 && idx < maxBytes; my++ {
		for mx := 0; mx < cols16 && idx < maxBytes; mx++ {
			out[idx] = decodeStealthThermalMacroByte(Y, U, V, w, uvW, x0, y0, mx, my)
			idx++
		}
	}
	return out
}

func decodeStealthThermalHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-thermal", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW, cols16 := w/2, w/16
	out := make([]byte, stealthHeaderBytes)
	for i := 0; i < stealthHeaderBytes; i++ {
		slot := stealthHeaderBytePos(i, totalBytes)
		out[i] = decodeStealthThermalMacroByte(Y, U, V, w, uvW, 0, 0, slot%cols16, slot/cols16)
	}
	return out
}

// ============================================================================
// 14. ABERRAÇÃO CROMÁTICA / GLITCH 3D (ProfileID 35 — 8.0x VHS: 16x8 2b Y + 4b Walsh UV!)
// ============================================================================
func encodeStealthAnaglyphGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	origU := append([]byte(nil), U...)
	origV := append([]byte(nil), V...)
	shiftPx := 5 + int(math.Round(2.0*math.Sin(float64(frameIdx)*0.5)))
	ux0, uy0, udw, udh := x0>>1, y0>>1, dw>>1, dh>>1
	for lcy := 0; lcy < udh; lcy++ {
		cy := uy0 + lcy
		off := cy * uvW
		bandShift := shiftPx
		if (cy+frameIdx*7)%97 < 4 {
			bandShift = shiftPx + 9
		}
		for lcx := 0; lcx < udw; lcx++ {
			cx := ux0 + lcx
			sxU := cx + bandShift
			if sxU >= uvW {
				sxU = uvW - 1
			}
			sxV := cx - bandShift
			if sxV < 0 {
				sxV = 0
			}
			xR := cx*2 + 6
			if xR >= w {
				xR = w - 1
			}
			edge := math.Abs(float64(Y[(cy*2)*w+cx*2]) - float64(Y[(cy*2)*w+xR]))
			boost := math.Min(34.0, edge*0.35)
			uVal := float64(origU[off+sxU]) + boost*0.55
			vVal := float64(origV[off+sxV]) - boost*0.45
			if (cy/4)%2 == 0 {
				vVal = float64(origV[off+sxV]) + boost*0.55
			}
			U[off+cx] = v2ClampByte(uVal, 24, 232)
			V[off+cx] = v2ClampByte(vVal, 24, 232)
		}
	}

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(stream) {
			bitPos++
			return 0
		}
		b := (stream[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}
	next2 := func() byte { return (nextBit() << 1) | nextBit() }

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			for sub := 0; sub < 2; sub++ {
				amp := v2YAmps4[v2Gray2EncLUT[next2()]]
				v2ApplyOrthogonalDipole(Y, w, px, py+sub*8, 16, 8, 1.0, amp, 16, 235, false, nil)
			}
			var sU, sV float64
			for dy := 0; dy < 8; dy++ {
				off := (cy0 + dy) * uvW
				for dx := 0; dx < 8; dx++ {
					sU += float64(U[off+cx0+dx])
					sV += float64(V[off+cx0+dx])
				}
			}
			const cAmp = 18.0
			uH, uV, vH, vV := cAmp, cAmp, cAmp, cAmp
			if nextBit() == 0 {
				uH = -cAmp
			}
			if nextBit() == 0 {
				uV = -cAmp
			}
			if nextBit() == 0 {
				vH = -cAmp
			}
			if nextBit() == 0 {
				vV = -cAmp
			}
			v2ApplyWalsh2DChroma(U, uvW, cx0, cy0, sU/64.0, uH, uV)
			v2ApplyWalsh2DChroma(V, uvW, cx0, cy0, sV/64.0, vH, vV)
		}
	}
}

// Note: stealth-anaglyph shares the exact same 1-byte/16x16 layout as stealth-crt -> zero duplicate decoder code!

// ============================================================================
// 15. VIDRO CANELADO / ÁGUA DCT (ProfileID 36 — 6.0x VHS: pure smooth DCT(1,0) flutes!)
// ============================================================================
func encodeStealthGlassGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	// Spatial-only gentle glass refraction ripple (keeps VP9 bitrate lean on static images!)
	origY := append([]byte(nil), Y...)
	for ly := 0; ly < dh; ly++ {
		yy := y0 + ly
		dxW := int(math.Round(2.5 * math.Sin(float64(yy)*0.09)))
		dRow := Y[yy*w:]
		sRow := origY[yy*w:]
		for lx := 0; lx < dw; lx++ {
			sx := x0 + lx + dxW
			if sx < x0 {
				sx = x0
			} else if sx >= x0+dw {
				sx = x0 + dw - 1
			}
			dRow[x0+lx] = sRow[sx]
		}
	}

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(stream) {
			bitPos++
			return 0
		}
		b := (stream[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					amp := 26.0
					if nextBit() == 0 {
						amp = -26.0
					}
					v3ProdSmoothCosine(Y, w, px+sx*8, py+sy*8, amp, 16, 235)
				}
			}
			ampU := 20.0
			if nextBit() == 0 {
				ampU = -20.0
			}
			ampV := 20.0
			if nextBit() == 0 {
				ampV = -20.0
			}
			v3ProdSmoothCosine(U, uvW, cx0, cy0, ampU, 16, 240)
			v3ProdSmoothCosine(V, uvW, cx0, cy0, ampV, 16, 240)
		}
	}
}

func decodeStealthGlassMacro(Y, U, V []byte, w, uvW, x0, y0, mx, my int) [6]byte {
	var bits [6]byte
	px, py := x0+mx*16, y0+my*16
	evalCosH := func(plane []byte, stride, bx0, by0 int) float64 {
		var dot float64
		for dy := 0; dy < 8; dy++ {
			row := plane[(by0+dy)*stride+bx0:]
			for dx := 0; dx < 8; dx++ {
				dot += float64(row[dx]) * v3Cos8[dx]
			}
		}
		return dot
	}
	idx := 0
	for sy := 0; sy < 2; sy++ {
		for sx := 0; sx < 2; sx++ {
			if evalCosH(Y, w, px+sx*8, py+sy*8) >= 0 {
				bits[idx] = 1
			}
			idx++
		}
	}
	cx0, cy0 := px>>1, py>>1
	if evalCosH(U, uvW, cx0, cy0) >= 0 {
		bits[4] = 1
	}
	if evalCosH(V, uvW, cx0, cy0) >= 0 {
		bits[5] = 1
	}
	return bits
}

func decodeStealthGlassGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for my := 0; my < rows16 && bitPos < maxBits; my++ {
		for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
			bits := decodeStealthGlassMacro(Y, U, V, w, uvW, x0, y0, mx, my)
			for i := 0; i < 6 && bitPos < maxBits; i++ {
				if bits[i] != 0 {
					out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
				}
				bitPos++
			}
		}
	}
	return out
}

func decodeStealthGlassHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-glass", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW, cols16 := w/2, w/16
	out := make([]byte, stealthHeaderBytes)
	cacheCell := -1
	var cacheBits [6]byte
	for i := 0; i < stealthHeaderBytes; i++ {
		byteSlot := stealthHeaderBytePos(i, totalBytes)
		var b byte
		for bit := 0; bit < 8; bit++ {
			gBit := byteSlot*8 + bit
			cell := gBit / 6
			inCell := gBit % 6
			if cell != cacheCell {
				cacheCell = cell
				cacheBits = decodeStealthGlassMacro(Y, U, V, w, uvW, 0, 0, cell%cols16, cell/cols16)
			}
			if cacheBits[inCell] != 0 {
				b |= 1 << uint(7-bit)
			}
		}
		out[i] = b
	}
	return out
}

// ============================================================================
// 16. NEVASCA / BRASAS / POEIRA (ProfileID 37 — 4.0x VHS: 16x16 16-pos Particle PPM!)
// ============================================================================
func encodeStealthSnowGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	bitPos := 0
	next4 := func() int {
		var sym int
		for k := 0; k < 4; k++ {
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

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			sym := next4()

			var sMean [16]float64
			var tot float64
			for s := 0; s < 16; s++ {
				qx, qy := (s&3)*4, (s>>2)*4
				var ss float64
				for dy := 0; dy < 4; dy++ {
					row := Y[(py+qy+dy)*w+px+qx:]
					for dx := 0; dx < 4; dx++ {
						ss += float64(row[dx])
					}
				}
				sMean[s] = ss / 16.0
				tot += ss
			}
			cellMean := tot / 256.0
			capHi := math.Min(164.0, cellMean+14.0)
			for s := 0; s < 16; s++ {
				if s == sym {
					continue
				}
				qx, qy := (s&3)*4, (s>>2)*4
				if sMean[s] > capHi {
					drop := sMean[s] - capHi
					for dy := 0; dy < 4; dy++ {
						row := Y[(py+qy+dy)*w+px+qx:]
						for dx := 0; dx < 4; dx++ {
							row[dx] = v2ClampByte(float64(row[dx])-drop, 16, 235)
						}
					}
				}
			}

			qx, qy := (sym&3)*4, (sym>>2)*4
			target := math.Min(235.0, math.Max(198.0, capHi+66.0))
			isEmber := ((mx*7 + my*13 + frameIdx) % 3) == 0
			for dy := 0; dy < 4; dy++ {
				row := Y[(py+qy+dy)*w+px+qx:]
				for dx := 0; dx < 4; dx++ {
					r := math.Hypot(float64(dx)-1.5, float64(dy)-1.5)
					glow := math.Exp(-r * r / 2.8)
					base := math.Min(float64(row[dx]), capHi)
					row[dx] = v2ClampByte(base+(target-base)*glow, 16, 235)
				}
			}
			ucx, ucy := (px+qx)>>1, (py+qy)>>1
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					off := (ucy+dy)*uvW + ucx + dx
					if isEmber {
						U[off] = 92
						V[off] = 172
					} else {
						U[off] = 144
						V[off] = 122
					}
				}
			}
		}
	}
}

func decodeStealthSnowCell(Y []byte, w, px, py int) int {
	bestS := 0
	bestScore := -1e18
	for s := 0; s < 16; s++ {
		qx, qy := (s&3)*4, (s>>2)*4
		var sum float64
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+qy+dy)*w+px+qx:]
			for dx := 0; dx < 4; dx++ {
				sum += float64(row[dx])
			}
		}
		if sum > bestScore {
			bestScore = sum
			bestS = s
		}
	}
	return bestS
}

func decodeStealthSnowGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y := src.YPlane()
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for my := 0; my < rows16 && bitPos < maxBits; my++ {
		py := y0 + my*16
		for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
			s := decodeStealthSnowCell(Y, w, x0+mx*16, py)
			for k := 3; k >= 0 && bitPos < maxBits; k-- {
				if (s>>uint(k))&1 != 0 {
					out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
				}
				bitPos++
			}
		}
	}
	return out
}

func decodeStealthSnowHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV3TotalBytes("stealth-snow", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y := src.YPlane()
	cols16 := w / 16
	out := make([]byte, stealthHeaderBytes)
	for i := 0; i < stealthHeaderBytes; i++ {
		byteSlot := stealthHeaderBytePos(i, totalBytes)
		c0 := byteSlot * 2
		c1 := c0 + 1
		hi := decodeStealthSnowCell(Y, w, (c0%cols16)*16, (c0/cols16)*16)
		lo := decodeStealthSnowCell(Y, w, (c1%cols16)*16, (c1/cols16)*16)
		out[i] = byte((hi << 4) | lo)
	}
	return out
}
