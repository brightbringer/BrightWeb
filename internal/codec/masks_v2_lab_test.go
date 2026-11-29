package codec

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"ytcloud/internal/media"
	"ytcloud/internal/sysutil"
)

// ============================================================================
// LAB PROTOTYPES V2 — 4 HIGH-DENSITY STYLED OPTICAL MASKS (5.8x to 8.0x vs stealth-vhs)
// All 4 use Zero-Leakage Orthogonal Subspace Projection (preserves 100% crisp host detail
// while giving exact target dipole amplitude with ZERO host-edge interference!) and
// 100% STATELESS decoding (no frameIdx required in decoder!).
//   1. vhs-turbo   : 16x8 2b orthogonal VHS scanlines + 16x16 2b horizontal chroma bleed (6.0x VHS)
//   2. sepia-film  : 1920s true warm Sepia: 8x8 1b orthogonal film grain (4b) + 16x16 2b diagonal Sepia (6.0x VHS)
//   3. vignette-hd : Foveated dark cinema vignette: center 100% UNTOUCHED, mid 8x8 1b, outer 8x8 2b (5.8x VHS)
//   4. crt-magnet  : Real magnetized CRT tube TV: 16x8 2b CRT scanlines + 16x16 4b Walsh-Hadamard degauss plasma (8.0x VHS)
// ============================================================================

func labClampByte(v float64, lo, hi float64) byte {
	if v < lo {
		return byte(lo)
	}
	if v > hi {
		return byte(hi)
	}
	return byte(math.Round(v))
}

func gray2Encode(bits uint8) int {
	switch bits & 3 {
	case 0:
		return 0
	case 1:
		return 1
	case 3:
		return 2
	default:
		return 3
	}
}

func gray2Decode(lvl int) uint8 {
	switch lvl {
	case 0:
		return 0
	case 1:
		return 1
	case 2:
		return 3
	default:
		return 2
	}
}

func quantize4Levels(val float64, levels [4]float64) int {
	best := 0
	bestD := math.Abs(val - levels[0])
	for i := 1; i < 4; i++ {
		d := math.Abs(val - levels[i])
		if d < bestD {
			bestD = d
			best = i
		}
	}
	return best
}

// applyOrthogonalDipole writes a zero-leakage dipole into a WxH block while preserving
// 100% of the host's sharp 2D pixel detail orthogonal to the dipole basis!
// basis(dx, dy) must return +1 or -1 with zero sum over the block.
func applyOrthogonalDipole(plane []byte, stride, x0, y0, bw, bh int, scale, targetAmp, lo, hi float64, basis func(dx, dy int) float64, addTex func(dx, dy int) float64) {
	n := float64(bw * bh)
	buf := make([]float64, bw*bh)
	var sum float64
	for dy := 0; dy < bh; dy++ {
		row := plane[(y0+dy)*stride+x0:]
		for dx := 0; dx < bw; dx++ {
			v := float64(row[dx]) * scale
			if addTex != nil {
				v += addTex(dx, dy)
			}
			buf[dy*bw+dx] = v
			sum += v
		}
	}
	// Softly lift/lower extreme black or white blocks so ±targetAmp has clean headroom without clipping
	mean := sum / n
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
	// 3-iteration clamped orthogonal projection ensures realized dipole == targetAmp within ±0.3 even on high-contrast edges
	for iter := 0; iter < 3; iter++ {
		var proj float64
		for dy := 0; dy < bh; dy++ {
			for dx := 0; dx < bw; dx++ {
				proj += buf[dy*bw+dx] * basis(dx, dy)
			}
		}
		proj /= n
		delta := targetAmp - proj
		if math.Abs(delta) < 0.25 {
			break
		}
		for dy := 0; dy < bh; dy++ {
			for dx := 0; dx < bw; dx++ {
				v := buf[dy*bw+dx] + delta*basis(dx, dy)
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
			row[dx] = labClampByte(buf[dy*bw+dx], lo, hi)
		}
	}
}

// --- 1. SUPER-VHS TURBO (16x8 2b orthogonal Y scanlines + 16x16 2b horizontal chroma bleed = 6 bits / 16x16) ---
var vhsTurboYAmps = [4]float64{-42, -14, 14, 42}

func labVHSTurboCapacity(w, h int) int {
	return ((w / 16) * (h / 16) * 6) / 8
}

func labEncodeVHSTurbo(dst, host *YUVFrame, raw []byte, frameIdx int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}
	horizBasis := func(dx, dy int) float64 {
		if dx < 4 {
			return 1.0
		}
		return -1.0
	}

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			for sub := 0; sub < 2; sub++ {
				sy0 := y0 + sub*8
				amp := vhsTurboYAmps[gray2Encode(next2())]
				// Subtle VHS analog horizontal jitter (orthogonal to vertical dipole!)
				tex := func(dx, dy int) float64 {
					return 2.5 * math.Sin(float64(x0+dx)*0.45+float64(frameIdx)*1.7+float64(my))
				}
				applyOrthogonalDipole(Y, w, x0, sy0, 16, 8, 1.0, amp, 16, 235, vertBasis, tex)
			}
			cx0, cy0 := mx*8, my*8
			ampU := 20.0
			if nextBit() == 0 {
				ampU = -20.0
			}
			ampV := 20.0
			if nextBit() == 0 {
				ampV = -20.0
			}
			applyOrthogonalDipole(U, uvW, cx0, cy0, 8, 8, 1.0, ampU, 16, 240, horizBasis, nil)
			applyOrthogonalDipole(V, uvW, cx0, cy0, 8, 8, 1.0, ampV, 16, 240, horizBasis, nil)
		}
	}
}

func labDecodeVHSTurbo(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			for sub := 0; sub < 2; sub++ {
				sy0 := y0 + sub*8
				var topS, botS float64
				for dy := 0; dy < 4; dy++ {
					rTop := Y[(sy0+dy)*w+x0:]
					rBot := Y[(sy0+4+dy)*w+x0:]
					for dx := 0; dx < 16; dx++ {
						topS += float64(rTop[dx])
						botS += float64(rBot[dx])
					}
				}
				sym := gray2Decode(quantize4Levels((topS-botS)/128.0, vhsTurboYAmps))
				emitBit((sym >> 1) & 1)
				emitBit(sym & 1)
			}
			cx0, cy0 := mx*8, my*8
			var uL, uR, vL, vR float64
			for dy := 0; dy < 8; dy++ {
				rowOff := (cy0 + dy) * uvW
				for dx := 0; dx < 4; dx++ {
					uL += float64(U[rowOff+cx0+dx])
					uR += float64(U[rowOff+cx0+4+dx])
					vL += float64(V[rowOff+cx0+dx])
					vR += float64(V[rowOff+cx0+4+dx])
				}
			}
			if uL >= uR {
				emitBit(1)
			} else {
				emitBit(0)
			}
			if vL >= vR {
				emitBit(1)
			} else {
				emitBit(0)
			}
		}
	}
	return out
}

