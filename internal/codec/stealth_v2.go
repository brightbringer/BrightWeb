package codec

import "math"

// ============================================================================
// HIGH-DENSITY STYLED OPTICAL MASKS V2 (5.5x to 8.0x capacity vs stealth-vhs)
// All 5 masks use Zero-Leakage Orthogonal Subspace Projection + 100% STATELESS
// blind decoding (zero frameIdx dependency in decoder, zero host needed!):
//   - stealth-vhs-turbo      (ProfileID 26): 6.00x VHS — 16x8 2b Y scanlines + 16x16 2b chroma bleed
//   - stealth-sepia          (ProfileID 27): 6.00x VHS — 8x8 1b film grain + 16x16 2b hue-rotatable Sepia
//   - stealth-vignette       (ProfileID 28): 5.53x VHS — smooth pixel-by-pixel optical degradê (0-100% strength!)
//   - stealth-vignette-turbo (ProfileID 29): 7.71x VHS — smooth degradê + 4b Walsh-Hadamard shadow chroma
//   - stealth-crt            (ProfileID 30): 8.00x VHS — CRT scanlines + drifting magnetic degauss plasma
// ============================================================================

var (
	v2YAmps4       = [4]float64{-42, -14, 14, 42}
	v2VigOuter4    = [4]float64{-36, -12, 12, 36}
	v2ArtBlind4    = [4]float64{-40, -14, 14, 40}
	v2Gray2EncLUT  = [4]int{0, 1, 3, 2}
	v2Gray2DecLUT  = [4]byte{0, 1, 3, 2}
)

func v2ClampByte(v, lo, hi float64) byte {
	if v < lo {
		return byte(lo)
	}
	if v > hi {
		return byte(hi)
	}
	return byte(math.Round(v))
}

func v2Quantize4(val float64, lvls [4]float64) int {
	best := 0
	bestD := math.Abs(val - lvls[0])
	for i := 1; i < 4; i++ {
		if d := math.Abs(val - lvls[i]); d < bestD {
			bestD = d
			best = i
		}
	}
	return best
}

func v2Smoothstep(x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	return x * x * (3.0 - 2.0*x)
}

// v2ApplyOrthogonalDipole projects a bw*bh block onto a ±1 zero-mean dipole basis with
// exact realized targetAmp while preserving 100% of sharp 2D host detail orthogonal to the basis!
func v2ApplyOrthogonalDipole(plane []byte, stride, x0, y0, bw, bh int, scale, targetAmp, lo, hi float64, horiz bool, texFn func(dx, dy int) float64) {
	n := bw * bh
	var stackBuf [128]float64
	buf := stackBuf[:n]
	if n > len(stackBuf) {
		buf = make([]float64, n)
	}
	var sum float64
	for dy := 0; dy < bh; dy++ {
		row := plane[(y0+dy)*stride+x0:]
		for dx := 0; dx < bw; dx++ {
			v := float64(row[dx]) * scale
			if texFn != nil {
				v += texFn(dx, dy)
			}
			buf[dy*bw+dx] = v
			sum += v
		}
	}
	fn := float64(n)
	mean := sum / fn
	margin := math.Abs(targetAmp) + 4.0
	shift := 0.0
	if mean < lo+margin {
		shift = (lo + margin) - mean
	} else if mean > hi-margin {
		shift = (hi - margin) - mean
	}
	if shift != 0 {
		for i := 0; i < n; i++ {
			buf[i] += shift
		}
	}
	halfW, halfH := bw/2, bh/2
	for iter := 0; iter < 3; iter++ {
		var proj float64
		for dy := 0; dy < bh; dy++ {
			for dx := 0; dx < bw; dx++ {
				if (!horiz && dy < halfH) || (horiz && dx < halfW) {
					proj += buf[dy*bw+dx]
				} else {
					proj -= buf[dy*bw+dx]
				}
			}
		}
		proj /= fn
		delta := targetAmp - proj
		if math.Abs(delta) < 0.25 {
			break
		}
		for dy := 0; dy < bh; dy++ {
			for dx := 0; dx < bw; dx++ {
				var v float64
				if (!horiz && dy < halfH) || (horiz && dx < halfW) {
					v = buf[dy*bw+dx] + delta
				} else {
					v = buf[dy*bw+dx] - delta
				}
				if v < lo {
					v = lo
				} else if v > hi {
					v = hi
				}
				buf[dy*bw+dx] = v
			}
		}
	}
	for dy := 0; dy < bh; dy++ {
		row := plane[(y0+dy)*stride+x0:]
		for dx := 0; dx < bw; dx++ {
			row[dx] = v2ClampByte(buf[dy*bw+dx], lo, hi)
		}
	}
}

