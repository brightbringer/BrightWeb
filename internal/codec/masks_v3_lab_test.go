package codec

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"image"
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
// LAB V3 — 7 BRAND-NEW OPTICAL NOISE & FILTER PARADIGMS (4.0x to 12.0x VHS)
//   1. lab-cctv     : Security CCTV / Night Vision (8x8 Walsh 2D Y + green phosphor 2b = 10x VHS)
//   2. lab-thermal  : Scientific FLIR Ironbow Thermal Camera (8x8 1b Y + 4b thermal chroma = 8x VHS)
//   3. lab-halftone : Ben-Day Comic Book / Pop-Art Halftone Dots (8x8 4-quadrant ink dot PPM = 8x VHS)
//   4. lab-dither   : Obra Dinn / Woodcut Engraving Dither (8x8 8-pattern hatch = 12x VHS!)
//   5. lab-glass    : Fluted Frosted Glass / Water Caustics (pure smooth DCT(1,0)/DCT(0,1) = 6x VHS)
//   6. lab-anaglyph : Cyberpunk 3D Anaglyph Chromatic Aberration (16x8 2b Y + 4b shifted RGB = 8x VHS)
//   7. lab-snow     : Falling Snow / Embers / Bokeh Dust (16x16 16-pos PPM = 4x VHS, ultra-stealth!)
// ============================================================================

// Helper: 2D orthogonal Walsh-Hadamard projection on an 8x8 Y block (carries 2 pure binary bits: H + V!)
func v3ApplyWalsh2DY(Y []byte, stride, x0, y0 int, targetH, targetV float64, texFn func(dx, dy int) float64) {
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

// --- 1. CCTV / VISÃO NOTURNA (10.0x VHS: 4x 8x8 Walsh 2D Y [8b] + 16x16 Green Phosphor 2b) ---
func v3CCTVCap(w, h int) int { return ((w / 16) * (h / 16) * 10) / 8 }

func v3EncodeCCTV(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}

	// Subtle animated CCTV horizontal interference bar rolling down screen
	barY := (fi * 36) % h

	for my := 0; my < rows16; my++ {
		py := my * 16
		ny := (float64(my) + 0.5 - float64(rows16)/2.0) / (float64(rows16) / 2.0)
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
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
					// Subtle CCTV rolling scanline + grain (orthogonal to H/V dipoles!)
					tex := func(dx, dy int) float64 {
						yy := cy + dy
						t := (vig - 1.0) * 60.0
						if dy%2 == 1 {
							t -= 7.0
						}
						if d := yy - barY; d >= 0 && d < 14 {
							t += 12.0 * math.Sin(float64(d)*math.Pi/14.0)
						}
						t += float64(int(stealthMixHash(uint64(cx+dx), uint64(yy), uint64(fi)*5)%9) - 4)
						return t
					}
					v3ApplyWalsh2DY(Y, w, cx, cy, hAmp, vAmp, tex)
				}
			}
			// Night-vision emerald phosphor tint (U=104, V=96) + 2b zero-DC horizontal chroma
			uH := 16.0
			if nextBit() == 0 {
				uH = -16.0
			}
			vH := 16.0
			if nextBit() == 0 {
				vH = -16.0
			}
			v2ApplyWalsh2DChroma(U, uvW, mx*8, my*8, 104.0, uH, 0)
			v2ApplyWalsh2DChroma(V, uvW, mx*8, my*8, 96.0, vH, 0)
		}
	}
}

func v3DecodeCCTV(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	for my := 0; my < rows16; my++ {
		py := my * 16
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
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
						putBit(1)
					} else {
						putBit(0)
					}
					if pV >= 0 {
						putBit(1)
					} else {
						putBit(0)
					}
				}
			}
			cx0, cy0 := mx*8, my*8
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
				putBit(1)
			} else {
				putBit(0)
			}
			if vL >= vR {
				putBit(1)
			} else {
				putBit(0)
			}
		}
	}
	return out
}