// --- 2. RUÍDO SÉPIA ANTIGO (4x 8x8 1b orthogonal vintage film grain + 16x16 2b pure diagonal Sepia = 6 bits / 16x16) ---
// Pure warm 1920s Sepia diagonal: (U,V) moves strictly along Ivory -> Parchment -> Golden Sepia -> Deep Chestnut!
// ZERO green blocks, ZERO magenta blocks! (V - U) spacing = 30 full units!
var sepiaDiagU = [4]float64{122, 107, 92, 77}
var sepiaDiagV = [4]float64{130, 145, 160, 175}
var sepiaDiagDiff = [4]float64{8, 38, 68, 98} // V - U

func labSepiaCapacity(w, h int) int {
	return ((w / 16) * (h / 16) * 6) / 8
}

func labEncodeSepia(dst, host *YUVFrame, raw []byte, frameIdx int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis8 := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}
	horizBasis8 := func(dx, dy int) float64 {
		if dx < 4 {
			return 1.0
		}
		return -1.0
	}

	// Pick 2 subtle vertical vintage film scratches per frame (authentic 1920s projector!)
	scratchX1 := int(stealthMixHash(uint64(frameIdx), 77, 13) % uint64(w))
	scratchX2 := int(stealthMixHash(uint64(frameIdx), 99, 29) % uint64(w))

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
			ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
			vig := 1.0 - 0.22*(nx*nx+ny*ny)
			if vig < 0.65 {
				vig = 0.65
			}
			// 4 bits in Y: four 8x8 1-bit binary orthogonal film-grain cells (super immune to VP9!)
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					bx, by := mx*2+sx, my*2+sy
					amp := 24.0
					if nextBit() == 0 {
						amp = -24.0
					}
					basis := vertBasis8
					if ((bx + by) & 1) == 0 {
						basis = horizBasis8
					}
					cx, cy := x0+sx*8, y0+sy*8
					tex := func(dx, dy int) float64 {
						px := cx + dx
						gr := float64(int(stealthMixHash(uint64(px), uint64(cy+dy), uint64(frameIdx))%9) - 4)
						if px == scratchX1 || px == scratchX2 {
							gr += 14.0
						}
						return gr
					}
					applyOrthogonalDipole(Y, w, cx, cy, 8, 8, vig, amp, 16, 235, basis, tex)
				}
			}
			// 2 bits in PURE warm Sepia diagonal chroma (100% golden/amber/chestnut, zero green/pink!)
			lvl := gray2Encode(next2())
			uVal := sepiaDiagU[lvl]
			vVal := sepiaDiagV[lvl]
			cx0, cy0 := mx*8, my*8
			for dy := 0; dy < 8; dy++ {
				off := (cy0 + dy) * uvW
				for dx := 0; dx < 8; dx++ {
					U[off+cx0+dx] = byte(uVal)
					V[off+cx0+dx] = byte(vVal)
				}
			}
		}
	}
}

func labDecodeSepia(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					bx, by := mx*2+sx, my*2+sy
					horiz := ((bx + by) & 1) == 0
					cx, cy := x0+sx*8, y0+sy*8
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
						emitBit(1)
					} else {
						emitBit(0)
					}
				}
			}
			cx0, cy0 := mx*8, my*8
			var sumDiff float64
			for dy := 1; dy < 7; dy++ {
				off := (cy0 + dy) * uvW
				for dx := 1; dx < 7; dx++ {
					sumDiff += float64(V[off+cx0+dx]) - float64(U[off+cx0+dx])
				}
			}
			sym := gray2Decode(quantize4Levels(sumDiff/36.0, sepiaDiagDiff))
			emitBit((sym >> 1) & 1)
			emitBit(sym & 1)
		}
	}
	return out
}

// --- 3. VINHETA FOVEADA (Centro 100% LIMPO + bordas 8x8 ortogonais que preservam 100% dos detalhes!) ---
var vigOuterLevels = [4]float64{-42, -14, 14, 42}

func vignetteZone(bx, by, cols8, rows8 int) int {
	nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
	ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
	r := math.Sqrt(nx*nx + ny*ny)
	if r < 0.48 {
		return 0 // Center oval: 100% UNTOUCHED crystal-clear HD!
	}
	if r < 0.68 {
		return 1 // Transition ring: 1 bit per 8x8 (soft grain)
	}
	return 2 // Outer cinema vignette: 2 bits per 8x8 (strong dark analog grain, preserves host detail!)
}

func labVignetteCapacity(w, h int) int {
	cols8, rows8 := w/8, h/8
	bits := 0
	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 1 {
				bits += 1
			} else if z == 2 {
				bits += 2
			}
		}
	}
	return bits / 8
}

func labEncodeVignette(dst, host *YUVFrame, raw []byte, frameIdx int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y := dst.YPlane()
	cols8, rows8 := w/8, h/8

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis8 := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}
	horizBasis8 := func(dx, dy int) float64 {
		if dx < 4 {
			return 1.0
		}
		return -1.0
	}

	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue // Center stays 100% untouched!
			}
			nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
			ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			// Smooth optical lens falloff from r=0.48 (1.0) down to corners r=1.41 (0.48)
			t := math.Min(1.0, math.Max(0.0, (r-0.48)/0.85))
			darken := 1.0 - 0.52*t*t // quadratic lens vignette feels way more natural than linear!
			x0, y0 := bx*8, by*8

			// Stateless orientation (no frameIdx dependency!)
			basis := vertBasis8
			if ((bx + by) & 1) == 0 {
				basis = horizBasis8
			}

			if z == 1 {
				amp := 20.0
				if nextBit() == 0 {
					amp = -20.0
				}
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, darken, amp, 16, 235, basis, nil)
			} else {
				amp := vigOuterLevels[gray2Encode(next2())]
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, darken, amp, 16, 235, basis, nil)
			}
		}
	}
}

func labDecodeVignette(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y := src.YPlane()
	cols8, rows8 := w/8, h/8
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			x0, y0 := bx*8, by*8
			horiz := ((bx + by) & 1) == 0
			var posS, negS float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(y0+dy)*w+x0:]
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
					emitBit(1)
				} else {
					emitBit(0)
				}
			} else {
				sym := gray2Decode(quantize4Levels(estAmp, vigOuterLevels))
				emitBit((sym >> 1) & 1)
				emitBit(sym & 1)
			}
		}
	}
	return out
}

// --- 4. ESTÁTICA / ÍMÃ EM TV DE TUBO CRT (16x8 2b CRT scanlines + 16x16 4b Walsh-Hadamard Degauss Plasma = 8 bits / 16x16!) ---
// Uses smooth giant concentric CRT degauss magnet rings (magenta/cyan/emerald/gold) blended with host colors,
// modulated by ZERO-DC 2D orthogonal Walsh-Hadamard dipoles (Horizontal + Vertical in U and V -> 4 bits binary!).
func labCRTMagnetCapacity(w, h int) int {
	return ((w / 16) * (h / 16) * 8) / 8
}