// v2ApplyWalsh2DChroma writes a zero-mean 2D orthogonal Walsh-Hadamard modulation (H + V)
// into an 8x8 chroma block centered on baseVal, preserving the smooth background hue!
func v2ApplyWalsh2DChroma(plane []byte, stride, cx0, cy0 int, baseVal, ampH, ampV float64) {
	const lo, hi = 16.0, 240.0
	margin := math.Abs(ampH) + math.Abs(ampV) + 2.0
	if baseVal < lo+margin {
		baseVal = lo + margin
	} else if baseVal > hi-margin {
		baseVal = hi - margin
	}
	for dy := 0; dy < 8; dy++ {
		sv := 1.0
		if dy >= 4 {
			sv = -1.0
		}
		off := (cy0 + dy) * stride
		for dx := 0; dx < 8; dx++ {
			sh := 1.0
			if dx >= 4 {
				sh = -1.0
			}
			plane[off+cx0+dx] = v2ClampByte(baseVal+sh*ampH+sv*ampV, lo, hi)
		}
	}
}

// v2VignetteZone returns 0 (clean HD center), 1 (smooth fade-in 1-bit belt), or 2 (outer 2-bit dark corners).
func v2VignetteZone(bx, by, cols8, rows8 int) int {
	nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
	ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
	r := math.Sqrt(nx*nx + ny*ny)
	if r < 0.42 {
		return 0
	}
	if r < 0.78 {
		return 1
	}
	return 2
}

func v2VignetteMacroOuter(mx, my, cols16, rows16 int) bool {
	nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
	ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
	return math.Sqrt(nx*nx+ny*ny) >= 0.76
}

func stealthV2TotalBytes(mode string, dw, dh int) int {
	switch mode {
	case "stealth-vhs-turbo", "stealth-sepia":
		return ((dw / 16) * (dh / 16) * 6) / 8
	case "stealth-crt":
		return ((dw / 16) * (dh / 16) * 8) / 8
	case "stealth-vignette", "stealth-vignette-turbo":
		cols8, rows8 := dw/8, dh/8
		bits := 0
		for by := 0; by < rows8; by++ {
			for bx := 0; bx < cols8; bx++ {
				z := v2VignetteZone(bx, by, cols8, rows8)
				if z == 1 {
					bits += 1
				} else if z == 2 {
					bits += 2
				}
			}
		}
		if mode == "stealth-vignette-turbo" {
			cols16, rows16 := dw/16, dh/16
			for my := 0; my < rows16; my++ {
				for mx := 0; mx < cols16; mx++ {
					if v2VignetteMacroOuter(mx, my, cols16, rows16) {
						bits += 4
					}
				}
			}
		}
		return bits / 8
	default:
		return 0
	}
}

