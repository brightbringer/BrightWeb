package codec

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"image"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"ytcloud/internal/media"
	"ytcloud/internal/sysutil"
)

// ============================================================================
// CHROMA KEY / GREEN SCREEN FOREGROUND OVERLAY LAB
// Real YouTube Shorts green-screen video composited IN FRONT of 4 optical data
// backgrounds with 100% blind per-frame dynamic silhouette decoding!
// ============================================================================

const (
	ckCols16 = 80 // 1280 / 16
	ckRows16 = 45 // 720 / 16
	ckTotalM = ckCols16 * ckRows16
)

// Perimeter header ring: 255 evenly strided 16x16 macroblocks from top 2 rows (160)
// and bottom 2 rows (160) = 320 border candidates -> 255 RS(255,179) bytes.
// Even if a foreground subject overlaps up to 38 perimeter blocks, RS recovers 100%!
var (
	ckHeaderMBs    [255]int
	ckIsHeaderMB   [ckTotalM]bool
	ckPayloadOrder []int
)

func init() {
	var cands []int
	for my := 0; my < 2; my++ {
		for mx := 0; mx < ckCols16; mx++ {
			cands = append(cands, my*ckCols16+mx)
		}
	}
	for my := ckRows16 - 2; my < ckRows16; my++ {
		for mx := 0; mx < ckCols16; mx++ {
			cands = append(cands, my*ckCols16+mx)
		}
	}
	for i := 0; i < 255; i++ {
		idx := (i * len(cands)) / 255
		mb := cands[idx]
		ckHeaderMBs[i] = mb
		ckIsHeaderMB[mb] = true
	}
	ckPayloadOrder = make([]int, 0, ckTotalM-255)
	for mb := 0; mb < ckTotalM; mb++ {
		if !ckIsHeaderMB[mb] {
			ckPayloadOrder = append(ckPayloadOrder, mb)
		}
	}
}

type ckForegroundFrame struct {
	w, h  int
	alpha []float32 // 0 = pure green (data), 1 = solid foreground subject
	fgY   []byte    // despilled foreground Y
	fgU   []byte    // despilled foreground U (w/2 x h/2)
	fgV   []byte    // despilled foreground V (w/2 x h/2)
	mask  []byte    // 1 = free for optical data (with safety margin), 0 = occupied
	freeN int       // count of free payload candidate MBs
}