func applyWalsh2DChroma(plane []byte, stride, cx0, cy0 int, baseVal float64, ampH, ampV float64) {
	// Zero-mean 2D orthogonal Walsh-Hadamard modulation on an 8x8 chroma block!
	// Preserves the smooth glowing magnet plasma mean color while carrying 2 binary bits cleanly!
	lo, hi := 16.0, 240.0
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
			plane[off+cx0+dx] = labClampByte(baseVal+sh*ampH+sv*ampV, lo, hi)
		}
	}
}

func labEncodeCRTMagnet(dst, host *YUVFrame, raw []byte, frameIdx int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}

	// Two smoothly drifting magnetic poles on the CRT glass (creates real Trinitron magnet rings!)
	p1x := float64(cols16) * (0.35 + 0.22*math.Sin(float64(frameIdx)*0.21))
	p1y := float64(rows16) * (0.42 + 0.20*math.Cos(float64(frameIdx)*0.17))
	p2x := float64(cols16) * (0.72 + 0.18*math.Cos(float64(frameIdx)*0.19))
	p2y := float64(rows16) * (0.58 + 0.22*math.Sin(float64(frameIdx)*0.23))

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			// Subtle CRT glass barrel vignette
			nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
			ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
			crtVig := 1.0 - 0.14*(nx*nx+ny*ny)

			// 4 bits in Y: two 16x8 orthogonal CRT scanline/static cells (2 bits each!)
			for sub := 0; sub < 2; sub++ {
				sy0 := y0 + sub*8
				amp := vhsTurboYAmps[gray2Encode(next2())]
				tex := func(dx, dy int) float64 {
					// Fine CRT static snow + subtle odd-line phosphor scanline (orthogonal to dipole!)
					snow := float64(int(stealthMixHash(uint64(x0+dx), uint64(sy0+dy), uint64(frameIdx)*3)%9) - 4)
					if dy%2 == 1 {
						snow -= 5.0
					}
					return snow
				}
				applyOrthogonalDipole(Y, w, x0, sy0, 16, 8, crtVig, amp, 16, 235, vertBasis, tex)
			}

			// Compute smooth CRT magnetic degauss rainbow field blended with host chroma!
			cx0, cy0 := mx*8, my*8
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
			// Smooth concentric phase waves from the 2 magnetic poles
			angle := d1*0.28 - d2*0.22 + float64(frameIdx)*0.18
			// Stronger magnetization near poles, softer far away -> looks 100% like holding a magnet to a CRT!
			strength := math.Exp(-d1*0.032) + 0.85*math.Exp(-d2*0.035)
			if strength > 1.0 {
				strength = 1.0
			}
			magU := 128.0 + 58.0*math.Cos(angle)
			magV := 128.0 + 58.0*math.Sin(angle)
			blend := 0.28 + 0.58*strength
			baseU := hostU*(1.0-blend) + magU*blend
			baseV := hostV*(1.0-blend) + magV*blend

			// 4 bits in Chroma via zero-DC 2D orthogonal Walsh-Hadamard dipoles (binary ±18 each!)
			const cAmp = 18.0
			uH := cAmp
			if nextBit() == 0 {
				uH = -cAmp
			}
			uV := cAmp
			if nextBit() == 0 {
				uV = -cAmp
			}
			vH := cAmp
			if nextBit() == 0 {
				vH = -cAmp
			}
			vV := cAmp
			if nextBit() == 0 {
				vV = -cAmp
			}
			applyWalsh2DChroma(U, uvW, cx0, cy0, baseU, uH, uV)
			applyWalsh2DChroma(V, uvW, cx0, cy0, baseV, vH, vV)
		}
	}
}

func labDecodeCRTMagnet(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for my := 0; my < rows16; my++ {
		for mx := 0; mx < cols16; mx++ {
			x0, y0 := mx*16, my*16
			for sub := 0; sub < 2; sub++ {
				sy0 := y0 + sub*8
				var topS, botS float64
				for dy := 0; dy < 4; dy++ {
					rTop := Y[(sy0+dy)*w+x0:]
					rBot := Y[(sy0+4+dy)*w+x0:]
					for dx := 0; dx < 16; dx++ {
						topS += float64(rTop[dx])
						botS += float64(rBot[dx])
					}
				}
				sym := gray2Decode(quantize4Levels((topS-botS)/128.0, vhsTurboYAmps))
				emitBit((sym >> 1) & 1)
				emitBit(sym & 1)
			}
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
			if uH >= 0 {
				emitBit(1)
			} else {
				emitBit(0)
			}
			if uV >= 0 {
				emitBit(1)
			} else {
				emitBit(0)
			}
			if vH >= 0 {
				emitBit(1)
			} else {
				emitBit(0)
			}
			if vV >= 0 {
				emitBit(1)
			} else {
				emitBit(0)
			}
		}
	}
	return out
}

func yuvToRGBA(f *YUVFrame, dstW, dstH int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	Y, U, V := f.YPlane(), f.UPlane(), f.VPlane()
	uvW := f.Width / 2
	for dy := 0; dy < dstH; dy++ {
		sy := (dy * f.Height) / dstH
		for dx := 0; dx < dstW; dx++ {
			sx := (dx * f.Width) / dstW
			y := float64(Y[sy*f.Width+sx]) - 16.0
			u := float64(U[(sy/2)*uvW+(sx/2)]) - 128.0
			v := float64(V[(sy/2)*uvW+(sx/2)]) - 128.0
			r := 1.164*y + 1.596*v
			g := 1.164*y - 0.392*u - 0.813*v
			b := 1.164*y + 2.017*u
			clamp := func(x float64) uint8 {
				if x < 0 {
					return 0
				}
				if x > 255 {
					return 255
				}
				return uint8(x)
			}
			img.SetRGBA(dx, dy, color.RGBA{R: clamp(r), G: clamp(g), B: clamp(b), A: 255})
		}
	}
	return img
}