// ============================================================================
// 5. SUPER-VHS TURBO (16x8 2b orthogonal scanlines + 16x16 2b chroma bleed = 6b/16x16)
// ============================================================================
func encodeStealthVHSTurboGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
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
				sy0 := py + sub*8
				amp := v2YAmps4[v2Gray2EncLUT[next2()]]
				tex := func(dx, dy int) float64 {
					return 2.5 * math.Sin(float64(px+dx)*0.45+float64(frameIdx)*1.7+float64(my))
				}
				v2ApplyOrthogonalDipole(Y, w, px, sy0, 16, 8, 1.0, amp, 16, 235, false, tex)
			}
			ampU := 20.0
			if nextBit() == 0 {
				ampU = -20.0
			}
			ampV := 20.0
			if nextBit() == 0 {
				ampV = -20.0
			}
			v2ApplyOrthogonalDipole(U, uvW, cx0, cy0, 8, 8, 1.0, ampU, 16, 240, true, nil)
			v2ApplyOrthogonalDipole(V, uvW, cx0, cy0, 8, 8, 1.0, ampV, 16, 240, true, nil)
		}
	}
}

func decodeStealthVHSTurboMacro(Y, U, V []byte, w, uvW, x0, y0, mx, my int) [6]byte {
	var bits [6]byte
	px, py := x0+mx*16, y0+my*16
	for sub := 0; sub < 2; sub++ {
		sy0 := py + sub*8
		var topS, botS float64
		for dy := 0; dy < 4; dy++ {
			rT := Y[(sy0+dy)*w+px:]
			rB := Y[(sy0+4+dy)*w+px:]
			for dx := 0; dx < 16; dx++ {
				topS += float64(rT[dx])
				botS += float64(rB[dx])
			}
		}
		sym := v2Gray2DecLUT[v2Quantize4((topS-botS)/128.0, v2YAmps4)]
		bits[sub*2] = (sym >> 1) & 1
		bits[sub*2+1] = sym & 1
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
		bits[4] = 1
	}
	if vL >= vR {
		bits[5] = 1
	}
	return bits
}

func decodeStealthVHSTurboGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for my := 0; my < rows16 && bitPos < maxBits; my++ {
		for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
			bits := decodeStealthVHSTurboMacro(Y, U, V, w, uvW, x0, y0, mx, my)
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

func decodeStealthVHSTurboHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV2TotalBytes("stealth-vhs-turbo", w, h)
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
				cacheBits = decodeStealthVHSTurboMacro(Y, U, V, w, uvW, 0, 0, cell%cols16, cell/cols16)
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
// 6. RUÍDO SÉPIA ANTIGO (4x 8x8 1b grain + 16x16 2b zero-DC hue-rotatable Sepia = 6b/16x16)
// At hueDeg=0: pure warm 1920s Sepia (U=100±16, V=152±16 -> zero green/pink!).
// Supports full -180..+180 deg Matiz rotation (Cyanotype/Ruby/Emerald/Sepia) 100% blindly!
// ============================================================================
func encodeStealthSepiaGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16

	// Rotate classic warm 1920s Sepia center (U=100, V=152) by user Hue shift!
	rad := hueDeg * math.Pi / 180.0
	du0, dv0 := -28.0, 24.0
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

	scratchX1 := x0 + int(stealthMixHash(uint64(frameIdx), 77, 13)%uint64(dw))
	scratchX2 := x0 + int(stealthMixHash(uint64(frameIdx), 99, 29)%uint64(dw))

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
			vig := 1.0 - 0.22*(nx*nx+ny*ny)
			if vig < 0.65 {
				vig = 0.65
			}
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					bx, by := mx*2+sx, my*2+sy
					amp := 24.0
					if nextBit() == 0 {
						amp = -24.0
					}
					horiz := ((bx + by) & 1) == 0
					cx, cy := px+sx*8, py+sy*8
					tex := func(dx, dy int) float64 {
						ax := cx + dx
						gr := float64(int(stealthMixHash(uint64(ax), uint64(cy+dy), uint64(frameIdx))%9) - 4)
						if ax == scratchX1 || ax == scratchX2 {
							gr += 14.0
						}
						return gr
					}
					v2ApplyOrthogonalDipole(Y, w, cx, cy, 8, 8, vig, amp, 16, 235, horiz, tex)
				}
			}
			// 2 bits in hue-rotatable pure Sepia chroma via zero-DC horizontal dipoles (±16)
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