func ckCRC16(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if (crc & 0x8000) != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func ckExtractForeground(src *YUVFrame, marginPx int) *ckForegroundFrame {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	cw := w / 2
	ch := h / 2

	// Auto-detect green-screen key color from the top-left 16x16 corner (chroma U, V)
	var sumU, sumV float64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			sumU += float64(U[y*cw+x])
			sumV += float64(V[y*cw+x])
		}
	}
	keyU := sumU / 64.0
	keyV := sumV / 64.0

	alpha := make([]float32, w*h)
	fgY := make([]byte, w*h)
	fgR := make([]float32, w*h)
	fgG := make([]float32, w*h)
	fgB := make([]float32, w*h)

	// Chroma-key extraction with bilinear UV sampling + green despill
	const threshLo = 30.0
	const threshHi = 62.0

	for y := 0; y < h; y++ {
		fy := float64(y)/2.0 - 0.25
		if fy < 0 {
			fy = 0
		}
		if fy > float64(ch-1) {
			fy = float64(ch - 1)
		}
		y0 := int(fy)
		y1 := y0 + 1
		if y1 >= ch {
			y1 = ch - 1
		}
		wy := fy - float64(y0)
		rowY := Y[y*w:]
		for x := 0; x < w; x++ {
			fx := float64(x)/2.0 - 0.25
			if fx < 0 {
				fx = 0
			}
			if fx > float64(cw-1) {
				fx = float64(cw - 1)
			}
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= cw {
				x1 = cw - 1
			}
			wx := fx - float64(x0)

			u00 := float64(U[y0*cw+x0])
			u10 := float64(U[y0*cw+x1])
			u01 := float64(U[y1*cw+x0])
			u11 := float64(U[y1*cw+x1])
			uVal := (1-wy)*((1-wx)*u00+wx*u10) + wy*((1-wx)*u01+wx*u11)

			v00 := float64(V[y0*cw+x0])
			v10 := float64(V[y0*cw+x1])
			v01 := float64(V[y1*cw+x0])
			v11 := float64(V[y1*cw+x1])
			vVal := (1-wy)*((1-wx)*v00+wx*v10) + wy*((1-wx)*v01+wx*v11)

			distUV := math.Hypot(uVal-keyU, vVal-keyV)
			a := (distUV - threshLo) / (threshHi - threshLo)
			if a <= 0 {
				a = 0
			} else if a >= 1 {
				a = 1
			} else {
				// Smoothstep for crisp anti-aliased fur edges
				a = a * a * (3.0 - 2.0*a)
			}

			idx := y*w + x
			alpha[idx] = float32(a)
			if a <= 0 {
				continue
			}

			// BT.601 YUV -> RGB
			yf := float64(rowY[x]) - 16.0
			uf := uVal - 128.0
			vf := vVal - 128.0
			r := 1.164*yf + 1.596*vf
			g := 1.164*yf - 0.392*uf - 0.813*vf
			b := 1.164*yf + 2.017*uf
			if r < 0 {
				r = 0
			} else if r > 255 {
				r = 255
			}
			if g < 0 {
				g = 0
			} else if g > 255 {
				g = 255
			}
			if b < 0 {
				b = 0
			} else if b > 255 {
				b = 255
			}

			// Green Despill: eliminate green bounce/halo on white fur edges
			maxRB := math.Max(r, b)
			if g > maxRB {
				spill := g - maxRB
				// Stronger despill near semi-transparent fur boundary
				despillAmt := 0.92
				if a < 0.95 {
					despillAmt = 1.0
				}
				g -= spill * despillAmt
				// Gentle luma preservation so fur edges stay bright & fluffy
				r = math.Min(255, r+spill*0.18)
				b = math.Min(255, b+spill*0.18)
			}

			fgR[idx] = float32(r)
			fgG[idx] = float32(g)
			fgB[idx] = float32(b)
			// Convert despilled RGB back to BT.601 Y
			yOut := 16.0 + 0.257*r + 0.504*g + 0.098*b
			fgY[idx] = v2ClampByte(yOut, 16, 235)
		}
	}

	// Build despilled 4:2:0 U/V planes (weighted by foreground alpha!)
	fgU := make([]byte, cw*ch)
	fgV := make([]byte, cw*ch)
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			var rS, gS, bS, wS float64
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					idx := (cy*2+dy)*w + (cx*2 + dx)
					wt := float64(alpha[idx])
					if wt > 0 {
						rS += float64(fgR[idx]) * wt
						gS += float64(fgG[idx]) * wt
						bS += float64(fgB[idx]) * wt
						wS += wt
					}
				}
			}
			if wS > 0 {
				r := rS / wS
				g := gS / wS
				b := bS / wS
				uOut := 128.0 - 0.148*r - 0.291*g + 0.439*b
				vOut := 128.0 + 0.439*r - 0.368*g - 0.071*b
				fgU[cy*cw+cx] = v2ClampByte(uOut, 16, 240)
				fgV[cy*cw+cx] = v2ClampByte(vOut, 16, 240)
			} else {
				fgU[cy*cw+cx] = 128
				fgV[cy*cw+cx] = 128
			}
		}
	}

	// Build 80x45 macroblock availability mask with pixel safety margin
	mask := make([]byte, ckTotalM)
	freeN := 0
	for my := 0; my < ckRows16; my++ {
		yMin := my*16 - marginPx
		if yMin < 0 {
			yMin = 0
		}
		yMax := my*16 + 15 + marginPx
		if yMax >= h {
			yMax = h - 1
		}
		for mx := 0; mx < ckCols16; mx++ {
			xMin := mx*16 - marginPx
			if xMin < 0 {
				xMin = 0
			}
			xMax := mx*16 + 15 + marginPx
			if xMax >= w {
				xMax = w - 1
			}
			clean := true
			for y := yMin; y <= yMax && clean; y++ {
				rowA := alpha[y*w:]
				for x := xMin; x <= xMax; x++ {
					if rowA[x] > 0.025 {
						clean = false
						break
					}
				}
			}
			mb := my*ckCols16 + mx
			if clean {
				mask[mb] = 1
				if !ckIsHeaderMB[mb] {
					freeN++
				}
			}
		}
	}

	return &ckForegroundFrame{
		w: w, h: h,
		alpha: alpha,
		fgY:   fgY, fgU: fgU, fgV: fgV,
		mask:  mask,
		freeN: freeN,
	}
}

// Composite despilled foreground smoothly over modulated optical background
func ckCompositeForeground(dst *YUVFrame, fg *ckForegroundFrame) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	cw, ch := w/2, h/2
	for i, a := range fg.alpha {
		if a <= 0 {
			continue
		}
		if a >= 0.999 {
			Y[i] = fg.fgY[i]
		} else {
			bg := float32(Y[i])
			f := float32(fg.fgY[i])
			Y[i] = v2ClampByte(float64(bg*(1-a)+f*a), 16, 235)
		}
	}
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			a := (fg.alpha[(cy*2)*w+cx*2] + fg.alpha[(cy*2)*w+cx*2+1] +
				fg.alpha[(cy*2+1)*w+cx*2] + fg.alpha[(cy*2+1)*w+cx*2+1]) * 0.25
			if a <= 0 {
				continue
			}
			ci := cy*cw + cx
			if a >= 0.999 {
				U[ci] = fg.fgU[ci]
				V[ci] = fg.fgV[ci]
			} else {
				U[ci] = v2ClampByte(float64(float32(U[ci])*(1-a)+float32(fg.fgU[ci])*a), 16, 240)
				V[ci] = v2ClampByte(float64(float32(V[ci])*(1-a)+float32(fg.fgV[ci])*a), 16, 240)
			}
		}
	}
}