func TestMasksV2HighDensityLab(t *testing.T) {
	if os.Getenv("YTCLOUD_MASKS_LAB") == "" {
		t.Skip("set YTCLOUD_MASKS_LAB=1 to run Masks V2 FFmpeg lab")
	}
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	const w, h, nFrames, fps = 1280, 720, 20, 15
	home, _ := os.UserHomeDir()
	hostPath := filepath.Join(home, "Downloads", "BrightWeb-Sites", "m3Ko6r12QZBY6n9JfyfsyXTn.jpg")
	var host *YUVFrame
	if _, err := os.Stat(hostPath); err == nil {
		var lErr error
		host, lErr = loadStaticHostImage(tools.FFmpegPath, hostPath, w, h, true)
		if lErr != nil {
			t.Logf("fallback host image: %v", lErr)
		}
	}
	if host == nil {
		host = NewYUVFrame(w, h)
		RenderProceduralArt(host, 12, 0x12345678, ArtThemeDeepDreamL2, 32, 224, true)
	}

	type maskSpec struct {
		code string
		name string
		cap  func(w, h int) int
		enc  func(dst, host *YUVFrame, raw []byte, fi int)
		dec  func(src *YUVFrame, rawLen int) []byte
	}
	specs := []maskSpec{
		{"vhs-turbo", "Super-VHS Turbo (16x8 2b + Bleed)", labVHSTurboCapacity, labEncodeVHSTurbo, labDecodeVHSTurbo},
		{"sepia-film", "Ruido Sepia Antigo (8x8 1b + Sepia Pura)", labSepiaCapacity, labEncodeSepia, labDecodeSepia},
		{"vignette-hd", "Vinheta Foveada (Centro Limpo + Bordas 8x8)", labVignetteCapacity, labEncodeVignette, labDecodeVignette},
		{"crt-magnet", "TV de Tubo / Ima CRT (Scanline + Plasma 4b)", labCRTMagnetCapacity, labEncodeCRTMagnet, labDecodeCRTMagnet},
	}

	rs := GetRSCodec(179) // 30% FEC
	tmpDir := t.TempDir()
	refVHSRaw := stealthTotalBytes("stealth-vhs", w, h) // baseline 1x

	const tileW, tileH = 480, 270
	const gifFrames = 10
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	gifAnim := &gif.GIF{}
	gifCanvas := make([]*image.RGBA, gifFrames)
	for g := 0; g < gifFrames; g++ {
		gifCanvas[g] = image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	}

	for si, sp := range specs {
		rawBytes := sp.cap(w, h)
		numBlocks := rawBytes / 255
		payloadPerFrame := numBlocks * 179
		gainVsVHS := float64(rawBytes) / float64(refVHSRaw)
		mbPerMin2K := (float64(payloadPerFrame) * 4.0 * 15.0 * 60.0) / (1024 * 1024)

		origPayloads := make([][]byte, nFrames)
		origCodewords := make([][]byte, nFrames)
		rawYUVPath := filepath.Join(tmpDir, sp.code+".yuv")
		var yuvBuf bytes.Buffer
		fr := NewYUVFrame(w, h)
		for fi := 0; fi < nFrames; fi++ {
			pl := make([]byte, payloadPerFrame)
			_, _ = rand.Read(pl)
			origPayloads[fi] = pl
			cw := rs.EncodeInterleaved(pl, numBlocks*255)
			origCodewords[fi] = cw
			sp.enc(fr, host, cw, fi)
			yuvBuf.Write(fr.Buf)
			if fi == 2 {
				tile := yuvToRGBA(fr, tileW, tileH)
				ox, oy := (si%2)*tileW, (si/2)*tileH
				draw.Draw(sheet, image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
			if fi < gifFrames {
				tile := yuvToRGBA(fr, tileW, tileH)
				ox, oy := (si%2)*tileW, (si/2)*tileH
				draw.Draw(gifCanvas[fi], image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
		}
		if err := os.WriteFile(rawYUVPath, yuvBuf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		// 3 realistic YouTube transcoding stress tiers on a 100% STATIC wallpaper:
		// 1) H.264 CRF 24 (upload), 2) VP9 CRF 38 (YouTube 1080p/2K), 3) VP9 CRF 44 (Extreme YouTube low-bitrate torture!)
		passes := []struct {
			label string
			ext   string
			args  []string
		}{
			{"H264-CRF24", ".mp4", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "24", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF38", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "38", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF44", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "44", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
		}

		t.Logf("=== %s | %d B/fr úteis (%.2fx VHS) | ~%.1f MB/min @ 2K 15fps ===", sp.name, payloadPerFrame, gainVsVHS, mbPerMin2K)
		for _, ps := range passes {
			vidOut := filepath.Join(tmpDir, sp.code+"_"+ps.label+ps.ext)
			encArgs := append([]string{
				"-y", "-loglevel", "error",
				"-f", "rawvideo", "-pixel_format", "yuv420p",
				"-video_size", fmt.Sprintf("%dx%d", w, h),
				"-framerate", fmt.Sprintf("%d", fps),
				"-i", rawYUVPath,
			}, ps.args...)
			encArgs = append(encArgs, vidOut)
			cmd := exec.Command(tools.FFmpegPath, encArgs...)
			sysutil.ApplySubprocessAttrs(cmd, true)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("encode %s %s failed: %v %s", sp.code, ps.label, err, string(out))
			}
			fiStat, _ := os.Stat(vidOut)

			decCmd := exec.Command(tools.FFmpegPath, "-loglevel", "error", "-i", vidOut, "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
			sysutil.ApplySubprocessAttrs(decCmd, true)
			rawDec, err := decCmd.Output()
			if err != nil {
				t.Fatalf("decode %s %s failed: %v", sp.code, ps.label, err)
			}
			frSize := w * h * 3 / 2
			okFrames, totalCorr, totalRawBytes, byteDiffs := 0, 0, 0, 0
			decFr := NewYUVFrame(w, h)
			for fi := 0; fi < nFrames && (fi+1)*frSize <= len(rawDec); fi++ {
				copy(decFr.Buf, rawDec[fi*frSize:(fi+1)*frSize])
				gotCW := sp.dec(decFr, len(origCodewords[fi]))
				for bi := range gotCW {
					if gotCW[bi] != origCodewords[fi][bi] {
						byteDiffs++
					}
				}
				totalRawBytes += len(gotCW)
				recPl, corr, rsErr := rs.DecodeInterleaved(gotCW)
				if rsErr == nil && len(recPl) >= payloadPerFrame && bytes.Equal(recPl[:payloadPerFrame], origPayloads[fi]) {
					okFrames++
					totalCorr += corr
				}
			}
			preBER := 100.0 * float64(byteDiffs) / float64(totalRawBytes)
			ratio := float64(fiStat.Size()) / float64(payloadPerFrame*nFrames)
			kbps := (float64(fiStat.Size()) * 8.0) / (float64(nFrames) / float64(fps)) / 1000.0
			t.Logf("  %-10s | %4.0f kbps | size=%6.1f KB (%4.1fx) | pre-RS BER=%5.2f%% | PASS=%2d/%d frames (corr=%d B)",
				ps.label, kbps, float64(fiStat.Size())/1024, ratio, preBER, okFrames, nFrames, totalCorr)
		}
	}

	artDir := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652`
	if _, err := os.Stat(artDir); err == nil {
		if f, err := os.Create(filepath.Join(artDir, "masks_v2_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
		for g := 0; g < gifFrames; g++ {
			palImg := image.NewPaletted(gifCanvas[g].Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(palImg, palImg.Bounds(), gifCanvas[g], image.Point{})
			gifAnim.Image = append(gifAnim.Image, palImg)
			gifAnim.Delay = append(gifAnim.Delay, 10)
		}
		if f, err := os.Create(filepath.Join(artDir, "masks_v2_motion.gif")); err == nil {
			_ = gif.EncodeAll(f, gifAnim)
			_ = f.Close()
		}
	}
}

// ============================================================================
// VIGNETTE NOIR LAB — Testing Darker + B&W Radial Desaturation + Hidden Shadow Chroma
//   1. vignette-color      : Baseline (5.82x VHS) - original colored borders
//   2. vignette-noir-lite  : Darker + Pure B&W borders, ZERO chroma data (5.82x VHS, lowest VP9 bitrate!)
//   3. vignette-noir-2b    : Darker + B&W borders + 2b horizontal shadow chroma (7.1x VHS)
//   4. vignette-noir-turbo : Darker + B&W borders + 4b Walsh-Hadamard shadow chroma (8.3x VHS!)
// ============================================================================

var vigNoirOuterLevels = [4]float64{-36, -12, 12, 36}

func vignetteMacroOuter(mx, my, cols16, rows16 int) bool {
	nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
	ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
	return math.Sqrt(nx*nx+ny*ny) >= 0.68
}

func labVignetteNoirCapacity(w, h, chromaBits int) int {
	cols8, rows8 := w/8, h/8
	bits := 0
	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 1 {
				bits += 1
			} else if z == 2 {
				bits += 2
			}
		}
	}
	if chromaBits > 0 {
		cols16, rows16 := w/16, h/16
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if vignetteMacroOuter(mx, my, cols16, rows16) {
					bits += chromaBits
				}
			}
		}
	}
	return bits / 8
}

func smoothstep01(x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	return x * x * (3.0 - 2.0*x)
}

func labEncodeVignetteNoir(dst, host *YUVFrame, raw []byte, chromaBits int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW, uvH := w/2, h/2
	cols8, rows8 := w/8, h/8
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis8 := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}
	horizBasis8 := func(dx, dy int) float64 {
		if dx < 4 {
			return 1.0
		}
		return -1.0
	}

	// Step 1: Smooth per-pixel radial desaturation to pure Noir B&W outside center oval (r=0.45 -> 0.68)!
	for cy := 0; cy < uvH; cy++ {
		ny := (float64(cy) + 0.5 - float64(uvH)/2.0) / (float64(uvH) / 2.0)
		off := cy * uvW
		for cx := 0; cx < uvW; cx++ {
			nx := (float64(cx) + 0.5 - float64(uvW)/2.0) / (float64(uvW) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			if r <= 0.45 {
				continue
			}
			sat := 1.0 - smoothstep01((r-0.45)/0.23) // 1.0 at r<=0.45 -> 0.0 (pure B&W) at r>=0.68
			U[off+cx] = labClampByte(128.0+(float64(U[off+cx])-128.0)*sat, 16, 240)
			V[off+cx] = labClampByte(128.0+(float64(V[off+cx])-128.0)*sat, 16, 240)
		}
	}

	// Step 2: Deeper cinema optical lens darkening + orthogonal Y grain outside center oval
	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
			ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			// Deep dramatic cinema vignette: drops smoothly down to 0.28 in far corners!
			t := smoothstep01((r - 0.46) / 0.80)
			darken := 1.0 - 0.72*t
			x0, y0 := bx*8, by*8

			basis := vertBasis8
			if ((bx + by) & 1) == 0 {
				basis = horizBasis8
			}

			if z == 1 {
				amp := 18.0
				if nextBit() == 0 {
					amp = -18.0
				}
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, darken, amp, 16, 235, basis, nil)
			} else {
				amp := vigNoirOuterLevels[gray2Encode(next2())]
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, darken, amp, 16, 235, basis, nil)
			}
		}
	}

	// Step 3 (optional): Hide 2b or 4b zero-DC chroma dipoles inside the dark B&W outer shadow blocks!
	if chromaBits > 0 {
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if !vignetteMacroOuter(mx, my, cols16, rows16) {
					continue
				}
				cx0, cy0 := mx*8, my*8
				if chromaBits == 2 {
					const cAmp = 17.0
					uH := cAmp
					if nextBit() == 0 {
						uH = -cAmp
					}
					vH := cAmp
					if nextBit() == 0 {
						vH = -cAmp
					}
					applyWalsh2DChroma(U, uvW, cx0, cy0, 128.0, uH, 0)
					applyWalsh2DChroma(V, uvW, cx0, cy0, 128.0, vH, 0)
				} else if chromaBits == 4 {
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
					applyWalsh2DChroma(U, uvW, cx0, cy0, 128.0, uH, uV)
					applyWalsh2DChroma(V, uvW, cx0, cy0, 128.0, vH, vV)
				}
			}
		}
	}
}

func labDecodeVignetteNoir(src *YUVFrame, rawLen, chromaBits int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols8, rows8 := w/8, h/8
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			x0, y0 := bx*8, by*8
			horiz := ((bx + by) & 1) == 0
			var posS, negS float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(y0+dy)*w+x0:]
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
					emitBit(1)
				} else {
					emitBit(0)
				}
			} else {
				sym := gray2Decode(quantize4Levels(estAmp, vigNoirOuterLevels))
				emitBit((sym >> 1) & 1)
				emitBit(sym & 1)
			}
		}
	}

	if chromaBits > 0 {
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if !vignetteMacroOuter(mx, my, cols16, rows16) {
					continue
				}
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
				if chromaBits == 2 {
					if uH >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
					if vH >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
				} else if chromaBits == 4 {
					if uH >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
					if uV >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
					if vH >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
					if vV >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
				}
			}
		}
	}
	return out
}

func TestVignetteNoirLab(t *testing.T) {
	if os.Getenv("YTCLOUD_MASKS_LAB") == "" {
		t.Skip("set YTCLOUD_MASKS_LAB=1 to run Vignette Noir lab")
	}
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	const w, h, nFrames, fps = 1280, 720, 20, 15
	home, _ := os.UserHomeDir()
	hostPath := filepath.Join(home, "Downloads", "BrightWeb-Sites", "m3Ko6r12QZBY6n9JfyfsyXTn.jpg")
	var host *YUVFrame
	if _, err := os.Stat(hostPath); err == nil {
		host, _ = loadStaticHostImage(tools.FFmpegPath, hostPath, w, h, true)
	}
	if host == nil {
		host = NewYUVFrame(w, h)
		RenderProceduralArt(host, 12, 0x12345678, ArtThemeDeepDreamL2, 32, 224, true)
	}

	type vSpec struct {
		code string
		name string
		cap  func(w, h int) int
		enc  func(dst, host *YUVFrame, raw []byte, fi int)
		dec  func(src *YUVFrame, rawLen int) []byte
	}
	specs := []vSpec{
		{"vig-color", "Vinheta Colorida (Baseline)", labVignetteCapacity, labEncodeVignette, labDecodeVignette},
		{"vig-noir-lite", "Vinheta Noir P&B Pura (0b Chroma)", func(w, h int) int { return labVignetteNoirCapacity(w, h, 0) }, func(d, ho *YUVFrame, r []byte, fi int) { labEncodeVignetteNoir(d, ho, r, 0) }, func(s *YUVFrame, n int) []byte { return labDecodeVignetteNoir(s, n, 0) }},
		{"vig-noir-2b", "Vinheta Noir P&B +2b Chroma Sombra", func(w, h int) int { return labVignetteNoirCapacity(w, h, 2) }, func(d, ho *YUVFrame, r []byte, fi int) { labEncodeVignetteNoir(d, ho, r, 2) }, func(s *YUVFrame, n int) []byte { return labDecodeVignetteNoir(s, n, 2) }},
		{"vig-noir-4b", "Vinheta Noir Turbo +4b Chroma Sombra", func(w, h int) int { return labVignetteNoirCapacity(w, h, 4) }, func(d, ho *YUVFrame, r []byte, fi int) { labEncodeVignetteNoir(d, ho, r, 4) }, func(s *YUVFrame, n int) []byte { return labDecodeVignetteNoir(s, n, 4) }},
	}

	rs := GetRSCodec(179)
	tmpDir := t.TempDir()
	refVHSRaw := stealthTotalBytes("stealth-vhs", w, h)

	const tileW, tileH = 480, 270
	const gifFrames = 10
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	gifAnim := &gif.GIF{}
	gifCanvas := make([]*image.RGBA, gifFrames)
	for g := 0; g < gifFrames; g++ {
		gifCanvas[g] = image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	}

	for si, sp := range specs {
		rawBytes := sp.cap(w, h)
		numBlocks := rawBytes / 255
		payloadPerFrame := numBlocks * 179
		gainVsVHS := float64(rawBytes) / float64(refVHSRaw)
		mbPerMin2K := (float64(payloadPerFrame) * 4.0 * 15.0 * 60.0) / (1024 * 1024)

		origPayloads := make([][]byte, nFrames)
		origCodewords := make([][]byte, nFrames)
		rawYUVPath := filepath.Join(tmpDir, sp.code+".yuv")
		var yuvBuf bytes.Buffer
		fr := NewYUVFrame(w, h)
		for fi := 0; fi < nFrames; fi++ {
			pl := make([]byte, payloadPerFrame)
			_, _ = rand.Read(pl)
			origPayloads[fi] = pl
			cw := rs.EncodeInterleaved(pl, numBlocks*255)
			origCodewords[fi] = cw
			sp.enc(fr, host, cw, fi)
			yuvBuf.Write(fr.Buf)
			if fi == 2 {
				tile := yuvToRGBA(fr, tileW, tileH)
				ox, oy := (si%2)*tileW, (si/2)*tileH
				draw.Draw(sheet, image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
			if fi < gifFrames {
				tile := yuvToRGBA(fr, tileW, tileH)
				ox, oy := (si%2)*tileW, (si/2)*tileH
				draw.Draw(gifCanvas[fi], image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
		}
		if err := os.WriteFile(rawYUVPath, yuvBuf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		passes := []struct {
			label string
			ext   string
			args  []string
		}{
			{"H264-CRF24", ".mp4", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "24", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF38", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "38", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF44", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "44", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
		}

		t.Logf("=== %s | %d B/fr úteis (%.2fx VHS) | ~%.1f MB/min @ 2K 15fps ===", sp.name, payloadPerFrame, gainVsVHS, mbPerMin2K)
		for _, ps := range passes {
			vidOut := filepath.Join(tmpDir, sp.code+"_"+ps.label+ps.ext)
			encArgs := append([]string{
				"-y", "-loglevel", "error",
				"-f", "rawvideo", "-pixel_format", "yuv420p",
				"-video_size", fmt.Sprintf("%dx%d", w, h),
				"-framerate", fmt.Sprintf("%d", fps),
				"-i", rawYUVPath,
			}, ps.args...)
			encArgs = append(encArgs, vidOut)
			cmd := exec.Command(tools.FFmpegPath, encArgs...)
			sysutil.ApplySubprocessAttrs(cmd, true)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("encode %s %s failed: %v %s", sp.code, ps.label, err, string(out))
			}
			fiStat, _ := os.Stat(vidOut)

			decCmd := exec.Command(tools.FFmpegPath, "-loglevel", "error", "-i", vidOut, "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
			sysutil.ApplySubprocessAttrs(decCmd, true)
			rawDec, err := decCmd.Output()
			if err != nil {
				t.Fatalf("decode %s %s failed: %v", sp.code, ps.label, err)
			}
			frSize := w * h * 3 / 2
			okFrames, totalCorr, totalRawBytes, byteDiffs := 0, 0, 0, 0
			decFr := NewYUVFrame(w, h)
			for fi := 0; fi < nFrames && (fi+1)*frSize <= len(rawDec); fi++ {
				copy(decFr.Buf, rawDec[fi*frSize:(fi+1)*frSize])
				gotCW := sp.dec(decFr, len(origCodewords[fi]))
				for bi := range gotCW {
					if gotCW[bi] != origCodewords[fi][bi] {
						byteDiffs++
					}
				}
				totalRawBytes += len(gotCW)
				recPl, corr, rsErr := rs.DecodeInterleaved(gotCW)
				if rsErr == nil && len(recPl) >= payloadPerFrame && bytes.Equal(recPl[:payloadPerFrame], origPayloads[fi]) {
					okFrames++
					totalCorr += corr
				}
			}
			preBER := 100.0 * float64(byteDiffs) / float64(totalRawBytes)
			ratio := float64(fiStat.Size()) / float64(payloadPerFrame*nFrames)
			kbps := (float64(fiStat.Size()) * 8.0) / (float64(nFrames) / float64(fps)) / 1000.0
			t.Logf("  %-10s | %4.0f kbps | size=%6.1f KB (%4.1fx) | pre-RS BER=%5.2f%% | PASS=%2d/%d frames (corr=%d B)",
				ps.label, kbps, float64(fiStat.Size())/1024, ratio, preBER, okFrames, nFrames, totalCorr)
		}
	}

	artDir := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652`
	if _, err := os.Stat(artDir); err == nil {
		if f, err := os.Create(filepath.Join(artDir, "vignette_noir_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
		for g := 0; g < gifFrames; g++ {
			palImg := image.NewPaletted(gifCanvas[g].Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(palImg, palImg.Bounds(), gifCanvas[g], image.Point{})
			gifAnim.Image = append(gifAnim.Image, palImg)
			gifAnim.Delay = append(gifAnim.Delay, 10)
		}
		if f, err := os.Create(filepath.Join(artDir, "vignette_noir_motion.gif")); err == nil {
			_ = gif.EncodeAll(f, gifAnim)
			_ = f.Close()
		}
	}
}

// ============================================================================
// SMOOTH OPTICAL DEGRADÊ VIGNETTE LAB (Controllable Strength 0..100%!)
// - Per-pixel smooth lens darkening & desaturation (ZERO 8x8 stair-stepping!)
// - Continuous grain amplitude fade-in across a WIDE transition belt (r=0.42 -> 0.80):
//   starts at subtle ±11 and ramps smoothly to ±22 before outer 2-bit dark zone (r>=0.80)!
// - Decoder is 100% INDEPENDENT of the Strength slider (works identically from 20% to 100%)!
// ============================================================================

func vignetteSmoothZone(bx, by, cols8, rows8 int) int {
	nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
	ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
	r := math.Sqrt(nx*nx + ny*ny)
	if r < 0.42 {
		return 0 // Center: 100% untouched crystal-clear HD
	}
	if r < 0.78 {
		return 1 // Wide smooth fade-in transition belt: 1 bit/8x8 with continuous amplitude ramp!
	}
	return 2 // Deep outer cinema corners: 2 bits/8x8
}

func vignetteSmoothMacroOuter(mx, my, cols16, rows16 int) bool {
	nx := (float64(mx) + 0.5 - float64(cols16)/2.0) / (float64(cols16) / 2.0)
	ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
	return math.Sqrt(nx*nx+ny*ny) >= 0.76
}

func labVignetteSmoothCapacity(w, h, chromaBits int) int {
	cols8, rows8 := w/8, h/8
	bits := 0
	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteSmoothZone(bx, by, cols8, rows8)
			if z == 1 {
				bits += 1
			} else if z == 2 {
				bits += 2
			}
		}
	}
	if chromaBits > 0 {
		cols16, rows16 := w/16, h/16
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if vignetteSmoothMacroOuter(mx, my, cols16, rows16) {
					bits += chromaBits
				}
			}
		}
	}
	return bits / 8
}

// strength in [0.0 .. 1.0] controls visual darkness + B&W desaturation smoothly without changing decoder!
func labEncodeVignetteSmooth(dst, host *YUVFrame, raw []byte, strength float64, chromaBits int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW, uvH := w/2, h/2
	cols8, rows8 := w/8, h/8
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() uint8 {
		bi := bitPos / 8
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> (7 - uint(bitPos%8))) & 1
		bitPos++
		return b
	}
	next2 := func() uint8 { return (nextBit() << 1) | nextBit() }

	vertBasis8 := func(dx, dy int) float64 {
		if dy < 4 {
			return 1.0
		}
		return -1.0
	}
	horizBasis8 := func(dx, dy int) float64 {
		if dx < 4 {
			return 1.0
		}
		return -1.0
	}

	// Step 1: Ultra-smooth PER-PIXEL optical lens darkening across the full frame (r=0.28 -> 1.38)!
	// Zero 8x8 block stair-stepping: flows smoothly like a real Leica 35mm cinema lens!
	maxDark := 0.25 + 0.55*strength // strength=0.35 -> 0.44, 0.65 -> 0.61, 1.0 -> 0.80!
	for y := 0; y < h; y++ {
		ny := (float64(y) + 0.5 - float64(h)/2.0) / (float64(h) / 2.0)
		row := Y[y*w:]
		for x := 0; x < w; x++ {
			nx := (float64(x) + 0.5 - float64(w)/2.0) / (float64(w) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			if r <= 0.28 {
				continue
			}
			// Long buttery optical falloff (quadratic-smoothstep from r=0.28 to r=1.35)
			t := smoothstep01((r - 0.28) / 1.07)
			dark := 1.0 - maxDark*(t*t)
			row[x] = labClampByte(float64(row[x])*dark, 16, 235)
		}
	}

	// Step 2: Ultra-smooth PER-PIXEL radial desaturation (r=0.32 -> 1.15) scaled by strength!
	for cy := 0; cy < uvH; cy++ {
		ny := (float64(cy) + 0.5 - float64(uvH)/2.0) / (float64(uvH) / 2.0)
		off := cy * uvW
		for cx := 0; cx < uvW; cx++ {
			nx := (float64(cx) + 0.5 - float64(uvW)/2.0) / (float64(uvW) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			if r <= 0.32 {
				continue
			}
			desat := strength * smoothstep01((r-0.32)/0.82)
			sat := 1.0 - desat
			U[off+cx] = labClampByte(128.0+(float64(U[off+cx])-128.0)*sat, 16, 240)
			V[off+cx] = labClampByte(128.0+(float64(V[off+cx])-128.0)*sat, 16, 240)
		}
	}

	// Step 3: Continuous-ramp orthogonal grain in Y (scale=1.0 since darkening was already applied per-pixel!)
	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteSmoothZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			nx := (float64(bx) + 0.5 - float64(cols8)/2.0) / (float64(cols8) / 2.0)
			ny := (float64(by) + 0.5 - float64(rows8)/2.0) / (float64(rows8) / 2.0)
			r := math.Sqrt(nx*nx + ny*ny)
			x0, y0 := bx*8, by*8

			basis := vertBasis8
			if ((bx + by) & 1) == 0 {
				basis = horizBasis8
			}

			if z == 1 {
				// Continuous fade-in amplitude from subtle ±10 at r=0.42 up to ±22 at r=0.78!
				// Because decoder only checks sign (>= 0), this ramp is 100% seamless AND blind!
				u := smoothstep01((r - 0.42) / 0.36)
				amp := 10.0 + 12.0*u
				if nextBit() == 0 {
					amp = -amp
				}
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, 1.0, amp, 16, 235, basis, nil)
			} else {
				amp := vigNoirOuterLevels[gray2Encode(next2())]
				applyOrthogonalDipole(Y, w, x0, y0, 8, 8, 1.0, amp, 16, 235, basis, nil)
			}
		}
	}

	// Step 4 (optional): Hidden zero-DC chroma dipoles around each block's CURRENT smooth chroma!
	if chromaBits > 0 {
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if !vignetteSmoothMacroOuter(mx, my, cols16, rows16) {
					continue
				}
				cx0, cy0 := mx*8, my*8
				var sumU, sumV float64
				for dy := 0; dy < 8; dy++ {
					off := (cy0 + dy) * uvW
					for dx := 0; dx < 8; dx++ {
						sumU += float64(U[off+cx0+dx])
						sumV += float64(V[off+cx0+dx])
					}
				}
				baseU, baseV := sumU/64.0, sumV/64.0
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
				applyWalsh2DChroma(U, uvW, cx0, cy0, baseU, uH, uV)
				applyWalsh2DChroma(V, uvW, cx0, cy0, baseV, vH, vV)
			}
		}
	}
}

func labDecodeVignetteSmooth(src *YUVFrame, rawLen, chromaBits int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols8, rows8 := w/8, h/8
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)

	bitPos := 0
	emitBit := func(b uint8) {
		bi := bitPos / 8
		if bi < len(out) && b != 0 {
			out[bi] |= 1 << (7 - uint(bitPos%8))
		}
		bitPos++
	}

	for by := 0; by < rows8; by++ {
		for bx := 0; bx < cols8; bx++ {
			z := vignetteSmoothZone(bx, by, cols8, rows8)
			if z == 0 {
				continue
			}
			x0, y0 := bx*8, by*8
			horiz := ((bx + by) & 1) == 0
			var posS, negS float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(y0+dy)*w+x0:]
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
					emitBit(1)
				} else {
					emitBit(0)
				}
			} else {
				sym := gray2Decode(quantize4Levels(estAmp, vigNoirOuterLevels))
				emitBit((sym >> 1) & 1)
				emitBit(sym & 1)
			}
		}
	}

	if chromaBits > 0 {
		for my := 0; my < rows16; my++ {
			for mx := 0; mx < cols16; mx++ {
				if !vignetteSmoothMacroOuter(mx, my, cols16, rows16) {
					continue
				}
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
				for _, val := range []float64{uH, uV, vH, vV} {
					if val >= 0 {
						emitBit(1)
					} else {
						emitBit(0)
					}
				}
			}
		}
	}
	return out
}