func decodeStealthSepiaMacro(Y, U, V []byte, w, uvW, x0, y0, mx, my int) [6]byte {
	var bits [6]byte
	px, py := x0+mx*16, y0+my*16
	idx := 0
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
				bits[idx] = 1
			}
			idx++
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
		bits[4] = 1
	}
	if vL >= vR {
		bits[5] = 1
	}
	return bits
}

func decodeStealthSepiaGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	for my := 0; my < rows16 && bitPos < maxBits; my++ {
		for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
			bits := decodeStealthSepiaMacro(Y, U, V, w, uvW, x0, y0, mx, my)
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

func decodeStealthSepiaHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV2TotalBytes("stealth-sepia", w, h)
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
				cacheBits = decodeStealthSepiaMacro(Y, U, V, w, uvW, 0, 0, cell%cols16, cell/cols16)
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
// 7 & 8. VINHETA NOIR DEGRADÊ (5.53x VHS) & VINHETA NOIR TURBO (7.71x VHS)
// Per-pixel smooth 35mm optical darkening + radial B&W desaturation controlled
// by style.EffectiveVignetteStrength() (0.0..1.0) — 100% blind to decoder!
// ============================================================================
func encodeStealthVignetteGrid(dst *YUVFrame, x0, y0, dw, dh int, stream []byte, strength float64, turboChroma bool) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols8, rows8 := dw/8, dh/8
	cols16, rows16 := dw/16, dh/16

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

	// Step 1: Smooth per-pixel optical lens darkening inside active rect
	maxDark := 0.25 + 0.55*strength
	for ly := 0; ly < dh; ly++ {
		ny := (float64(ly) + 0.5 - float64(dh)/2.0) / (float64(dh) / 2.0)
		row := Y[(y0+ly)*w+x0:]
		for lx := 0; lx < dw; lx++ {
			nx := (float64(lx) + 0.5 - float64(dw)/2.0) / (float64(dw) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			if r <= 0.28 {
				continue
			}
			t := v2Smoothstep((r - 0.28) / 1.07)
			dark := 1.0 - maxDark*(t*t)
			row[lx] = v2ClampByte(float64(row[lx])*dark, 16, 235)
		}
	}

	// Step 2: Smooth per-pixel radial desaturation to Noir B&W scaled by strength
	uvDW, uvDH := dw/2, dh/2
	ux0, uy0 := x0/2, y0/2
	for lcy := 0; lcy < uvDH; lcy++ {
		ny := (float64(lcy) + 0.5 - float64(uvDH)/2.0) / (float64(uvDH) / 2.0)
		off := (uy0+lcy)*uvW + ux0
		for lcx := 0; lcx < uvDW; lcx++ {
			nx := (float64(lcx) + 0.5 - float64(uvDW)/2.0) / (float64(uvDW) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			if r <= 0.32 {
				continue
			}
			sat := 1.0 - strength*v2Smoothstep((r-0.32)/0.82)
			U[off+lcx] = v2ClampByte(128.0+(float64(U[off+lcx])-128.0)*sat, 16, 240)
			V[off+lcx] = v2ClampByte(128.0+(float64(V[off+lcx])-128.0)*sat, 16, 240)
		}
	}

	// Step 3: Continuous-ramp orthogonal Y grain (r<0.42 untouched, 0.42..0.78 ramp ±10..±22, r>=0.78 2-bit)
	for by := 0; by < rows8; by++ {
		py := y0 + by*8
		ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
		for bx := 0; bx < cols8; bx++ {
			z := v2VignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			px := x0 + bx*8
			horiz := ((bx + by) & 1) == 0
			if z == 1 {
				u := v2Smoothstep((r - 0.42) / 0.36)
				amp := 10.0 + 12.0*u
				if nextBit() == 0 {
					amp = -amp
				}
				v2ApplyOrthogonalDipole(Y, w, px, py, 8, 8, 1.0, amp, 16, 235, horiz, nil)
			} else {
				amp := v2VigOuter4[v2Gray2EncLUT[next2()]]
				v2ApplyOrthogonalDipole(Y, w, px, py, 8, 8, 1.0, amp, 16, 235, horiz, nil)
			}
		}
	}

	// Step 4 (Turbo only): +4 bits/16x16 zero-DC Walsh-Hadamard shadow chroma in dark outer zone
	if turboChroma {
		for my := 0; my < rows16; my++ {
			cy0 := (y0 + my*16) >> 1
			for mx := 0; mx < cols16; mx++ {
				if !v2VignetteMacroOuter(mx, my, cols16, rows16) {
					continue
				}
				cx0 := (x0 + mx*16) >> 1
				var sumU, sumV float64
				for dy := 0; dy < 8; dy++ {
					off := (cy0 + dy) * uvW
					for dx := 0; dx < 8; dx++ {
						sumU += float64(U[off+cx0+dx])
						sumV += float64(V[off+cx0+dx])
					}
				}
				const cAmp = 16.0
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
				v2ApplyWalsh2DChroma(U, uvW, cx0, cy0, sumU/64.0, uH, uV)
				v2ApplyWalsh2DChroma(V, uvW, cx0, cy0, sumV/64.0, vH, vV)
			}
		}
	}
}

func decodeStealthVignetteGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int, turboChroma bool) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols8, rows8 := dw/8, dh/8
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	maxBits := maxBytes * 8
	bitPos := 0
	putBit := func(b byte) {
		if bitPos < maxBits && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}

	for by := 0; by < rows8 && bitPos < maxBits; by++ {
		py := y0 + by*8
		for bx := 0; bx < cols8 && bitPos < maxBits; bx++ {
			z := v2VignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			px := x0 + bx*8
			horiz := ((bx + by) & 1) == 0
			var posS, negS float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					if (!horiz && dy >= 4) || (horiz && dx >= 4) {
						negS += float64(row[dx])
					} else {
						posS += float64(row[dx])
					}
				}
			}
			estAmp := (posS - negS) / 64.0
			if z == 1 {
				if estAmp >= 0 {
					putBit(1)
				} else {
					putBit(0)
				}
			} else {
				sym := v2Gray2DecLUT[v2Quantize4(estAmp, v2VigOuter4)]
				putBit((sym >> 1) & 1)
				putBit(sym & 1)
			}
		}
	}

	if turboChroma && bitPos < maxBits {
		for my := 0; my < rows16 && bitPos < maxBits; my++ {
			cy0 := (y0 + my*16) >> 1
			for mx := 0; mx < cols16 && bitPos < maxBits; mx++ {
				if !v2VignetteMacroOuter(mx, my, cols16, rows16) {
					continue
				}
				cx0 := (x0 + mx*16) >> 1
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
						fu := float64(U[off+cx0+dx])
						fv := float64(V[off+cx0+dx])
						uH += fu * sh
						uV += fu * sv
						vH += fv * sh
						vV += fv * sv
					}
				}
				for _, val := range []float64{uH, uV, vH, vV} {
					if val >= 0 {
						putBit(1)
					} else {
						putBit(0)
					}
				}
			}
		}
	}
	return out
}