// --- 2. CÂMERA TÉRMICA / INFRAVERMELHO FLIR (8.0x VHS: 4x 8x8 1b Y + 4b Walsh Ironbow Chroma) ---
func v3IronbowYUV(t float64) (float64, float64, float64) {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	type rgb struct{ r, g, b float64 }
	stops := [6]rgb{
		{10, 6, 48},     // Cold deep midnight
		{78, 12, 146},   // Cool indigo-purple
		{186, 28, 114},  // Warm crimson-magenta
		{242, 108, 22},  // Hot tangerine
		{254, 212, 46},  // Very hot yellow-gold
		{255, 250, 228}, // Incandescent white-hot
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
	y := 16.0 + (65.481*r+128.553*g+24.966*bl)/255.0
	cb := 128.0 + (-37.797*r-74.203*g+112.0*bl)/255.0
	cr := 128.0 + (112.0*r-93.786*g-18.214*bl)/255.0
	return y, cb, cr
}

func v3ThermalCap(w, h int) int { return ((w / 16) * (h / 16) * 8) / 8 }

func v3EncodeThermal(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	hY := host.YPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	// Map host luminance -> Ironbow thermal palette (with subtle breathing heat shimmer!)
	pulse := 0.025 * math.Sin(float64(fi)*0.35)
	for y := 0; y < h; y++ {
		row := y * w
		uvOff := (y >> 1) * uvW
		evenY := (y & 1) == 0
		for x := 0; x < w; x++ {
			heat := (float64(hY[row+x]) - 16.0) / 219.0
			heat = math.Pow(math.Max(0, math.Min(1, heat+pulse)), 0.92)
			ty, tu, tv := v3IronbowYUV(heat)
			Y[row+x] = v2ClampByte(ty, 16, 235)
			if evenY && (x&1) == 0 {
				U[uvOff+(x>>1)] = v2ClampByte(tu, 24, 232)
				V[uvOff+(x>>1)] = v2ClampByte(tv, 24, 232)
			}
		}
	}

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}

	for my := 0; my < rows16; my++ {
		py := my * 16
		cy0 := my * 8
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			cx0 := mx * 8
			// 4 binary bits in Y (microbolometer sensor texture)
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
			// 4 binary bits in Thermal Chroma via zero-DC Walsh-Hadamard 2D around mean thermal color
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

func v3DecodeThermal(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	for my := 0; my < rows16; my++ {
		py := my * 16
		cy0 := my * 8
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			cx0 := mx * 8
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
						putBit(1)
					} else {
						putBit(0)
					}
				}
			}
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
			for _, v := range []float64{uH, uV, vH, vV} {
				if v >= 0 {
					putBit(1)
				} else {
					putBit(0)
				}
			}
		}
	}
	return out
}

// --- 3. RETÍCULA HQ / HALFTONE POP-ART (8.0x VHS: 8x8 Ben-Day Circular Ink Dot PPM, 4 quadrants = 2b/8x8!) ---
func v3HalftoneCap(w, h int) int { return ((w / 8) * (h / 8) * 2) / 8 }