// Pack 80x45 silhouette mask into 179-byte RS(255,179) header payload
func ckPackMapHeader(frameIdx, payloadLen int, mask []byte) []byte {
	hdr := make([]byte, 179)
	hdr[0] = 'C'
	hdr[1] = 'K'
	binary.BigEndian.PutUint16(hdr[2:4], uint16(frameIdx))
	binary.BigEndian.PutUint16(hdr[4:6], uint16(payloadLen))

	// Pack 3600 bits -> 450 bytes
	rawBits := make([]byte, (ckTotalM+7)/8)
	for i := 0; i < ckTotalM; i++ {
		if mask[i] != 0 {
			rawBits[i>>3] |= 1 << uint(7-(i&7))
		}
	}

	// Compress with flate (best compression)
	var cbuf bytes.Buffer
	fw, _ := flate.NewWriter(&cbuf, flate.BestCompression)
	_, _ = fw.Write(rawBits)
	_ = fw.Close()
	comp := cbuf.Bytes()

	if len(comp) <= 169 {
		hdr[6] = 0 // mode 0: flate 80x45
		hdr[7] = byte(len(comp))
		copy(hdr[8:], comp)
	} else {
		// Guaranteed fallback: coarse 40x23 (32x32 blocks = 115 bytes raw, ALWAYS <= 169B!)
		hdr[6] = 1
		hdr[7] = 115
		bit := 0
		for cy := 0; cy < 23; cy++ {
			for cx := 0; cx < 40; cx++ {
				allFree := true
				for dy := 0; dy < 2; dy++ {
					my := cy*2 + dy
					if my >= ckRows16 {
						continue
					}
					for dx := 0; dx < 2; dx++ {
						mx := cx*2 + dx
						if mask[my*ckCols16+mx] == 0 {
							allFree = false
						}
					}
				}
				if allFree {
					hdr[8+(bit>>3)] |= 1 << uint(7-(bit&7))
				}
				bit++
			}
		}
	}
	crc := ckCRC16(hdr[:177])
	binary.BigEndian.PutUint16(hdr[177:179], crc)
	return hdr
}

// Blindly unpack 179-byte silhouette map header
func ckUnpackMapHeader(hdr []byte) (frameIdx, payloadLen int, mask []byte, ok bool) {
	if len(hdr) < 179 || hdr[0] != 'C' || hdr[1] != 'K' {
		return 0, 0, nil, false
	}
	wantCRC := binary.BigEndian.Uint16(hdr[177:179])
	if ckCRC16(hdr[:177]) != wantCRC {
		return 0, 0, nil, false
	}
	frameIdx = int(binary.BigEndian.Uint16(hdr[2:4]))
	payloadLen = int(binary.BigEndian.Uint16(hdr[4:6]))
	mode := hdr[6]
	mLen := int(hdr[7])
	if mLen > 169 {
		return 0, 0, nil, false
	}
	mask = make([]byte, ckTotalM)
	if mode == 0 {
		fr := flate.NewReader(bytes.NewReader(hdr[8 : 8+mLen]))
		rawBits, err := io.ReadAll(fr)
		_ = fr.Close()
		if err != nil || len(rawBits) < (ckTotalM+7)/8 {
			return 0, 0, nil, false
		}
		for i := 0; i < ckTotalM; i++ {
			if (rawBits[i>>3]>>uint(7-(i&7)))&1 != 0 {
				mask[i] = 1
			}
		}
		return frameIdx, payloadLen, mask, true
	}
	// Mode 1: coarse 40x23
	bit := 0
	for cy := 0; cy < 23; cy++ {
		for cx := 0; cx < 40; cx++ {
			free := (hdr[8+(bit>>3)]>>uint(7-(bit&7)))&1 != 0
			if free {
				for dy := 0; dy < 2; dy++ {
					my := cy*2 + dy
					if my >= ckRows16 {
						continue
					}
					for dx := 0; dx < 2; dx++ {
						mx := cx*2 + dx
						mask[my*ckCols16+mx] = 1
					}
				}
			}
			bit++
		}
	}
	return frameIdx, payloadLen, mask, true
}