func decodeStealthVignetteHeaderSlots(src *YUVFrame, w, h int, turboChroma bool) []byte {
	mode := "stealth-vignette"
	if turboChroma {
		mode = "stealth-vignette-turbo"
	}
	totalBytes := stealthV2TotalBytes(mode, w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	// Build compact bit-target mask for the 96 strided header bytes (~768 bits) and decode ONLY those blocks!
	needByte := make([]bool, totalBytes)
	for i := 0; i < stealthHeaderBytes; i++ {
		needByte[stealthHeaderBytePos(i, totalBytes)] = true
	}
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols8, rows8 := w/8, h/8
	cols16, rows16 := w/16, h/16
	full := make([]byte, totalBytes)
	bitPos := 0

	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := v2VignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			b0 := bitPos >> 3
			b1 := (bitPos + z - 1) >> 3
			if (b0 < totalBytes && needByte[b0]) || (b1 < totalBytes && needByte[b1]) {
				px, py := bx*8, by*8
				horiz := ((bx + by) & 1) == 0
				var posS, negS float64
				for dy := 0; dy < 8; dy++ {
					row := Y[(py+dy)*w+px:]
					for dx := 0; dx < 8; dx++ {
						if (!horiz && dy >= 4) || (horiz && dx >= 4) {
							negS += float64(row[dx])
						} else {
							posS += float64(row[dx])
						}
					}
				}
				estAmp := (posS - negS) / 64.0
				if z == 1 {
					if estAmp >= 0 && b0 < totalBytes {
						full[b0] |= 1 << uint(7-(bitPos&7))
					}
				} else {
					sym := v2Gray2DecLUT[v2Quantize4(estAmp, v2VigOuter4)]
					if (sym>>1)&1 != 0 && b0 < totalBytes {
						full[b0] |= 1 << uint(7-(bitPos&7))
					}
					p1 := bitPos + 1
					if sym&1 != 0 && (p1>>3) < totalBytes {
						full[p1>>3] |= 1 << uint(7-(p1&7))
					}
				}
			}
			bitPos += z
		}
	}

	if turboChroma {
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if !v2VignetteMacroOuter(mx, my, cols16, rows16) {
					continue
				}
				b0 := bitPos >> 3
				b1 := (bitPos + 3) >> 3
				if (b0 < totalBytes && needByte[b0]) || (b1 < totalBytes && needByte[b1]) {
					cx0, cy0 := mx*8, my*8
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
							fu := float64(U[off+cx0+dx])
							fv := float64(V[off+cx0+dx])
							uH += fu * sh
							uV += fu * sv
							vH += fv * sh
							vV += fv * sv
						}
					}
					vals := [4]float64{uH, uV, vH, vV}
					for k := 0; k < 4; k++ {
						pk := bitPos + k
						if vals[k] >= 0 && (pk>>3) < totalBytes {
							full[pk>>3] |= 1 << uint(7-(pk&7))
						}
					}
				}
				bitPos += 4
			}
		}
	}

	out := make([]byte, stealthHeaderBytes)
	for i := 0; i < stealthHeaderBytes; i++ {
		out[i] = full[stealthHeaderBytePos(i, totalBytes)]
	}
	return out
}