func v3EncodeHalftone(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	// Slight Pop-Art comic vibrancy boost on chroma!
	for i := range U {
		U[i] = v2ClampByte(128.0+(float64(U[i])-128.0)*1.18, 20, 236)
		V[i] = v2ClampByte(128.0+(float64(V[i])-128.0)*1.18, 20, 236)
	}

	cols8, rows8 := w/8, h/8
	bitPos := 0
	next2 := func() int {
		var sym int
		for k := 0; k < 2; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(raw) {
				b = int((raw[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	// Smooth circular Ben-Day dot kernel inside a 4x4 quadrant (centered at 1.5, 1.5)
	var dotMask [4][4]float64
	var dotSum float64
	for dy := 0; dy < 4; dy++ {
		for dx := 0; dx < 4; dx++ {
			r := math.Hypot(float64(dx)-1.5, float64(dy)-1.5)
			m := math.Exp(-r * r / 2.2)
			dotMask[dy][dx] = m
			dotSum += m
		}
	}
	dotMean := dotSum / 16.0

	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next2() // 0=TL, 1=TR, 2=BL, 3=BR

			// Compute overall 8x8 mean & equalize the 4 quadrant means (eliminating host edge leakage!)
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
			// Darker cells get slightly bolder ink dots (authentic halftone look!), always >= 40 dip for VP9!
			dotStrength := 44.0 + (1.0-(cellMean-58.0)/152.0)*22.0
			liftOther := dotStrength / 3.0

			for q := 0; q < 4; q++ {
				qx, qy := (q&1)*4, (q>>1)*4
				// Keep 50% crisp local micro-detail + equalized base
				for dy := 0; dy < 4; dy++ {
					row := Y[(py+qy+dy)*w+px+qx:]
					for dx := 0; dx < 4; dx++ {
						detail := (float64(row[dx]) - qMean[q]) * 0.45
						if q == sym {
							// Stamp smooth circular dark Ben-Day ink dot!
							ink := (dotMask[dy][dx] / dotMean) * dotStrength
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

func v3DecodeHalftone(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y := src.YPlane()
	cols8, rows8 := w/8, h/8
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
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
			putBit(byte((bestQ >> 1) & 1))
			putBit(byte(bestQ & 1))
		}
	}
	return out
}

// --- 4. DITHER RETRÔ / HACHURA OBRA DINN (12.0x VHS! 3 bits per 8x8 via 4 bold engraving patterns x 2 polarities!) ---
var ditherTemplates [4][64]float64

func init() {
	// 4 bold, VP9-proof 8x8 engraving templates (exact zero mean, unit L2 norm):
	// 0: Horizontal bar   | 1: Vertical bar   | 2: Quad-checker (4x4)   | 3: 45-deg Diagonal split
	for dy := 0; dy < 8; dy++ {
		for dx := 0; dx < 8; dx++ {
			i := dy*8 + dx
			if dy < 4 {
				ditherTemplates[0][i] = 1
			} else {
				ditherTemplates[0][i] = -1
			}
			if dx < 4 {
				ditherTemplates[1][i] = 1
			} else {
				ditherTemplates[1][i] = -1
			}
			if (dx < 4) == (dy < 4) {
				ditherTemplates[2][i] = 1
			} else {
				ditherTemplates[2][i] = -1
			}
			// 45-degree diagonal engraving (exact 32 +1 and 32 -1!)
			if dx+dy < 7 || (dx+dy == 7 && dx < 4) {
				ditherTemplates[3][i] = 1
			} else {
				ditherTemplates[3][i] = -1
			}
		}
	}
}

func v3DitherCap(w, h int) int { return ((w / 8) * (h / 8) * 3) / 8 }

func v3EncodeDither(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	hY := host.YPlane()
	// Classic Obra Dinn warm antique parchment / Macintosh 1-bit palette!
	for i := range U {
		U[i] = 120
		V[i] = 135
	}

	cols8, rows8 := w/8, h/8
	bitPos := 0
	next3 := func() int {
		var sym int
		for k := 0; k < 3; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(raw) {
				b = int((raw[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	const amp = 56.0 // Bold high-contrast woodcut/dither engraving!
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next3() // 0..7 -> template = sym>>1 (0..3), sign = sym&1
			tIdx := sym >> 1
			sign := 1.0
			if (sym & 1) == 0 {
				sign = -1.0
			}
			// Preserve host silhouette brightness softly mapped into [74..176] so ±56 never clips!
			var sum float64
			for dy := 0; dy < 8; dy++ {
				row := hY[(py+dy)*w+px:]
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
			tpl := ditherTemplates[tIdx]
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					// Subtle 2x2 retro dither micro-grain (orthogonal to all 4 templates!)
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

func v3DecodeDither(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y := src.YPlane()
	cols8, rows8 := w/8, h/8
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			var dots [4]float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					v := float64(row[dx])
					idx := dy*8 + dx
					dots[0] += v * ditherTemplates[0][idx]
					dots[1] += v * ditherTemplates[1][idx]
					dots[2] += v * ditherTemplates[2][idx]
					dots[3] += v * ditherTemplates[3][idx]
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
			putBit(byte((sym >> 2) & 1))
			putBit(byte((sym >> 1) & 1))
			putBit(byte(sym & 1))
		}
	}
	return out
}

// --- 5. VIDRO CANELADO / CÁUSTICAS DE ÁGUA (6.0x VHS: pure smooth DCT(1,0)/DCT(0,1) cosine waves!) ---
var dctCos8 [8]float64
var dctCos8Norm float64

func init() {
	var s2 float64
	for i := 0; i < 8; i++ {
		c := math.Cos(math.Pi * (float64(i) + 0.5) / 8.0)
		dctCos8[i] = c
		s2 += c * c
	}
	dctCos8Norm = s2 * 8.0 // sum of c^2 over 8x8 block
}

func v3ApplySmoothCosine(plane []byte, stride, x0, y0 int, targetAmp, lo, hi float64, horiz bool) {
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
				b := dctCos8[dy]
				if horiz {
					b = dctCos8[dx]
				}
				dot += buf[dy*8+dx] * b
			}
		}
		curAmp := dot / dctCos8Norm
		delta := targetAmp - curAmp
		if math.Abs(delta) < 0.25 {
			break
		}
		for dy := 0; dy < 8; dy++ {
			for dx := 0; dx < 8; dx++ {
				b := dctCos8[dy]
				if horiz {
					b = dctCos8[dx]
				}
				v := buf[dy*8+dx] + delta*b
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

func v3GlassCap(w, h int) int { return ((w / 16) * (h / 16) * 6) / 8 }

func v3EncodeGlass(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	// Subtle watery refraction horizontal ripple on host BEFORE stamping exact cosine flutes!
	origY := append([]byte(nil), Y...)
	for y := 0; y < h; y++ {
		dxW := int(math.Round(3.5 * math.Sin(float64(y)*0.09+float64(fi)*0.45)))
		dRow := Y[y*w:]
		sRow := origY[y*w:]
		for x := 0; x < w; x++ {
			sx := x + dxW
			if sx < 0 {
				sx = 0
			} else if sx >= w {
				sx = w - 1
			}
			dRow[x] = sRow[sx]
		}
	}

	bitPos := 0
	nextBit := func() byte {
		bi := bitPos >> 3
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}

	for my := 0; my < rows16; my++ {
		py := my * 16
		cy0 := my * 8
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			cx0 := mx * 8
			// 4 bits in Y via pure smooth horizontal frosted-glass cosine flutes (exact DCT(1,0)!)
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					amp := 26.0
					if nextBit() == 0 {
						amp = -26.0
					}
					v3ApplySmoothCosine(Y, w, px+sx*8, py+sy*8, amp, 16, 235, true)
				}
			}
			// 2 bits in U/V via smooth cosine chromatic glass refraction
			ampU := 20.0
			if nextBit() == 0 {
				ampU = -20.0
			}
			ampV := 20.0
			if nextBit() == 0 {
				ampV = -20.0
			}
			v3ApplySmoothCosine(U, uvW, cx0, cy0, ampU, 16, 240, true)
			v3ApplySmoothCosine(V, uvW, cx0, cy0, ampV, 16, 240, true)
		}
	}
}

func v3DecodeGlass(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	evalCosH := func(plane []byte, stride, x0, y0 int) float64 {
		var dot float64
		for dy := 0; dy < 8; dy++ {
			row := plane[(y0+dy)*stride+x0:]
			for dx := 0; dx < 8; dx++ {
				dot += float64(row[dx]) * dctCos8[dx]
			}
		}
		return dot
	}
	for my := 0; my < rows16; my++ {
		py := my * 16
		cy0 := my * 8
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			cx0 := mx * 8
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					if evalCosH(Y, w, px+sx*8, py+sy*8) >= 0 {
						putBit(1)
					} else {
						putBit(0)
					}
				}
			}
			if evalCosH(U, uvW, cx0, cy0) >= 0 {
				putBit(1)
			} else {
				putBit(0)
			}
			if evalCosH(V, uvW, cx0, cy0) >= 0 {
				putBit(1)
			} else {
				putBit(0)
			}
		}
	}
	return out
}

// --- 6. ABERRAÇÃO CROMÁTICA / GLITCH CYBERPUNK 3D ANÁGLIFO (8.0x VHS: 16x8 2b Y + 4b shifted RGB chroma) ---
func v3AnaglyphCap(w, h int) int { return ((w / 16) * (h / 16) * 8) / 8 }

func v3EncodeAnaglyph(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW, uvH := w/2, h/2
	cols16, rows16 := w/16, h/16

	// Real 3D Anaglyph / Cyberpunk chromatic aberration: shift U (cyan/blue) left & V (red/magenta) right + neon edge boost!
	origU := append([]byte(nil), U...)
	origV := append([]byte(nil), V...)
	shiftPx := 5 + int(math.Round(2.0*math.Sin(float64(fi)*0.5)))
	for cy := 0; cy < uvH; cy++ {
		off := cy * uvW
		// Occasional horizontal cyberpunk glitch tear on 2 thin bands
		bandShift := shiftPx
		if (cy+fi*7)%97 < 4 {
			bandShift = shiftPx + 9
		}
		for cx := 0; cx < uvW; cx++ {
			sxU := cx + bandShift
			if sxU >= uvW {
				sxU = uvW - 1
			}
			sxV := cx - bandShift
			if sxV < 0 {
				sxV = 0
			}
			// Boost cyan/magenta fringe contrast around high-contrast edges
			edge := math.Abs(float64(Y[(cy*2)*w+cx*2]) - float64(Y[(cy*2)*w+minInt(w-1, cx*2+6)]))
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
		if bi >= len(raw) {
			bitPos++
			return 0
		}
		b := (raw[bi] >> uint(7-(bitPos&7))) & 1
		bitPos++
		return b
	}
	next2 := func() byte { return (nextBit() << 1) | nextBit() }

	for my := 0; my < rows16; my++ {
		py := my * 16
		cy0 := my * 8
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			cx0 := mx * 8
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

func v3DecodeAnaglyph(src *YUVFrame, rawLen int) []byte {
	return decodeStealthCRTGrid(src, 0, 0, src.Width, src.Height, rawLen)
}

// --- 7. NEVASCA / BRASAS / POEIRA CÓSMICA (4.0x VHS: 16x16 16-pos Particle PPM, 90% image untouched!) ---
func v3SnowCap(w, h int) int { return ((w / 16) * (h / 16) * 4) / 8 }

func v3SnowSlotCenter(mx, my, sym int) (int, int) {
	// 4x4 grid of 4x4 sub-slots inside each 16x16 cell -> 16 exact positions = 4 bits/snowflake!
	// Deterministic slight jitter per cell keeps organic natural snowfall feel with zero grid lines!
	sx := (sym & 3) * 4 + 2
	sy := (sym >> 2) * 4 + 2
	return sx, sy
}

func v3EncodeSnow(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	uvW := w / 2
	cols16, rows16 := w/16, h/16

	bitPos := 0
	next4 := func() int {
		var sym int
		for k := 0; k < 4; k++ {
			bi := bitPos >> 3
			var b int
			if bi < len(raw) {
				b = int((raw[bi] >> uint(7-(bitPos&7))) & 1)
			}
			sym = (sym << 1) | b
			bitPos++
		}
		return sym
	}

	for my := 0; my < rows16; my++ {
		py := my * 16
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
			sym := next4() // 0..15

			// Compute cell mean & softly cap competing bright spikes on non-winning 4x4 slots
			// so host stays ~90% clean while the glowing snowflake/ember ALWAYS wins argmax!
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
			// Gently limit bright background inside cell to 168 so luminous snow/ember (+65) always pops!
			capHi := math.Min(168.0, cellMean+16.0)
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

			// Stamp glowing icy-white / warm-ember circular flake inside winning 4x4 slot!
			qx, qy := (sym&3)*4, (sym>>2)*4
			target := math.Min(235.0, math.Max(195.0, capHi+62.0))
			isEmber := ((mx*7 + my*13 + fi) % 3) == 0
			for dy := 0; dy < 4; dy++ {
				row := Y[(py+qy+dy)*w+px+qx:]
				for dx := 0; dx < 4; dx++ {
					r := math.Hypot(float64(dx)-1.5, float64(dy)-1.5)
					glow := math.Exp(-r * r / 2.6)
					base := math.Min(float64(row[dx]), capHi)
					row[dx] = v2ClampByte(base+(target-base)*glow, 16, 235)
				}
			}
			// Subtle icy-cyan snow / warm-gold ember sparkle on just the flake's 2x2 chroma pixels!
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

func v3DecodeSnow(src *YUVFrame, rawLen int) []byte {
	w, h := src.Width, src.Height
	Y := src.YPlane()
	cols16, rows16 := w/16, h/16
	out := make([]byte, rawLen)
	bitPos := 0
	putBit := func(b byte) {
		if (bitPos>>3) < len(out) && b != 0 {
			out[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}
	for my := 0; my < rows16; my++ {
		py := my * 16
		for mx := 0; mx < cols16; mx++ {
			px := mx * 16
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
			for k := 3; k >= 0; k-- {
				putBit(byte((bestS >> uint(k)) & 1))
			}
		}
	}
	return out
}

func TestMasksV3All7Lab(t *testing.T) {
	if os.Getenv("YTCLOUD_MASKS_V3_LAB") == "" {
		t.Skip("set YTCLOUD_MASKS_V3_LAB=1 to run Masks V3 7-paradigm FFmpeg lab")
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

	type mSpec struct {
		code string
		name string
		cap  func(w, h int) int
		enc  func(dst, host *YUVFrame, raw []byte, fi int)
		dec  func(src *YUVFrame, rawLen int) []byte
	}
	specs := []mSpec{
		{"lab-cctv", "CCTV / Visao Noturna (10x VHS)", v3CCTVCap, v3EncodeCCTV, v3DecodeCCTV},
		{"lab-thermal", "Camera Termica FLIR (8x VHS)", v3ThermalCap, v3EncodeThermal, v3DecodeThermal},
		{"lab-halftone", "Reticula HQ / Halftone (8x VHS)", v3HalftoneCap, v3EncodeHalftone, v3DecodeHalftone},
		{"lab-dither", "Dither Obra Dinn (12x VHS)", v3DitherCap, v3EncodeDither, v3DecodeDither},
		{"lab-glass", "Vidro Canelado / Agua DCT (6x VHS)", v3GlassCap, v3EncodeGlass, v3DecodeGlass},
		{"lab-anaglyph", "Aberracao Cromatica 3D (8x VHS)", v3AnaglyphCap, v3EncodeAnaglyph, v3DecodeAnaglyph},
		{"lab-snow", "Nevasca / Brasas / Poeira (4x VHS)", v3SnowCap, v3EncodeSnow, v3DecodeSnow},
	}

	rs := GetRSCodec(179) // 30% FEC
	tmpDir := t.TempDir()
	refVHSRaw := stealthTotalBytes("stealth-vhs", w, h)

	// 4 columns x 2 rows contact sheet (7 new masks + Original Reference in bottom-right slot 7!)
	const tileW, tileH = 384, 216
	const gifFrames = 10
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*4, tileH*2))
	gifAnim := &gif.GIF{}
	gifCanvas := make([]*image.RGBA, gifFrames)
	origTile := yuvToRGBA(host, tileW, tileH)
	for g := 0; g < gifFrames; g++ {
		gifCanvas[g] = image.NewRGBA(image.Rect(0, 0, tileW*4, tileH*2))
		draw.Draw(gifCanvas[g], image.Rect(3*tileW, tileH, 4*tileW, 2*tileH), origTile, image.Point{}, draw.Src)
	}
	draw.Draw(sheet, image.Rect(3*tileW, tileH, 4*tileW, 2*tileH), origTile, image.Point{}, draw.Src)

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
			ox, oy := (si%4)*tileW, (si/4)*tileH
			if fi == 2 {
				tile := yuvToRGBA(fr, tileW, tileH)
				draw.Draw(sheet, image.Rect(ox, oy, ox+tileW, oy+tileH), tile, image.Point{}, draw.Src)
			}
			if fi < gifFrames {
				tile := yuvToRGBA(fr, tileW, tileH)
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
		if f, err := os.Create(filepath.Join(artDir, "masks_v3_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
		for g := 0; g < gifFrames; g++ {
			palImg := image.NewPaletted(gifCanvas[g].Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(palImg, palImg.Bounds(), gifCanvas[g], image.Point{})
			gifAnim.Image = append(gifAnim.Image, palImg)
			gifAnim.Delay = append(gifAnim.Delay, 10)
		}
		if f, err := os.Create(filepath.Join(artDir, "masks_v3_motion.gif")); err == nil {
			_ = gif.EncodeAll(f, gifAnim)
			_ = f.Close()
		}
	}
}