// --- Macroblock-level Optical Modulators (16x16 MB = four 8x8 cells) ---

// 1) MATRIX 4x4 2-TONE (16x VHS: 2 bytes/MB for payload; 1 byte/MB 2x-repeated for header!)
func ckWriteMBMatrix2B(Y []byte, stride, mx, my int, b0, b1 byte) {
	px, py := mx*16, my*16
	bits := (uint16(b0) << 8) | uint16(b1)
	for idx := 0; idx < 16; idx++ {
		cx := (idx & 3) * 4
		cy := (idx >> 2) * 4
		var lv byte = 34
		if (bits>>uint(15-idx))&1 != 0 {
			lv = 222
		}
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+cy+dy)*stride+px+cx:]
			row[0], row[1], row[2], row[3] = lv, lv, lv, lv
		}
	}
}

func ckReadMBMatrix2B(Y []byte, stride, mx, my int) (byte, byte) {
	px, py := mx*16, my*16
	var bits uint16
	for idx := 0; idx < 16; idx++ {
		cx := (idx & 3) * 4
		cy := (idx >> 2) * 4
		sum := 0
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+cy+dy)*stride+px+cx:]
			sum += int(row[0]) + int(row[1]) + int(row[2]) + int(row[3])
		}
		if sum >= 16*128 {
			bits |= 1 << uint(15-idx)
		}
	}
	return byte(bits >> 8), byte(bits & 0xFF)
}

// Header MB for Matrix: stores 1 byte in 16x16 using 2x repetition across 4x4 cells (visually identical!)
func ckWriteMBMatrixHdr1B(Y []byte, stride, mx, my int, b byte) {
	ckWriteMBMatrix2B(Y, stride, mx, my, b, b^0x55)
}

func ckReadMBMatrixHdr1B(Y []byte, stride, mx, my int) byte {
	px, py := mx*16, my*16
	var out byte
	for bit := 0; bit < 8; bit++ {
		// Average soft decision of cell[bit] and inverted/uninverted cell[bit+8]
		c0x, c0y := (bit&3)*4, (bit>>2)*4
		c1x, c1y := ((bit+8)&3)*4, ((bit+8)>>2)*4
		s0, s1 := 0, 0
		for dy := 0; dy < 4; dy++ {
			r0 := Y[(py+c0y+dy)*stride+px+c0x:]
			r1 := Y[(py+c1y+dy)*stride+px+c1x:]
			s0 += int(r0[0]) + int(r0[1]) + int(r0[2]) + int(r0[3])
			s1 += int(r1[0]) + int(r1[1]) + int(r1[2]) + int(r1[3])
		}
		d0 := float64(s0)/16.0 - 128.0
		d1 := float64(s1)/16.0 - 128.0
		if (0x55>>uint(7-bit))&1 != 0 {
			d1 = -d1
		}
		if d0+d1 >= 0 {
			out |= 1 << uint(7-bit)
		}
	}
	return out
}

// 2) ORTHOGONAL HATCH 8x8 2-BIT (8x VHS: 1 byte/MB across four 8x8 cells)
func ckWriteMBHatch1B(Y []byte, stride, mx, my int, b byte, amp, contrast, lift float64) {
	px, py := mx*16, my*16
	for k := 0; k < 4; k++ {
		sym := int((b >> uint(6-k*2)) & 3)
		sx := px + (k&1)*8
		sy := py + (k>>1)*8
		applyOrthogonalHatch4(Y, stride, sx, sy, hatchFine4, sym, amp, contrast, lift)
	}
}