// ============================================================================
// 9. TV DE TUBO / ÍMÃ CRT (16x8 2b scanlines + 16x16 4b Walsh-Hadamard Degauss Plasma = 8b/16x16)
// ============================================================================
func encodeStealthCRTGrid(dst *YUVFrame, x0, y0, dw, dh, frameIdx int, stream []byte, hueDeg float64) {
	w := dst.Width
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	hueRad := hueDeg * math.Pi / 180.0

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

	p1x := float64(cols16) * (0.35 + 0.22*math.Sin(float64(frameIdx)*0.21))
	p1y := float64(rows16) * (0.42 + 0.20*math.Cos(float64(frameIdx)*0.17))
	p2x := float64(cols16) * (0.72 + 0.18*math.Cos(float64(frameIdx)*0.19))
	p2y := float64(rows16) * (0.58 + 0.22*math.Sin(float64(frameIdx)*0.23))

	for my := 0; my < rows16; my++ {
		py := y0 + my*16
		cy0 := py >> 1
		ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
		for mx := 0; mx < cols16; mx++ {
			px := x0 + mx*16
			cx0 := px >> 1
			nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
			crtVig := 1.0 - 0.14*(nx*nx+ny*ny)

			for sub := 0; sub < 2; sub++ {
				sy0 := py + sub*8
				amp := v2YAmps4[v2Gray2EncLUT[next2()]]
				tex := func(dx, dy int) float64 {
					snow := float64(int(stealthMixHash(uint64(px+dx), uint64(sy0+dy), uint64(frameIdx)*3)%9) - 4)
					if dy%2 == 1 {
						snow -= 5.0
					}
					return snow
				}
				v2ApplyOrthogonalDipole(Y, w, px, sy0, 16, 8, crtVig, amp, 16, 235, false, tex)
			}

			var hostU, hostV float64
			for dy := 0; dy < 8; dy++ {
				off := (cy0 + dy) * uvW
				for dx := 0; dx < 8; dx++ {
					hostU += float64(U[off+cx0+dx])
					hostV += float64(V[off+cx0+dx])
				}
			}
			hostU /= 64.0
			hostV /= 64.0

			d1 := math.Hypot(float64(mx)-p1x, float64(my)-p1y)
			d2 := math.Hypot(float64(mx)-p2x, float64(my)-p2y)
			angle := d1*0.28 - d2*0.22 + float64(frameIdx)*0.18 + hueRad
			strength := math.Exp(-d1*0.032) + 0.85*math.Exp(-d2*0.035)
			if strength > 1.0 {
				strength = 1.0
			}
			magU := 128.0 + 58.0*math.Cos(angle)
			magV := 128.0 + 58.0*math.Sin(angle)
			blend := 0.28 + 0.58*strength
			baseU := hostU*(1.0-blend) + magU*blend
			baseV := hostV*(1.0-blend) + magV*blend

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
			v2ApplyWalsh2DChroma(U, uvW, cx0, cy0, baseU, uH, uV)
			v2ApplyWalsh2DChroma(V, uvW, cx0, cy0, baseV, vH, vV)
		}
	}
}