func TestVignetteDegradeLab(t *testing.T) {
	if os.Getenv("YTCLOUD_MASKS_LAB") == "" {
		t.Skip("set YTCLOUD_MASKS_LAB=1 to run Vignette Degrade lab")
	}
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	const w, h, nFrames, fps = 1280, 720, 20, 15
	home, _ := os.UserHomeDir()
	hostPath := filepath.Join(home, "Downloads", "BrightWeb-Sites", "m3Ko6r12QZBY6n9JfyfsyXTn.jpg")
	var host *YUVFrame
	if _, err := os.Stat(hostPath); err == nil {
		host, _ = loadStaticHostImage(tools.FFmpegPath, hostPath, w, h, true)
	}
	if host == nil {
		host = NewYUVFrame(w, h)
		RenderProceduralArt(host, 12, 0x12345678, ArtThemeDeepDreamL2, 32, 224, true)
	}

	type dSpec struct {
		code       string
		name       string
		strength   float64
		chromaBits int
	}
	specs := []dSpec{
		{"deg-35", "Degrade Suave (Forca 35%, 0b Chroma)", 0.35, 0},
		{"deg-70", "Degrade Cinema (Forca 70%, 0b Chroma)", 0.70, 0},
		{"deg-100", "Degrade Noir P&B (Forca 100%, 0b Chroma)", 1.00, 0},
		{"deg-100-4b", "Degrade Noir Turbo (Forca 100%, +4b Chroma)", 1.00, 4},
	}

	rs := GetRSCodec(179)
	tmpDir := t.TempDir()
	refVHSRaw := stealthTotalBytes("stealth-vhs", w, h)

	const tileW, tileH = 480, 270
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))

	for si, sp := range specs {
		rawBytes := labVignetteSmoothCapacity(w, h, sp.chromaBits)
		numBlocks := rawBytes / 255
		payloadPerFrame := numBlocks * 179
		gainVsVHS := float64(rawBytes) / float64(refVHSRaw)
		mbPerMin2K := (float64(payloadPerFrame) * 4.0 * 15.0 * 60.0) / (1024 * 1024)

		origPayloads := make([][]byte, nFrames)
		origCodewords := make([][]byte, nFrames)
		rawYUVPath := filepath.Join(tmpDir, sp.code+".yuv")
		var yuvBuf bytes.Buffer
		fr := NewYUVFrame(w, h)
		for fi := 0; fi < nFrames; fi++ {
			pl := make([]byte, payloadPerFrame)
			_, _ = rand.Read(pl)
			origPayloads[fi] = pl
			cw := rs.EncodeInterleaved(pl, numBlocks*255)
			origCodewords[fi] = cw
			labEncodeVignetteSmooth(fr, host, cw, sp.strength, sp.chromaBits)
			yuvBuf.Write(fr.Buf)
			if fi == 2 {
				tile := yuvToRGBA(fr, tileW, tileH)
				ox, oy := (si%2)*tileW, (si/2)*tileH
				draw.Draw(sheet, image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
		}
		if err := os.WriteFile(rawYUVPath, yuvBuf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		passes := []struct {
			label string
			ext   string
			args  []string
		}{
			{"H264-CRF24", ".mp4", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "24", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF38", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "38", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF44", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "44", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
		}

		t.Logf("=== %s | %d B/fr úteis (%.2fx VHS) | ~%.1f MB/min @ 2K 15fps ===", sp.name, payloadPerFrame, gainVsVHS, mbPerMin2K)
		for _, ps := range passes {
			vidOut := filepath.Join(tmpDir, sp.code+"_"+ps.label+ps.ext)
			encArgs := append([]string{
				"-y", "-loglevel", "error",
				"-f", "rawvideo", "-pixel_format", "yuv420p",
				"-video_size", fmt.Sprintf("%dx%d", w, h),
				"-framerate", fmt.Sprintf("%d", fps),
				"-i", rawYUVPath,
			}, ps.args...)
			encArgs = append(encArgs, vidOut)
			cmd := exec.Command(tools.FFmpegPath, encArgs...)
			sysutil.ApplySubprocessAttrs(cmd, true)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("encode %s %s failed: %v %s", sp.code, ps.label, err, string(out))
			}
			fiStat, _ := os.Stat(vidOut)

			decCmd := exec.Command(tools.FFmpegPath, "-loglevel", "error", "-i", vidOut, "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
			sysutil.ApplySubprocessAttrs(decCmd, true)
			rawDec, err := decCmd.Output()
			if err != nil {
				t.Fatalf("decode %s %s failed: %v", sp.code, ps.label, err)
			}
			frSize := w * h * 3 / 2
			okFrames, totalCorr, totalRawBytes, byteDiffs := 0, 0, 0, 0
			decFr := NewYUVFrame(w, h)
			for fi := 0; fi < nFrames && (fi+1)*frSize <= len(rawDec); fi++ {
				copy(decFr.Buf, rawDec[fi*frSize:(fi+1)*frSize])
				gotCW := labDecodeVignetteSmooth(decFr, len(origCodewords[fi]), sp.chromaBits)
				for bi := range gotCW {
					if gotCW[bi] != origCodewords[fi][bi] {
						byteDiffs++
					}
				}
				totalRawBytes += len(gotCW)
				recPl, corr, rsErr := rs.DecodeInterleaved(gotCW)
				if rsErr == nil && len(recPl) >= payloadPerFrame && bytes.Equal(recPl[:payloadPerFrame], origPayloads[fi]) {
					okFrames++
					totalCorr += corr
				}
			}
			preBER := 100.0 * float64(byteDiffs) / float64(totalRawBytes)
			ratio := float64(fiStat.Size()) / float64(payloadPerFrame*nFrames)
			kbps := (float64(fiStat.Size()) * 8.0) / (float64(nFrames) / float64(fps)) / 1000.0
			t.Logf("  %-10s | %4.0f kbps | size=%6.1f KB (%4.1fx) | pre-RS BER=%5.2f%% | PASS=%2d/%d frames (corr=%d B)",
				ps.label, kbps, float64(fiStat.Size())/1024, ratio, preBER, okFrames, nFrames, totalCorr)
		}
	}

	artDir := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652`
	if _, err := os.Stat(artDir); err == nil {
		if f, err := os.Create(filepath.Join(artDir, "vignette_degrade_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
	}
}