func ckReadMBHatch1B(Y []byte, stride, mx, my int) byte {
	px, py := mx*16, my*16
	var out byte
	for k := 0; k < 4; k++ {
		sx := px + (k&1)*8
		sy := py + (k>>1)*8
		var dots [4]float64
		for dy := 0; dy < 8; dy++ {
			row := Y[(sy+dy)*stride+sx:]
			for dx := 0; dx < 8; dx++ {
				v := float64(row[dx])
				i := dy*8 + dx
				dots[0] += v * hatchFine4[0][i]
				dots[1] += v * hatchFine4[1][i]
				dots[2] += v * hatchFine4[2][i]
				dots[3] += v * hatchFine4[3][i]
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
		out |= byte(bestT) << uint(6-k*2)
	}
	return out
}

// 3) BEN-DAY HALFTONE POP-ART 8x8 PPM (8x VHS: 1 byte/MB across four 8x8 cells)
func ckWriteMBHalftone1B(Y []byte, stride, mx, my int, b byte) {
	px, py := mx*16, my*16
	for k := 0; k < 4; k++ {
		sym := int((b >> uint(6-k*2)) & 3)
		sx := px + (k&1)*8
		sy := py + (k>>1)*8
		var sum float64
		for dy := 0; dy < 8; dy++ {
			row := Y[(sy+dy)*stride+sx:]
			for dx := 0; dx < 8; dx++ {
				sum += float64(row[dx])
			}
		}
		mean := sum / 64.0
		// Vibrant comic paper + crisp Ben-Day dot in chosen 4x4 quadrant (sym 0..3)
		qx := (sym & 1) * 4
		qy := (sym >> 1) * 4
		paper := v2ClampByte(mean*0.62+92.0, 148, 228)
		ink := v2ClampByte(mean*0.52-18.0, 20, 96)
		cx := float64(qx) + 1.5
		cy := float64(qy) + 1.5
		for dy := 0; dy < 8; dy++ {
			row := Y[(sy+dy)*stride+sx:]
			for dx := 0; dx < 8; dx++ {
				d := math.Hypot(float64(dx)-cx, float64(dy)-cy)
				if d <= 1.85 {
					row[dx] = ink
				} else if d <= 2.35 {
					t := (d - 1.85) / 0.50
					row[dx] = v2ClampByte(float64(ink)*(1-t)+float64(paper)*t, 16, 235)
				} else {
					row[dx] = paper
				}
			}
		}
	}
}

func ckReadMBHalftone1B(Y []byte, stride, mx, my int) byte {
	px, py := mx*16, my*16
	var out byte
	for k := 0; k < 4; k++ {
		sx := px + (k&1)*8
		sy := py + (k>>1)*8
		bestQ := 0
		minSum := 1e9
		for q := 0; q < 4; q++ {
			qx := (q & 1) * 4
			qy := (q >> 1) * 4
			var s float64
			for dy := 0; dy < 4; dy++ {
				row := Y[(sy+qy+dy)*stride+sx+qx:]
				s += float64(row[0]) + float64(row[1]) + float64(row[2]) + float64(row[3])
			}
			if s < minSum {
				minSum = s
				bestQ = q
			}
		}
		out |= byte(bestQ) << uint(6-k*2)
	}
	return out
}

// Procedural Pop-Art rotating comic sunburst background (for Halftone mode)
func ckRenderPopArtSunburst(dst *YUVFrame, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	cw, ch := w/2, h/2
	cx, cy := float64(w)*0.5, float64(h)*0.55
	rot := float64(fi) * 0.045
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			ang := math.Atan2(float64(y)-cy, float64(x)-cx) + rot
			ray := math.Sin(ang * 12.0)
			if ray >= 0 {
				Y[y*w+x] = 205
			} else {
				Y[y*w+x] = 148
			}
		}
	}
	for y := 0; y < ch; y++ {
		for x := 0; x < cw; x++ {
			ang := math.Atan2(float64(y*2)-cy, float64(x*2)-cx) + rot
			ray := math.Sin(ang * 12.0)
			if ray >= 0 {
				// Pop-Art sunny yellow-orange
				U[y*cw+x] = 74
				V[y*cw+x] = 158
			} else {
				// Pop-Art vibrant magenta-coral
				U[y*cw+x] = 128
				V[y*cw+x] = 198
			}
		}
	}
}

// Procedural CAD Blueprint background (subtle moving geometric schematic + grid)
func ckRenderBlueprintBG(dst *YUVFrame, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	for i := range U {
		U[i] = 178
		V[i] = 92
	}
	cx, cy := float64(w)*0.5, float64(h)*0.45
	phase := float64(fi) * 0.12
	for y := 0; y < h; y++ {
		row := Y[y*w:]
		for x := 0; x < w; x++ {
			base := 76.0
			if x%64 == 0 || y%64 == 0 {
				base += 46.0
			} else if x%16 == 0 || y%16 == 0 {
				base += 14.0
			}
			r := math.Hypot(float64(x)-cx, float64(y)-cy)
			// Concentric radar / architectural compass rings
			ring := math.Abs(math.Sin(r*0.028 - phase))
			if ring > 0.96 {
				base += 58.0
			}
			row[x] = v2ClampByte(base, 36, 224)
		}
	}
}