func decodeStealthCRTMacroByte(Y, U, V []byte, w, uvW, x0, y0, mx, my int) byte {
	px, py := x0+mx*16, y0+my*16
	var out byte
	for sub := 0; sub < 2; sub++ {
		sy0 := py + sub*8
		var topS, botS float64
		for dy := 0; dy < 4; dy++ {
			rT := Y[(sy0+dy)*w+px:]
			rB := Y[(sy0+4+dy)*w+px:]
			for dx := 0; dx < 16; dx++ {
				topS += float64(rT[dx])
				botS += float64(rB[dx])
			}
		}
		sym := v2Gray2DecLUT[v2Quantize4((topS-botS)/128.0, v2YAmps4)]
		out |= sym << uint(6-sub*2)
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
			fu := float64(U[off+cx0+dx])
			fv := float64(V[off+cx0+dx])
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

func decodeStealthCRTGrid(src *YUVFrame, x0, y0, dw, dh, maxBytes int) []byte {
	w := src.Width
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := dw/16, dh/16
	out := make([]byte, maxBytes)
	idx := 0
	for my := 0; my < rows16 && idx < maxBytes; my++ {
		for mx := 0; mx < cols16 && idx < maxBytes; mx++ {
			out[idx] = decodeStealthCRTMacroByte(Y, U, V, w, uvW, x0, y0, mx, my)
			idx++
		}
	}
	return out
}

func decodeStealthCRTHeaderSlots(src *YUVFrame, w, h int) []byte {
	totalBytes := stealthV2TotalBytes("stealth-crt", w, h)
	if totalBytes < stealthHeaderBytes {
		return nil
	}
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW, cols16 := w/2, w/16
	out := make([]byte, stealthHeaderBytes)
	// Exact 1 byte per 16x16 macroblock -> ultra-fast O(96) header scan!
	for i := 0; i < stealthHeaderBytes; i++ {
		slot := stealthHeaderBytePos(i, totalBytes)
		out[i] = decodeStealthCRTMacroByte(Y, U, V, w, uvW, 0, 0, slot%cols16, slot/cols16)
	}
	return out
}