func TestChromaKeyLab(t *testing.T) {
	if os.Getenv("YTCLOUD_CHROMAKEY_LAB") == "" {
		t.Skip("set YTCLOUD_CHROMAKEY_LAB=1 to run Chroma Key Lab")
	}
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	const w, h, nFrames, fps = 1280, 720, 20, 15
	srcMP4 := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652\scratch\greenscreen_short.mp4`
	if _, err := os.Stat(srcMP4); err != nil {
		t.Fatalf("green-screen video missing at %s: %v", srcMP4, err)
	}

	// Decode 20 real frames @ 15fps from the YouTube Shorts video!
	// Smart framing: crop vertical green margins (1080x960 around the 4 dancing kittens),
	// scale to 810x720 (exact aspect ratio!), pad to 1280x720 with pure #00FF00 green.
	vf := "fps=15,crop=1080:960:0:460,scale=810:720:flags=lanczos,pad=1280:720:235:0:color=#00FF00"
	decFG := exec.Command(tools.FFmpegPath,
		"-loglevel", "error",
		"-ss", "1.0",
		"-i", srcMP4,
		"-vf", vf,
		"-frames:v", fmt.Sprintf("%d", nFrames),
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(decFG, true)
	rawFG, err := decFG.Output()
	if err != nil {
		t.Fatalf("decode green-screen failed: %v", err)
	}
	frSize := w * h * 3 / 2
	if len(rawFG) < nFrames*frSize {
		t.Fatalf("got only %d frames from green-screen", len(rawFG)/frSize)
	}

	fgFrames := make([]*ckForegroundFrame, nFrames)
	tmpFG := NewYUVFrame(w, h)
	sumFreePct := 0.0
	for fi := 0; fi < nFrames; fi++ {
		copy(tmpFG.Buf, rawFG[fi*frSize:(fi+1)*frSize])
		fg := ckExtractForeground(tmpFG, 6)
		fgFrames[fi] = fg
		sumFreePct += 100.0 * float64(fg.freeN) / float64(len(ckPayloadOrder))
	}
	t.Logf("Loaded %d real dancing-kitten frames (1280x720@15fps) | Avg free data area = %.1f%% (of %d payload MBs)",
		nFrames, sumFreePct/float64(nFrames), len(ckPayloadOrder))

	type ckMode struct {
		code      string
		name      string
		bytesPerM int
		prepBG    func(dst *YUVFrame, fi int)
		writeHdr  func(Y []byte, stride, mx, my int, b byte)
		readHdr   func(Y []byte, stride, mx, my int) byte
		writePay  func(Y []byte, stride, mx, my int, data []byte)
		readPay   func(Y []byte, stride, mx, my int, dst []byte)
	}

	modes := []ckMode{
		{
			code:      "ck-matrix",
			name:      "1. Dados Brutos Matrix 4x4 (16x VHS)",
			bytesPerM: 2,
			prepBG: func(dst *YUVFrame, fi int) {
				// Crisp cyber-slate tint behind the fluffy kittens
				U, V := dst.UPlane(), dst.VPlane()
				for i := range U {
					U[i] = 134
					V[i] = 122
				}
			},
			writeHdr: ckWriteMBMatrixHdr1B,
			readHdr:  ckReadMBMatrixHdr1B,
			writePay: func(Y []byte, stride, mx, my int, d []byte) { ckWriteMBMatrix2B(Y, stride, mx, my, d[0], d[1]) },
			readPay: func(Y []byte, stride, mx, my int, d []byte) {
				d[0], d[1] = ckReadMBMatrix2B(Y, stride, mx, my)
			},
		},
		{
			code:      "ck-fractal",
			name:      "2. Arte Fractal DeepDream (8x VHS)",
			bytesPerM: 1,
			prepBG: func(dst *YUVFrame, fi int) {
				RenderProceduralArt(dst, fi*3+10, 0xCAFEBABE, ArtThemeDeepDreamL2, 34, 222, true)
			},
			writeHdr: func(Y []byte, stride, mx, my int, b byte) {
				ckWriteMBHatch1B(Y, stride, mx, my, b, 46.0, 0.80, 22.0)
			},
			readHdr: ckReadMBHatch1B,
			writePay: func(Y []byte, stride, mx, my int, d []byte) {
				ckWriteMBHatch1B(Y, stride, mx, my, d[0], 46.0, 0.80, 22.0)
			},
			readPay: func(Y []byte, stride, mx, my int, d []byte) { d[0] = ckReadMBHatch1B(Y, stride, mx, my) },
		},
		{
			code:      "ck-halftone",
			name:      "3. Reticula HQ Pop-Art (8x VHS)",
			bytesPerM: 1,
			prepBG:    ckRenderPopArtSunburst,
			writeHdr:  ckWriteMBHalftone1B,
			readHdr:   ckReadMBHalftone1B,
			writePay:  func(Y []byte, stride, mx, my int, d []byte) { ckWriteMBHalftone1B(Y, stride, mx, my, d[0]) },
			readPay:   func(Y []byte, stride, mx, my int, d []byte) { d[0] = ckReadMBHalftone1B(Y, stride, mx, my) },
		},
		{
			code:      "ck-blueprint",
			name:      "4. Blueprint Tecnico CAD (8x VHS)",
			bytesPerM: 1,
			prepBG:    ckRenderBlueprintBG,
			writeHdr: func(Y []byte, stride, mx, my int, b byte) {
				ckWriteMBHatch1B(Y, stride, mx, my, b, 44.0, 1.0, 0.0)
			},
			readHdr: ckReadMBHatch1B,
			writePay: func(Y []byte, stride, mx, my int, d []byte) {
				ckWriteMBHatch1B(Y, stride, mx, my, d[0], 44.0, 1.0, 0.0)
			},
			readPay: func(Y []byte, stride, mx, my int, d []byte) { d[0] = ckReadMBHatch1B(Y, stride, mx, my) },
		},
	}

	rs := GetRSCodec(179) // 30% FEC (corrects up to 38 bytes per 255-byte block)
	tmpDir := t.TempDir()

	// 2x2 HD preview (640x360 per tile -> 1280x720 total) + 16-frame dancing GIF!
	const tileW, tileH = 640, 360
	const gifFrames = 16
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	gifCanvas := make([]*image.RGBA, gifFrames)
	for g := 0; g < gifFrames; g++ {
		gifCanvas[g] = image.NewRGBA(image.Rect(0, 0, tileW*2, tileH*2))
	}

	for mi, md := range modes {
		origPayloads := make([][]byte, nFrames)
		origCodewords := make([][]byte, nFrames)
		totalPayloadBytes := 0
		rawYUVPath := filepath.Join(tmpDir, md.code+".yuv")
		var yuvBuf bytes.Buffer
		fr := NewYUVFrame(w, h)

		for fi := 0; fi < nFrames; fi++ {
			fg := fgFrames[fi]
			rawCap := fg.freeN * md.bytesPerM
			numBlocks := rawCap / 255
			payloadLen := numBlocks * 179
			totalPayloadBytes += payloadLen

			pl := make([]byte, payloadLen)
			_, _ = rand.Read(pl)
			origPayloads[fi] = pl
			cw := rs.EncodeInterleaved(pl, numBlocks*255)
			origCodewords[fi] = cw

			// Build RS(255,179) silhouette map header for this frame
			mapHdr := ckPackMapHeader(fi, payloadLen, fg.mask)
			mapCW := rs.EncodeInterleaved(mapHdr, 255)

			// 1. Render base background
			md.prepBG(fr, fi)
			Y := fr.YPlane()

			// 2. Write 255 perimeter header MBs
			for hi, mb := range ckHeaderMBs {
				mx, my := mb%ckCols16, mb/ckCols16
				md.writeHdr(Y, w, mx, my, mapCW[hi])
			}

			// 3. Write payload into free MBs + matching visual fill in occupied/edge MBs
			//    so the visual pattern hugs the kittens' fur down to the single pixel!
			pos := 0
			dummy := make([]byte, md.bytesPerM)
			for _, mb := range ckPayloadOrder {
				mx, my := mb%ckCols16, mb/ckCols16
				if fg.mask[mb] != 0 && pos+md.bytesPerM <= len(cw) {
					md.writePay(Y, w, mx, my, cw[pos:pos+md.bytesPerM])
					pos += md.bytesPerM
				} else {
					// Deterministic pseudo-random visual filler (ignored by decoder!)
					hVal := uint32((fi+1)*73856093 ^ (mx+1)*19349663 ^ (my+1)*83492791)
					dummy[0] = byte(hVal)
					if md.bytesPerM > 1 {
						dummy[1] = byte(hVal >> 8)
					}
					md.writePay(Y, w, mx, my, dummy)
				}
			}

			// 4. Composite despilled dancing kittens cleanly IN FRONT!
			ckCompositeForeground(fr, fg)
			yuvBuf.Write(fr.Buf)

			ox, oy := (mi%2)*tileW, (mi/2)*tileH
			if fi == 6 {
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

		avgPayload := float64(totalPayloadBytes) / float64(nFrames)
		mbPerMin2K := (avgPayload * 4.0 * 15.0 * 60.0) / (1024 * 1024)
		t.Logf("=== %s | avg %.0f B/fr uteis | ~%.1f MB/min @ 2K 15fps ===", md.name, avgPayload, mbPerMin2K)

		passes := []struct {
			label string
			ext   string
			args  []string
		}{
			{"H264-CRF24", ".mp4", []string{"-c:v", "libx264", "-preset", "fast", "-crf", "24", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF38", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "38", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
			{"VP9-CRF44", ".webm", []string{"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "44", "-cpu-used", "5", "-row-mt", "1", "-pix_fmt", "yuv420p"}},
		}

		for _, ps := range passes {
			vidOut := filepath.Join(tmpDir, md.code+"_"+ps.label+ps.ext)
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
				t.Fatalf("encode %s %s failed: %v %s", md.code, ps.label, err, string(out))
			}
			fiStat, _ := os.Stat(vidOut)

			decCmd := exec.Command(tools.FFmpegPath, "-loglevel", "error", "-i", vidOut, "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
			sysutil.ApplySubprocessAttrs(decCmd, true)
			rawDec, err := decCmd.Output()
			if err != nil {
				t.Fatalf("decode %s %s failed: %v", md.code, ps.label, err)
			}

			okFrames, mapOK, totalCorr, totalRawBytes, byteDiffs := 0, 0, 0, 0, 0
			decFr := NewYUVFrame(w, h)
			buf2 := make([]byte, md.bytesPerM)

			for fi := 0; fi < nFrames && (fi+1)*frSize <= len(rawDec); fi++ {
				copy(decFr.Buf, rawDec[fi*frSize:(fi+1)*frSize])
				Y := decFr.YPlane()

				// 100% BLIND DECODE STEP 1: Recover per-frame silhouette map from perimeter ring
				hdrCW := make([]byte, 255)
				for hi, mb := range ckHeaderMBs {
					mx, my := mb%ckCols16, mb/ckCols16
					hdrCW[hi] = md.readHdr(Y, w, mx, my)
				}
				hdrPlain, _, hdrErr := rs.DecodeInterleaved(hdrCW)
				if hdrErr != nil {
					continue
				}
				_, decPayloadLen, decMask, ok := ckUnpackMapHeader(hdrPlain)
				if !ok {
					continue
				}
				mapOK++

				// 100% BLIND DECODE STEP 2: Read variable-length payload ONLY from mask==1 MBs
				numBlocks := decPayloadLen / 179
				wantCWLen := numBlocks * 255
				gotCW := make([]byte, wantCWLen)
				pos := 0
				for _, mb := range ckPayloadOrder {
					if pos+md.bytesPerM > wantCWLen {
						break
					}
					if decMask[mb] != 0 {
						mx, my := mb%ckCols16, mb/ckCols16
						md.readPay(Y, w, mx, my, buf2)
						copy(gotCW[pos:], buf2)
						pos += md.bytesPerM
					}
				}

				if len(gotCW) == len(origCodewords[fi]) {
					for bi := range gotCW {
						if gotCW[bi] != origCodewords[fi][bi] {
							byteDiffs++
						}
					}
					totalRawBytes += len(gotCW)
				}

				recPl, corr, rsErr := rs.DecodeInterleaved(gotCW)
				if rsErr == nil && len(recPl) >= decPayloadLen && bytes.Equal(recPl[:decPayloadLen], origPayloads[fi]) {
					okFrames++
					totalCorr += corr
				}
			}

			preBER := 0.0
			if totalRawBytes > 0 {
				preBER = 100.0 * float64(byteDiffs) / float64(totalRawBytes)
			}
			ratio := float64(fiStat.Size()) / float64(totalPayloadBytes)
			kbps := (float64(fiStat.Size()) * 8.0) / (float64(nFrames) / float64(fps)) / 1000.0
			t.Logf("  %-10s | %4.0f kbps | size=%6.1f KB (%4.1fx) | mapOK=%2d/%d | pre-RS BER=%5.2f%% | PASS=%2d/%d frames (corr=%d B)",
				ps.label, kbps, float64(fiStat.Size())/1024, ratio, mapOK, nFrames, preBER, okFrames, nFrames, totalCorr)
		}
	}

	artDir := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652`
	if _, err := os.Stat(artDir); err == nil {
		if f, err := os.Create(filepath.Join(artDir, "chromakey_lab_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
		// Resize GIF frames slightly to 960x540 (480x270 per tile) so 16-frame dancing GIF stays snappy & crisp!
		gifAnim := &gif.GIF{}
		const gW, gH = 960, 540
		for g := 0; g < gifFrames; g++ {
			small := image.NewRGBA(image.Rect(0, 0, gW, gH))
			src := gifCanvas[g]
			for y := 0; y < gH; y++ {
				sy := (y * (tileH * 2)) / gH
				for x := 0; x < gW; x++ {
					sx := (x * (tileW * 2)) / gW
					sOff := sy*src.Stride + sx*4
					dOff := y*small.Stride + x*4
					small.Pix[dOff] = src.Pix[sOff]
					small.Pix[dOff+1] = src.Pix[sOff+1]
					small.Pix[dOff+2] = src.Pix[sOff+2]
					small.Pix[dOff+3] = 255
				}
			}
			palImg := image.NewPaletted(small.Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(palImg, palImg.Bounds(), small, image.Point{})
			gifAnim.Image = append(gifAnim.Image, palImg)
			gifAnim.Delay = append(gifAnim.Delay, 8) // ~12.5 fps smooth kitten dance!
		}
		if f, err := os.Create(filepath.Join(artDir, "chromakey_lab_motion.gif")); err == nil {
			_ = gif.EncodeAll(f, gifAnim)
			_ = f.Close()
		}
	}
}
