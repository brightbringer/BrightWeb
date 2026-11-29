package codec

import (
	"bytes"
	"compress/flate"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"ytcloud/internal/sysutil"
)

// ============================================================================
// CHROMA KEY, TRANSPARENT PNG/WEBP LOGO & TEXT OVERLAY ENGINE (ProfileChromaKey = 44)
// Composites any green/blue/custom-color video or image, native RGBA transparent
// PNG/WebP logo, and/or crisp HD text IN FRONT of an optical data background.
// Semi-transparent pixels (>= AlphaCutoff) + an EdgeMargin safety moat are 100%
// excluded from data cells. An adaptive dual perimeter ring (Top/Bottom or
// Left/Right) protects the RS(255,179) silhouette header even with wide banners!
// ============================================================================

const (
	ckProdGridW  = 80
	ckProdGridH  = 45
	ckProdCells  = ckProdGridW * ckProdGridH // 3600 logical cells across 720p..8K
	ckProdMagic  = "YCK1"
	ckHdrPlainN  = 179
	ckHdrRawN    = 255
	ckHdrMaxMapN = 147

	CKSubModeMatrix   uint8 = 0 // 4x4 2-tone Matrix (16x VHS: 4 bits per 8x8 block!)
	CKSubModeHatch    uint8 = 1 // 8x8 Orthogonal 4-angle Hatch (8x VHS: 2 bits per 8x8, 0.00% BER VP9 CRF44!)
	CKSubModeHalftone uint8 = 2 // 8x8 Ben-Day Halftone Pop-Art PPM (8x VHS: 2 bits per 8x8, 0.00% BER VP9 CRF44!)

	CKRingTopBottom uint8 = 0 // Default ring: 255 strided cells across top 2 + bottom 2 rows
	CKRingLeftRight uint8 = 1 // Adaptive fallback ring: 255 strided cells across left 4 + right 4 cols
)

var (
	ckProdHeaderRings    [2][ckHdrRawN]int
	ckProdIsHeaderRing   [2][ckProdCells]bool
	ckProdPayloadOrdRing [2][]int
	ckProdWhiten         [ckHdrPlainN]byte
	ckProdRepXOR         = [16]byte{0x00, 0xA5, 0x5A, 0x3C, 0xC3, 0x69, 0x96, 0xF0, 0x0F, 0xD2, 0x2D, 0xB4, 0x4B, 0xE1, 0x1E, 0x78}
)

func init() {
	// Ring 0 (Top + Bottom): 2 rows top (160) + 2 rows bottom (160) = 320 -> 255 strided cells
	candsTB := make([]int, 0, 320)
	for my := 0; my < 2; my++ {
		for mx := 0; mx < ckProdGridW; mx++ {
			candsTB = append(candsTB, my*ckProdGridW+mx)
		}
	}
	for my := ckProdGridH - 2; my < ckProdGridH; my++ {
		for mx := 0; mx < ckProdGridW; mx++ {
			candsTB = append(candsTB, my*ckProdGridW+mx)
		}
	}
	for i := 0; i < ckHdrRawN; i++ {
		cell := candsTB[(i*len(candsTB))/ckHdrRawN]
		ckProdHeaderRings[0][i] = cell
		ckProdIsHeaderRing[0][cell] = true
	}

	// Ring 1 (Left + Right): 4 cols left (180) + 4 cols right (180) = 360 -> 255 strided cells
	candsLR := make([]int, 0, 360)
	for my := 0; my < ckProdGridH; my++ {
		for mx := 0; mx < 4; mx++ {
			candsLR = append(candsLR, my*ckProdGridW+mx)
		}
		for mx := ckProdGridW - 4; mx < ckProdGridW; mx++ {
			candsLR = append(candsLR, my*ckProdGridW+mx)
		}
	}
	for i := 0; i < ckHdrRawN; i++ {
		cell := candsLR[(i*len(candsLR))/ckHdrRawN]
		ckProdHeaderRings[1][i] = cell
		ckProdIsHeaderRing[1][cell] = true
	}

	for r := 0; r < 2; r++ {
		ord := make([]int, 0, ckProdCells-ckHdrRawN)
		for c := 0; c < ckProdCells; c++ {
			if !ckProdIsHeaderRing[r][c] {
				ord = append(ord, c)
			}
		}
		ckProdPayloadOrdRing[r] = ord
	}

	// Deterministic whitening mask so perimeter header cells blend invisibly into noise
	var x uint32 = 0x59434B31
	for i := range ckProdWhiten {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		ckProdWhiten[i] = byte(x)
	}
}

// ChromaKeySubModeForProfile selects the optimal optical background sub-mode for a chosen visual profile.
func ChromaKeySubModeForProfile(prof Profile) uint8 {
	switch prof.Code {
	case "y8-gray", "y6-gray", "y4-gray", "y2-safe", "y2-balanced", "ycbcr-hex", "ycbcr-dual", "ycbcr-fast", "video-bw":
		return CKSubModeMatrix
	case "stealth-halftone", "art-constel":
		return CKSubModeHalftone
	default:
		return CKSubModeHatch
	}
}

func ckGridCellSize(w, h int) (cellW, cellH int, ok bool) {
	// Each header cell needs at least 2x2 = four 8x8 blocks (16x16 px -> minimum 1280x720)!
	if w < ckProdGridW*16 || h < ckProdGridH*16 {
		return 0, 0, false
	}
	cellW = (w / ckProdGridW / 8) * 8
	cellH = (h / ckProdGridH / 8) * 8
	if cellW < 16 || cellH < 16 {
		return 0, 0, false
	}
	return cellW, cellH, true
}

// ChromaKeyMaskFrame holds an extracted despilled/alpha foreground frame + its 80x45 data safety mask.
type ChromaKeyMaskFrame struct {
	Width          int
	Height         int
	Alpha          []float32 // 0 = pure free data background, >0 = foreground (cleaned below AlphaCutoff)
	FgR            []byte    // despilled/original RGB (kept for lossless multi-layer compositing with text!)
	FgG            []byte
	FgB            []byte
	FgY            []byte
	FgU            []byte
	FgV            []byte
	Mask           []byte  // len 3600 (80x45): 1 = 100% free for optical data, 0 = foreground/semi-transparent/safety margin
	HeaderRing     uint8   // CKRingTopBottom (0) or CKRingLeftRight (1) — automatically picks cleanest ring!
	HeaderBlocked  int     // count of header ring cells overlapped by foreground (RS corrects up to 38!)
	FreeCells      int     // count of free payload cells (excluding active 255 header ring cells)
	FreePct        float64 // percentage of payload cells free for data
	HasNativeAlpha bool    // true if loaded from transparent PNG/WebP/GIF alpha channel
	KeyY           byte
	KeyU           byte
	KeyV           byte
}

// ParseKeyColorHex parses "#RRGGBB" into BT.601 studio (Y, U, V) and RGB. Returns ok=false for "" or "auto".
func ParseKeyColorHex(hexStr string) (y, u, v, r, g, b byte, ok bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(hexStr), "#"))
	if s == "" || s == "auto" || len(s) != 6 {
		return 0, 0, 0, 0, 0, 0, false
	}
	val, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, false
	}
	rf := float64((val >> 16) & 0xFF)
	gf := float64((val >> 8) & 0xFF)
	bf := float64(val & 0xFF)
	y = v2ClampByte(16.0+0.257*rf+0.504*gf+0.098*bf, 16, 235)
	u = v2ClampByte(128.0-0.148*rf-0.291*gf+0.439*bf, 16, 240)
	v = v2ClampByte(128.0+0.439*rf-0.368*gf-0.071*bf, 16, 240)
	return y, u, v, byte(rf), byte(gf), byte(bf), true
}

// RebuildChromaKeyMask recomputes the 80x45 safety mask with strict AlphaCutoff & EdgeMargin protection,
// selects the cleanest HeaderRing (Top/Bottom vs Left/Right), and refreshes FgY/FgU/FgV from FgR/FgG/FgB.
func RebuildChromaKeyMask(fg *ChromaKeyMaskFrame, cfg ChromaKeyConfig) {
	if fg == nil {
		return
	}
	w, h := fg.Width, fg.Height
	cw, ch := w/2, h/2
	cutoff := cfg.EffectiveAlphaCutoff()

	// 1. Enforce strict noise floor & refresh FgY from RGB
	if len(fg.FgY) != w*h {
		fg.FgY = make([]byte, w*h)
	}
	for i := 0; i < w*h; i++ {
		if fg.Alpha[i] < cutoff {
			fg.Alpha[i] = 0
			continue
		}
		r, g, b := float64(fg.FgR[i]), float64(fg.FgG[i]), float64(fg.FgB[i])
		fg.FgY[i] = v2ClampByte(16.0+0.257*r+0.504*g+0.098*b, 16, 235)
	}

	// 2. Build alpha-weighted 4:2:0 FgU/FgV
	if len(fg.FgU) != cw*ch {
		fg.FgU = make([]byte, cw*ch)
		fg.FgV = make([]byte, cw*ch)
	}
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			var rS, gS, bS, wS float64
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					idx := (cy*2+dy)*w + (cx*2 + dx)
					wt := float64(fg.Alpha[idx])
					if wt > 0 {
						rS += float64(fg.FgR[idx]) * wt
						gS += float64(fg.FgG[idx]) * wt
						bS += float64(fg.FgB[idx]) * wt
						wS += wt
					}
				}
			}
			ci := cy*cw + cx
			if wS > 0 {
				r, g, b := rS/wS, gS/wS, bS/wS
				fg.FgU[ci] = v2ClampByte(128.0-0.148*r-0.291*g+0.439*b, 16, 240)
				fg.FgV[ci] = v2ClampByte(128.0+0.439*r-0.368*g-0.071*b, 16, 240)
			} else {
				fg.FgU[ci] = 128
				fg.FgV[ci] = 128
			}
		}
	}

	// 3. Compute strict 80x45 safety mask: ANY pixel with alpha >= cutoff inside cell + EdgeMargin forbids data!
	cellW, cellH, ok := ckGridCellSize(w, h)
	if len(fg.Mask) != ckProdCells {
		fg.Mask = make([]byte, ckProdCells)
	}
	for i := range fg.Mask {
		fg.Mask[i] = 0
	}
	if !ok {
		fg.FreeCells = 0
		fg.FreePct = 0
		return
	}

	marginPx := cfg.EffectiveEdgeMargin(w)
	for my := 0; my < ckProdGridH; my++ {
		yMin := my*cellH - marginPx
		if yMin < 0 {
			yMin = 0
		}
		yMax := (my+1)*cellH - 1 + marginPx
		if yMax >= h {
			yMax = h - 1
		}
		for mx := 0; mx < ckProdGridW; mx++ {
			xMin := mx*cellW - marginPx
			if xMin < 0 {
				xMin = 0
			}
			xMax := (mx+1)*cellW - 1 + marginPx
			if xMax >= w {
				xMax = w - 1
			}
			clean := true
			for y := yMin; y <= yMax && clean; y++ {
				rowA := fg.Alpha[y*w:]
				for x := xMin; x <= xMax; x++ {
					if rowA[x] >= cutoff {
						clean = false
						break
					}
				}
			}
			if clean {
				fg.Mask[my*ckProdGridW+mx] = 1
			}
		}
	}

	// 4. Adaptive Dual Header Ring Selection: compare Top/Bottom vs Left/Right overlaps!
	var blocked [2]int
	for r := 0; r < 2; r++ {
		for _, cell := range ckProdHeaderRings[r] {
			if fg.Mask[cell] == 0 {
				blocked[r]++
			}
		}
	}
	chosenRing := CKRingTopBottom
	if blocked[0] > 12 && blocked[1] < blocked[0] {
		chosenRing = CKRingLeftRight
	}
	fg.HeaderRing = chosenRing
	fg.HeaderBlocked = blocked[chosenRing]

	freeN := 0
	ord := ckProdPayloadOrdRing[chosenRing]
	for _, cell := range ord {
		if fg.Mask[cell] != 0 {
			freeN++
		}
	}
	fg.FreeCells = freeN
	if len(ord) > 0 {
		fg.FreePct = 100.0 * float64(freeN) / float64(len(ord))
	}
}

// BuildChromaKeyMaskFromRGBA builds a ChromaKeyMaskFrame directly from an RGBA buffer (preserving
// 100% native alpha transparency & original colors for PNG/WebP logos and crisp text overlays!).
func BuildChromaKeyMaskFromRGBA(rgba []byte, w, h int, cfg ChromaKeyConfig, nativeAlpha bool) *ChromaKeyMaskFrame {
	n := w * h
	fg := &ChromaKeyMaskFrame{
		Width: w, Height: h,
		Alpha:          make([]float32, n),
		FgR:            make([]byte, n),
		FgG:            make([]byte, n),
		FgB:            make([]byte, n),
		HasNativeAlpha: nativeAlpha,
	}
	cutoff := cfg.EffectiveAlphaCutoff()
	for i := 0; i < n && i*4+3 < len(rgba); i++ {
		a := float32(rgba[i*4+3]) / 255.0
		if a < cutoff {
			continue
		}
		fg.Alpha[i] = a
		fg.FgR[i] = rgba[i*4]
		fg.FgG[i] = rgba[i*4+1]
		fg.FgB[i] = rgba[i*4+2]
	}
	RebuildChromaKeyMask(fg, cfg)
	return fg
}

// MergeRGBAOntoMask Porter-Duff composites an RGBA overlay (e.g. crisp text) cleanly on top of baseFG
// and rebuilds the unified 80x45 safety mask!
func MergeRGBAOntoMask(baseFG *ChromaKeyMaskFrame, topRGBA []byte, cfg ChromaKeyConfig) *ChromaKeyMaskFrame {
	if baseFG == nil || len(topRGBA) < baseFG.Width*baseFG.Height*4 {
		return baseFG
	}
	w, h := baseFG.Width, baseFG.Height
	n := w * h
	out := &ChromaKeyMaskFrame{
		Width: w, Height: h,
		Alpha:          make([]float32, n),
		FgR:            make([]byte, n),
		FgG:            make([]byte, n),
		FgB:            make([]byte, n),
		HasNativeAlpha: baseFG.HasNativeAlpha,
		KeyY:           baseFG.KeyY, KeyU: baseFG.KeyU, KeyV: baseFG.KeyV,
	}
	copy(out.Alpha, baseFG.Alpha)
	copy(out.FgR, baseFG.FgR)
	copy(out.FgG, baseFG.FgG)
	copy(out.FgB, baseFG.FgB)

	cutoff := cfg.EffectiveAlphaCutoff()
	for i := 0; i < n; i++ {
		ta := float32(topRGBA[i*4+3]) / 255.0
		if ta < cutoff {
			continue
		}
		tr := float32(topRGBA[i*4])
		tg := float32(topRGBA[i*4+1])
		tb := float32(topRGBA[i*4+2])
		ba := out.Alpha[i]
		if ba <= 0 || ta >= 0.999 {
			out.Alpha[i] = ta
			out.FgR[i] = byte(tr)
			out.FgG[i] = byte(tg)
			out.FgB[i] = byte(tb)
		} else {
			oa := ta + ba*(1-ta)
			inv := 1.0 / oa
			out.Alpha[i] = oa
			out.FgR[i] = v2ClampByte(float64((tr*ta+float32(out.FgR[i])*ba*(1-ta))*inv), 0, 255)
			out.FgG[i] = v2ClampByte(float64((tg*ta+float32(out.FgG[i])*ba*(1-ta))*inv), 0, 255)
			out.FgB[i] = v2ClampByte(float64((tb*ta+float32(out.FgB[i])*ba*(1-ta))*inv), 0, 255)
		}
	}
	RebuildChromaKeyMask(out, cfg)
	return out
}

// ExtractChromaKeyForeground extracts the foreground subject with smooth alpha, universal color despill,
// strict AlphaCutoff cleaning, and computes the 80x45 optical data safety mask.
func ExtractChromaKeyForeground(src *YUVFrame, cfg ChromaKeyConfig) *ChromaKeyMaskFrame {
	w, h := src.Width, src.Height
	Y, U, V := src.YPlane(), src.UPlane(), src.VPlane()
	cw, ch := w/2, h/2

	var keyY, keyU, keyV float64
	if ky, ku, kv, _, _, _, ok := ParseKeyColorHex(cfg.ColorHex); ok {
		keyY, keyU, keyV = float64(ky), float64(ku), float64(kv)
	} else {
		var sY, sU, sV float64
		cnt := 0
		corners := [4][2]int{{0, 0}, {cw - 8, 0}, {0, ch - 8}, {cw - 8, ch - 8}}
		for _, c := range corners {
			cx0, cy0 := c[0], c[1]
			if cx0 < 0 {
				cx0 = 0
			}
			if cy0 < 0 {
				cy0 = 0
			}
			for dy := 0; dy < 8 && cy0+dy < ch; dy++ {
				for dx := 0; dx < 8 && cx0+dx < cw; dx++ {
					sU += float64(U[(cy0+dy)*cw+cx0+dx])
					sV += float64(V[(cy0+dy)*cw+cx0+dx])
					sY += float64(Y[(cy0+dy)*2*w+(cx0+dx)*2])
					cnt++
				}
			}
		}
		if cnt > 0 {
			keyY = sY / float64(cnt)
			keyU = sU / float64(cnt)
			keyV = sV / float64(cnt)
		} else {
			keyY, keyU, keyV = 145, 54, 34
		}
	}

	tolLo := cfg.EffectiveTolerance()
	tolHi := tolLo + cfg.EffectiveSoftness()
	despillAmt := cfg.EffectiveDespill()
	cutoff := cfg.EffectiveAlphaCutoff()

	isGreenKey := keyU < 112 && keyV < 112
	isBlueKey := keyU > 152 && keyV < 136
	kdu, kdv := keyU-128.0, keyV-128.0
	kNorm := math.Hypot(kdu, kdv)
	if kNorm < 1.0 {
		kNorm = 1.0
	}
	kux, kvx := kdu/kNorm, kdv/kNorm

	alpha := make([]float32, w*h)
	fgR := make([]byte, w*h)
	fgG := make([]byte, w*h)
	fgB := make([]byte, w*h)

	for y := 0; y < h; y++ {
		fy := float64(y)/2.0 - 0.25
		if fy < 0 {
			fy = 0
		} else if fy > float64(ch-1) {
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
			} else if fx > float64(cw-1) {
				fx = float64(cw - 1)
			}
			x0 := int(fx)
			x1 := x0 + 1
			if x1 >= cw {
				x1 = cw - 1
			}
			wx := fx - float64(x0)

			uVal := (1-wy)*((1-wx)*float64(U[y0*cw+x0])+wx*float64(U[y0*cw+x1])) +
				wy*((1-wx)*float64(U[y1*cw+x0])+wx*float64(U[y1*cw+x1]))
			vVal := (1-wy)*((1-wx)*float64(V[y0*cw+x0])+wx*float64(V[y0*cw+x1])) +
				wy*((1-wx)*float64(V[y1*cw+x0])+wx*float64(V[y1*cw+x1]))

			distUV := math.Hypot(uVal-keyU, vVal-keyV)
			if kNorm < 18.0 {
				distUV = math.Hypot(distUV, (float64(rowY[x])-keyY)*0.85)
			}

			a := (distUV - tolLo) / (tolHi - tolLo)
			if a <= 0 {
				continue
			}
			if a >= 1 {
				a = 1
			} else {
				a = a * a * (3.0 - 2.0*a)
			}
			if float32(a) < cutoff {
				continue
			}

			idx := y*w + x
			alpha[idx] = float32(a)

			yf := float64(rowY[x]) - 16.0
			uf := uVal - 128.0
			vf := vVal - 128.0

			if despillAmt > 0 && !isGreenKey && !isBlueKey && kNorm >= 18.0 {
				proj := uf*kux + vf*kvx
				if proj > 0 {
					sc := despillAmt
					if a < 0.95 {
						sc = math.Min(1.0, despillAmt*1.08)
					}
					uf -= proj * kux * sc
					vf -= proj * kvx * sc
				}
			}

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

			if despillAmt > 0 {
				effD := despillAmt
				if a < 0.95 {
					effD = math.Min(1.0, despillAmt*1.06)
				}
				if isGreenKey {
					maxRB := math.Max(r, b)
					if g > maxRB {
						spill := g - maxRB
						g -= spill * effD
						r = math.Min(255, r+spill*0.18*effD)
						b = math.Min(255, b+spill*0.18*effD)
					}
				} else if isBlueKey {
					maxRG := math.Max(r, g)
					if b > maxRG {
						spill := b - maxRG
						b -= spill * effD
						r = math.Min(255, r+spill*0.12*effD)
						g = math.Min(255, g+spill*0.12*effD)
					}
				}
			}

			fgR[idx] = v2ClampByte(r, 0, 255)
			fgG[idx] = v2ClampByte(g, 0, 255)
			fgB[idx] = v2ClampByte(b, 0, 255)
		}
	}

	fg := &ChromaKeyMaskFrame{
		Width: w, Height: h,
		Alpha: alpha,
		FgR:   fgR, FgG: fgG, FgB: fgB,
		KeyY: v2ClampByte(keyY, 16, 235),
		KeyU: v2ClampByte(keyU, 16, 240),
		KeyV: v2ClampByte(keyV, 16, 240),
	}
	RebuildChromaKeyMask(fg, cfg)
	return fg
}

// ChromaKeyPayloadCapacity computes usable RS(255,179) payload bytes and RS block count for a frame.
func ChromaKeyPayloadCapacity(fg *ChromaKeyMaskFrame, w, h int, subMode uint8) (payloadBytes, numBlocks int) {
	cellW, cellH, ok := ckGridCellSize(w, h)
	if !ok || fg == nil || fg.FreeCells <= 0 {
		return 0, 0
	}
	sub8PerCell := (cellW / 8) * (cellH / 8)
	bitsPer8 := 2
	if subMode == CKSubModeMatrix {
		bitsPer8 = 4
	}
	rawBytes := (fg.FreeCells * sub8PerCell * bitsPer8) / 8
	numBlocks = rawBytes / 255
	if numBlocks <= 0 {
		return 0, 0
	}
	return numBlocks * 179, numBlocks
}

// CompositeChromaKeyForeground alpha-blends the despilled/alpha foreground subject cleanly on top of dst.
func CompositeChromaKeyForeground(dst *YUVFrame, fg *ChromaKeyMaskFrame) {
	if dst == nil || fg == nil || dst.Width != fg.Width || dst.Height != fg.Height {
		return
	}
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	cw, ch := w/2, h/2
	for i, a := range fg.Alpha {
		if a <= 0 {
			continue
		}
		if a >= 0.999 {
			Y[i] = fg.FgY[i]
		} else {
			Y[i] = v2ClampByte(float64(float32(Y[i])*(1-a)+float32(fg.FgY[i])*a), 16, 235)
		}
	}
	for cy := 0; cy < ch; cy++ {
		for cx := 0; cx < cw; cx++ {
			a := (fg.Alpha[(cy*2)*w+cx*2] + fg.Alpha[(cy*2)*w+cx*2+1] +
				fg.Alpha[(cy*2+1)*w+cx*2] + fg.Alpha[(cy*2+1)*w+cx*2+1]) * 0.25
			if a <= 0 {
				continue
			}
			ci := cy*cw + cx
			if a >= 0.999 {
				U[ci] = fg.FgU[ci]
				V[ci] = fg.FgV[ci]
			} else {
				U[ci] = v2ClampByte(float64(float32(U[ci])*(1-a)+float32(fg.FgU[ci])*a), 16, 240)
				V[ci] = v2ClampByte(float64(float32(V[ci])*(1-a)+float32(fg.FgV[ci])*a), 16, 240)
			}
		}
	}
}

// DrawChromaKeyMaskOverlay (PREVIEW ONLY!) tints free optical data cells green, protected edge/foreground
// cells amber-red, and the active 255-cell header ring cyan (or bright red where touched!).
func DrawChromaKeyMaskOverlay(dst *YUVFrame, fg *ChromaKeyMaskFrame) {
	if dst == nil || fg == nil {
		return
	}
	w, h := dst.Width, dst.Height
	cellW, cellH, ok := ckGridCellSize(w, h)
	if !ok {
		return
	}
	U, V := dst.UPlane(), dst.VPlane()
	cw := w / 2
	ring := fg.HeaderRing & 1
	for my := 0; my < ckProdGridH; my++ {
		for mx := 0; mx < ckProdGridW; mx++ {
			cell := my*ckProdGridW + mx
			isHdr := ckProdIsHeaderRing[ring][cell]
			isFree := fg.Mask[cell] != 0
			var du, dv float64
			switch {
			case isHdr && isFree:
				du, dv = 34, -26 // clean header ring: cyan
			case isHdr && !isFree:
				du, dv = -24, 58 // overlapped header cell: bright warning red
			case isFree:
				du, dv = -18, -18 // free data cell: subtle emerald green
			default:
				du, dv = -10, 34 // protected foreground + semi-transparent edge moat: amber-red
			}
			cx0, cy0 := (mx*cellW)/2, (my*cellH)/2
			ccw, cch := cellW/2, cellH/2
			for dy := 0; dy < cch; dy++ {
				off := (cy0+dy)*cw + cx0
				for dx := 0; dx < ccw; dx++ {
					U[off+dx] = v2ClampByte(float64(U[off+dx])+du, 16, 240)
					V[off+dx] = v2ClampByte(float64(V[off+dx])+dv, 16, 240)
				}
			}
		}
	}
}

func ckPackProdHeader(subMode, ringMode uint8, hdr FrameHeader, mask []byte) []byte {
	plain := make([]byte, ckHdrPlainN)
	copy(plain[0:4], ckProdMagic)
	plain[4] = (subMode & 0x0F) | ((ringMode & 0x01) << 4)
	plain[5] = hdr.Flags
	for i := 0; i < 8; i++ {
		plain[6+i] = byte(hdr.ContainerID >> uint(i*8))
	}
	for i := 0; i < 4; i++ {
		plain[14+i] = byte(hdr.FrameIndex >> uint(i*8))
		plain[18+i] = byte(hdr.TotalFrames >> uint(i*8))
		plain[22+i] = byte(hdr.PayloadLen >> uint(i*8))
	}

	rawBits := make([]byte, (ckProdCells+7)/8)
	for i := 0; i < ckProdCells; i++ {
		if i < len(mask) && mask[i] != 0 {
			rawBits[i>>3] |= 1 << uint(7-(i&7))
		}
	}
	var cbuf bytes.Buffer
	fw, _ := flate.NewWriter(&cbuf, flate.BestCompression)
	_, _ = fw.Write(rawBits)
	_ = fw.Close()
	comp := cbuf.Bytes()

	if len(comp) <= ckHdrMaxMapN {
		plain[26] = 0
		plain[27] = byte(len(comp))
		copy(plain[28:], comp)
	} else {
		plain[26] = 1
		plain[27] = 115
		bit := 0
		for cy := 0; cy < 23; cy++ {
			for cx := 0; cx < 40; cx++ {
				allFree := true
				for dy := 0; dy < 2; dy++ {
					my := cy*2 + dy
					if my >= ckProdGridH {
						continue
					}
					for dx := 0; dx < 2; dx++ {
						mx := cx*2 + dx
						if mask[my*ckProdGridW+mx] == 0 {
							allFree = false
						}
					}
				}
				if allFree {
					plain[28+(bit>>3)] |= 1 << uint(7-(bit&7))
				}
				bit++
			}
		}
	}
	crc := crc32.ChecksumIEEE(plain[:175])
	for i := 0; i < 4; i++ {
		plain[175+i] = byte(crc >> uint(i*8))
	}
	for i := range plain {
		plain[i] ^= ckProdWhiten[i]
	}
	return plain
}

func ckUnpackProdHeader(raw []byte) (subMode, ringMode uint8, hdr FrameHeader, mask []byte, ok bool) {
	if len(raw) < ckHdrPlainN {
		return 0, 0, FrameHeader{}, nil, false
	}
	plain := make([]byte, ckHdrPlainN)
	for i := range plain {
		plain[i] = raw[i] ^ ckProdWhiten[i]
	}
	if string(plain[0:4]) != ckProdMagic {
		return 0, 0, FrameHeader{}, nil, false
	}
	var wantCRC uint32
	for i := 0; i < 4; i++ {
		wantCRC |= uint32(plain[175+i]) << uint(i*8)
	}
	if crc32.ChecksumIEEE(plain[:175]) != wantCRC {
		return 0, 0, FrameHeader{}, nil, false
	}
	subMode = plain[4] & 0x0F
	ringMode = (plain[4] >> 4) & 0x01
	if subMode > CKSubModeHalftone {
		return 0, 0, FrameHeader{}, nil, false
	}
	hdr = FrameHeader{
		Version:   2,
		ProfileID: ProfileChromaKey,
		Flags:     plain[5],
	}
	for i := 0; i < 8; i++ {
		hdr.ContainerID |= uint64(plain[6+i]) << uint(i*8)
	}
	for i := 0; i < 4; i++ {
		hdr.FrameIndex |= uint32(plain[14+i]) << uint(i*8)
		hdr.TotalFrames |= uint32(plain[18+i]) << uint(i*8)
		hdr.PayloadLen |= uint32(plain[22+i]) << uint(i*8)
	}
	mode := plain[26]
	mLen := int(plain[27])
	if mLen > ckHdrMaxMapN {
		return 0, 0, FrameHeader{}, nil, false
	}
	mask = make([]byte, ckProdCells)
	if mode == 0 {
		fr := flate.NewReader(bytes.NewReader(plain[28 : 28+mLen]))
		rawBits, err := io.ReadAll(fr)
		_ = fr.Close()
		if err != nil || len(rawBits) < (ckProdCells+7)/8 {
			return 0, 0, FrameHeader{}, nil, false
		}
		for i := 0; i < ckProdCells; i++ {
			if (rawBits[i>>3]>>uint(7-(i&7)))&1 != 0 {
				mask[i] = 1
			}
		}
		return subMode, ringMode, hdr, mask, true
	}
	bit := 0
	for cy := 0; cy < 23; cy++ {
		for cx := 0; cx < 40; cx++ {
			if (plain[28+(bit>>3)]>>uint(7-(bit&7)))&1 != 0 {
				for dy := 0; dy < 2; dy++ {
					my := cy*2 + dy
					if my >= ckProdGridH {
						continue
					}
					for dx := 0; dx < 2; dx++ {
						mx := cx*2 + dx
						mask[my*ckProdGridW+mx] = 1
					}
				}
			}
			bit++
		}
	}
	return subMode, ringMode, hdr, mask, true
}

// --- Per-8x8 Block Modulators (resolution-independent across 720p, 1080p, 2K, 4K, 8K!) ---

func ckProdWrite8x8Matrix(Y []byte, stride, px, py int, nib byte) {
	for idx := 0; idx < 4; idx++ {
		cx := (idx & 1) * 4
		cy := (idx >> 1) * 4
		var lv byte = 34
		if (nib>>uint(3-idx))&1 != 0 {
			lv = 222
		}
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+cy+dy)*stride+px+cx:]
			row[0], row[1], row[2], row[3] = lv, lv, lv, lv
		}
	}
}

func ckProdRead8x8MatrixSoft(Y []byte, stride, px, py int) [4]float64 {
	var soft [4]float64
	for idx := 0; idx < 4; idx++ {
		cx := (idx & 1) * 4
		cy := (idx >> 1) * 4
		sum := 0
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+cy+dy)*stride+px+cx:]
			sum += int(row[0]) + int(row[1]) + int(row[2]) + int(row[3])
		}
		soft[idx] = float64(sum)/16.0 - 128.0
	}
	return soft
}

func ckProdWrite8x8Halftone(Y []byte, stride, px, py int, sym int) {
	var sum float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*stride+px:]
		for dx := 0; dx < 8; dx++ {
			sum += float64(row[dx])
		}
	}
	mean := sum / 64.0
	qx := (sym & 1) * 4
	qy := (sym >> 1) * 4
	paper := v2ClampByte(mean*0.62+92.0, 148, 228)
	ink := v2ClampByte(mean*0.52-18.0, 20, 96)
	cx := float64(qx) + 1.5
	cy := float64(qy) + 1.5
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*stride+px:]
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

func ckProdRead8x8HalftoneScores(Y []byte, stride, px, py int) [4]float64 {
	var sc [4]float64
	for q := 0; q < 4; q++ {
		qx := (q & 1) * 4
		qy := (q >> 1) * 4
		var s float64
		for dy := 0; dy < 4; dy++ {
			row := Y[(py+qy+dy)*stride+px+qx:]
			s += float64(row[0]) + float64(row[1]) + float64(row[2]) + float64(row[3])
		}
		sc[q] = 255.0 - s/16.0
	}
	return sc
}

func ckProdRead8x8HatchScores(Y []byte, stride, px, py int) [4]float64 {
	var dots [4]float64
	for dy := 0; dy < 8; dy++ {
		row := Y[(py+dy)*stride+px:]
		for dx := 0; dx < 8; dx++ {
			v := float64(row[dx])
			i := dy*8 + dx
			dots[0] += v * v4HatchFine4[0][i]
			dots[1] += v * v4HatchFine4[1][i]
			dots[2] += v * v4HatchFine4[2][i]
			dots[3] += v * v4HatchFine4[3][i]
		}
	}
	for t := 0; t < 4; t++ {
		dots[t] = math.Abs(dots[t])
	}
	return dots
}

func ckProdWriteHeaderCell(Y []byte, stride, cellW, cellH, mx, my int, subMode uint8, b byte, amp, contrast, lift float64) {
	subX, subY := cellW/8, cellH/8
	n8 := subX * subY
	px0, py0 := mx*cellW, my*cellH

	if subMode == CKSubModeMatrix {
		reps := n8 / 2
		if reps < 1 {
			reps = 1
		}
		for r := 0; r < reps; r++ {
			val := b ^ ckProdRepXOR[r&15]
			hi := (val >> 4) & 0x0F
			lo := val & 0x0F
			k0, k1 := r*2, r*2+1
			ckProdWrite8x8Matrix(Y, stride, px0+(k0%subX)*8, py0+(k0/subX)*8, hi)
			ckProdWrite8x8Matrix(Y, stride, px0+(k1%subX)*8, py0+(k1/subX)*8, lo)
		}
		if n8%2 != 0 {
			k := n8 - 1
			ckProdWrite8x8Matrix(Y, stride, px0+(k%subX)*8, py0+(k/subX)*8, (b^0x5A)&0x0F)
		}
		return
	}

	reps := n8 / 4
	if reps < 1 {
		reps = 1
	}
	for r := 0; r < reps; r++ {
		val := b ^ ckProdRepXOR[r&15]
		for q := 0; q < 4; q++ {
			k := r*4 + q
			sx := px0 + (k%subX)*8
			sy := py0 + (k/subX)*8
			sym := int((val >> uint(6-q*2)) & 3)
			if subMode == CKSubModeHalftone {
				ckProdWrite8x8Halftone(Y, stride, sx, sy, sym)
			} else {
				v4ApplyOrthogonalHatch4(Y, stride, sx, sy, v4HatchFine4, sym, amp, contrast, lift)
			}
		}
	}
	for k := reps * 4; k < n8; k++ {
		sx := px0 + (k%subX)*8
		sy := py0 + (k/subX)*8
		sym := int((b ^ byte(k*37)) & 3)
		if subMode == CKSubModeHalftone {
			ckProdWrite8x8Halftone(Y, stride, sx, sy, sym)
		} else {
			v4ApplyOrthogonalHatch4(Y, stride, sx, sy, v4HatchFine4, sym, amp, contrast, lift)
		}
	}
}

func ckProdReadHeaderCell(Y []byte, stride, cellW, cellH, mx, my int, subMode uint8) byte {
	subX, subY := cellW/8, cellH/8
	n8 := subX * subY
	px0, py0 := mx*cellW, my*cellH

	if subMode == CKSubModeMatrix {
		reps := n8 / 2
		if reps < 1 {
			reps = 1
		}
		var bitVotes [8]float64
		for r := 0; r < reps; r++ {
			xmask := ckProdRepXOR[r&15]
			k0, k1 := r*2, r*2+1
			sHi := ckProdRead8x8MatrixSoft(Y, stride, px0+(k0%subX)*8, py0+(k0/subX)*8)
			sLo := ckProdRead8x8MatrixSoft(Y, stride, px0+(k1%subX)*8, py0+(k1/subX)*8)
			for bit := 0; bit < 4; bit++ {
				v := sHi[bit]
				if (xmask>>uint(7-bit))&1 != 0 {
					v = -v
				}
				bitVotes[bit] += v
			}
			for bit := 0; bit < 4; bit++ {
				v := sLo[bit]
				if (xmask>>uint(3-bit))&1 != 0 {
					v = -v
				}
				bitVotes[4+bit] += v
			}
		}
		var out byte
		for bit := 0; bit < 8; bit++ {
			if bitVotes[bit] >= 0 {
				out |= 1 << uint(7-bit)
			}
		}
		return out
	}

	reps := n8 / 4
	if reps < 1 {
		reps = 1
	}
	var quadScores [4][4]float64
	for r := 0; r < reps; r++ {
		xmask := ckProdRepXOR[r&15]
		for q := 0; q < 4; q++ {
			k := r*4 + q
			sx := px0 + (k%subX)*8
			sy := py0 + (k/subX)*8
			var sc [4]float64
			if subMode == CKSubModeHalftone {
				sc = ckProdRead8x8HalftoneScores(Y, stride, sx, sy)
			} else {
				sc = ckProdRead8x8HatchScores(Y, stride, sx, sy)
			}
			xSym := int((xmask >> uint(6-q*2)) & 3)
			for s := 0; s < 4; s++ {
				quadScores[q][s^xSym] += sc[s]
			}
		}
	}
	var out byte
	for q := 0; q < 4; q++ {
		best := 0
		bestV := quadScores[q][0]
		for s := 1; s < 4; s++ {
			if quadScores[q][s] > bestV {
				bestV = quadScores[q][s]
				best = s
			}
		}
		out |= byte(best) << uint(6-q*2)
	}
	return out
}

func ckRenderBackground(dst, hostBG *YUVFrame, bgProf Profile, fi int, containerID uint64, artTheme uint8, style VisualStyle, subMode uint8) (amp, contrast, lift float64) {
	w, h := dst.Width, dst.Height
	amp, contrast, lift = 45.0, 0.80, 22.0
	hueDeg := style.EffectiveHueDeg(fi)

	if subMode == CKSubModeMatrix {
		Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
		for i := range Y {
			Y[i] = 128
		}
		uBase, vBase := 134.0, 122.0
		if math.Abs(hueDeg) > 0.5 {
			rad := hueDeg * math.Pi / 180.0
			uBase = 128.0 + 36.0*math.Cos(rad)
			vBase = 128.0 + 36.0*math.Sin(rad)
		}
		bu, bv := v2ClampByte(uBase, 32, 224), v2ClampByte(vBase, 32, 224)
		for i := range U {
			U[i] = bu
			V[i] = bv
		}
		return amp, contrast, lift
	}

	if hostBG != nil {
		copy(dst.Buf, hostBG.Buf)
		switch bgProf.ArtMode {
		case "stealth-blueprint":
			Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
			hY := hostBG.YPlane()
			v4FillTintedRect(U, V, w/2, 0, 0, w, h, 176, 94, hueDeg, 42)
			for y := 0; y < h; y++ {
				ym, yp := y-1, y+1
				if ym < 0 {
					ym = 0
				}
				if yp >= h {
					yp = h - 1
				}
				for x := 0; x < w; x++ {
					xm, xp := x-1, x+1
					if xm < 0 {
						xm = 0
					}
					if xp >= w {
						xp = w - 1
					}
					edge := math.Hypot(float64(hY[y*w+xp])-float64(hY[y*w+xm]), float64(hY[yp*w+x])-float64(hY[ym*w+x])) * 1.4
					grid := 0.0
					if x%64 == 0 || y%64 == 0 {
						grid = 28.0
					}
					Y[y*w+x] = v2ClampByte(56.0+(float64(hY[y*w+x])-16.0)*0.34+edge+grid, 24, 230)
				}
			}
			return 44.0, 1.0, 0.0
		case "stealth-sepia", "stealth-hatch-pen", "stealth-woodcut":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 117, 139, hueDeg, 36)
		case "stealth-guilloche":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 117, 119, hueDeg, 34)
		case "stealth-hatch-manga", "stealth-dither":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 128, 128, hueDeg, 36)
		case "stealth-cctv":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 92, 86, hueDeg, 42)
		default:
			if math.Abs(hueDeg) > 0.5 {
				ApplyYUVHueShift(dst, hueDeg)
			}
		}
		return 44.0, 0.82, 20.0
	}

	switch bgProf.ArtMode {
	case "stealth-blueprint":
		Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
		v4FillTintedRect(U, V, w/2, 0, 0, w, h, 178, 92, hueDeg, 42)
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
				if math.Abs(math.Sin(r*0.028-phase)) > 0.96 {
					base += 58.0
				}
				row[x] = v2ClampByte(base, 36, 224)
			}
		}
		return 44.0, 1.0, 0.0

	case "stealth-halftone", "art-constel":
		Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
		cw, ch := w/2, h/2
		cx, cy := float64(w)*0.5, float64(h)*0.55
		rot := float64(fi) * 0.045
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				ang := math.Atan2(float64(y)-cy, float64(x)-cx) + rot
				if math.Sin(ang*12.0) >= 0 {
					Y[y*w+x] = 205
				} else {
					Y[y*w+x] = 148
				}
			}
		}
		for y := 0; y < ch; y++ {
			for x := 0; x < cw; x++ {
				ang := math.Atan2(float64(y*2)-cy, float64(x*2)-cx) + rot
				if math.Sin(ang*12.0) >= 0 {
					U[y*cw+x] = 74
					V[y*cw+x] = 158
				} else {
					U[y*cw+x] = 128
					V[y*cw+x] = 198
				}
			}
		}
		if math.Abs(hueDeg) > 0.5 {
			ApplyYUVHueShift(dst, hueDeg)
		}
		return 44.0, 0.85, 16.0

	default:
		th := artTheme
		if th == ArtThemeNone {
			th = ArtThemeDeepDreamL2
		}
		RenderProceduralArtWithStyle(dst, fi*2+6, containerID, th, 36, 220, true, style)
		switch bgProf.ArtMode {
		case "stealth-sepia", "stealth-hatch-pen", "stealth-woodcut":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 117, 139, hueDeg, 36)
		case "stealth-guilloche":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 117, 119, hueDeg, 34)
		case "stealth-hatch-manga", "stealth-dither":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 128, 128, hueDeg, 36)
		case "stealth-cctv":
			v4FillTintedRect(dst.UPlane(), dst.VPlane(), w/2, 0, 0, w, h, 92, 86, hueDeg, 42)
		}
		return 46.0, 0.80, 22.0
	}
}

// EncodeChromaKeyFrame encodes a single variable-capacity optical frame with a live Chroma Key / PNG Alpha / Text
// foreground composited cleanly in front of the background data layer. 100% blind-decodable!
func EncodeChromaKeyFrame(dst, hostBG *YUVFrame, fg *ChromaKeyMaskFrame, bgProf Profile, hdr FrameHeader, payload []byte, style VisualStyle) error {
	w, h := dst.Width, dst.Height
	cellW, cellH, ok := ckGridCellSize(w, h)
	if !ok {
		return fmt.Errorf("resolução %dx%d incompatível com grade Chroma Key", w, h)
	}
	subMode := ChromaKeySubModeForProfile(bgProf)
	capBytes, numBlocks := ChromaKeyPayloadCapacity(fg, w, h, subMode)
	if len(payload) > capBytes {
		return fmt.Errorf("payload (%d B) excede capacidade livre do frame Chroma Key (%d B)", len(payload), capBytes)
	}

	ring := fg.HeaderRing & 1
	hdr.Version = 2
	hdr.ProfileID = ProfileChromaKey
	hdr.PayloadLen = uint32(len(payload))

	rs := GetRSCodec(179)
	mapPlain := ckPackProdHeader(subMode, ring, hdr, fg.Mask)
	mapCW := rs.EncodeInterleaved(mapPlain, ckHdrRawN)

	var payCW []byte
	if numBlocks > 0 && len(payload) > 0 {
		usedBlocks := (len(payload) + 178) / 179
		if usedBlocks > numBlocks {
			usedBlocks = numBlocks
		}
		payCW = rs.EncodeInterleaved(payload, usedBlocks*255)
	}

	// 1. Render stylized background
	amp, contrast, lift := ckRenderBackground(dst, hostBG, bgProf, int(hdr.FrameIndex), hdr.ContainerID, hdr.ArtTheme, style, subMode)
	Y := dst.YPlane()

	// 2. Write 255 perimeter header cells on the cleanest adaptive ring!
	for hi, cell := range ckProdHeaderRings[ring] {
		mx, my := cell%ckProdGridW, cell/ckProdGridW
		ckProdWriteHeaderCell(Y, w, cellW, cellH, mx, my, subMode, mapCW[hi], amp, contrast, lift)
	}

	// 3. Stream payload bitstream into all mask==1 cells + matching visual filler under mask==0 cells
	subX, subY := cellW/8, cellH/8
	n8 := subX * subY
	bitPos := 0
	totalBits := len(payCW) * 8
	nextBits := func(n int) int {
		v := 0
		for i := 0; i < n; i++ {
			var b int
			if bitPos < totalBits {
				b = int((payCW[bitPos>>3] >> uint(7-(bitPos&7))) & 1)
			}
			v = (v << 1) | b
			bitPos++
		}
		return v
	}

	for _, cell := range ckProdPayloadOrdRing[ring] {
		mx, my := cell%ckProdGridW, cell/ckProdGridW
		px0, py0 := mx*cellW, my*cellH
		isData := fg.Mask[cell] != 0
		for k := 0; k < n8; k++ {
			sx := px0 + (k%subX)*8
			sy := py0 + (k/subX)*8
			if subMode == CKSubModeMatrix {
				var nib byte
				if isData && bitPos < totalBits {
					nib = byte(nextBits(4))
				} else {
					hv := uint32((int(hdr.FrameIndex)+1)*73856093 ^ (sx+1)*19349663 ^ (sy+1)*83492791)
					nib = byte(hv & 0x0F)
				}
				ckProdWrite8x8Matrix(Y, w, sx, sy, nib)
			} else {
				var sym int
				if isData && bitPos < totalBits {
					sym = nextBits(2)
				} else {
					hv := uint32((int(hdr.FrameIndex)+1)*73856093 ^ (sx+1)*19349663 ^ (sy+1)*83492791)
					sym = int(hv & 3)
				}
				if subMode == CKSubModeHalftone {
					ckProdWrite8x8Halftone(Y, w, sx, sy, sym)
				} else {
					v4ApplyOrthogonalHatch4(Y, w, sx, sy, v4HatchFine4, sym, amp, contrast, lift)
				}
			}
		}
	}

	// 4. Composite despilled/alpha foreground & text cleanly IN FRONT!
	CompositeChromaKeyForeground(dst, fg)
	return nil
}

// DecodeChromaKeyFrame blindly decodes a ProfileChromaKey frame (recovering both the adaptive header ring,
// per-frame silhouette map, and variable-length payload with zero knowledge of the foreground source!).
func DecodeChromaKeyFrame(src *YUVFrame, hint DecodeHint) (*DecodeFrameResult, error) {
	w, h := src.Width, src.Height
	cellW, cellH, ok := ckGridCellSize(w, h)
	if !ok {
		return nil, errors.New("resolução incompatível com Chroma Key")
	}
	Y := src.YPlane()
	rs := GetRSCodec(179)

	type probePair struct {
		ring uint8
		sm   uint8
	}
	basePairs := []probePair{
		{CKRingTopBottom, CKSubModeHatch},
		{CKRingTopBottom, CKSubModeMatrix},
		{CKRingTopBottom, CKSubModeHalftone},
		{CKRingLeftRight, CKSubModeHatch},
		{CKRingLeftRight, CKSubModeMatrix},
		{CKRingLeftRight, CKSubModeHalftone},
	}
	tryOrder := basePairs
	if hint.HeaderKind == HeaderKindChromaKey {
		prefSM := uint8(hint.ExpectedPhase & 0x0F)
		prefRing := uint8((hint.ExpectedPhase >> 4) & 0x01)
		if prefSM <= CKSubModeHalftone {
			reord := make([]probePair, 0, len(basePairs))
			reord = append(reord, probePair{prefRing, prefSM})
			for _, p := range basePairs {
				if p.ring != prefRing || p.sm != prefSM {
					reord = append(reord, p)
				}
			}
			tryOrder = reord
		}
	}

	var (
		subMode  uint8
		ringMode uint8
		hdr      FrameHeader
		mask     []byte
		found    bool
	)
	hdrCW := make([]byte, ckHdrRawN)
	for _, pr := range tryOrder {
		for hi, cell := range ckProdHeaderRings[pr.ring] {
			mx, my := cell%ckProdGridW, cell/ckProdGridW
			hdrCW[hi] = ckProdReadHeaderCell(Y, w, cellW, cellH, mx, my, pr.sm)
		}
		plain, _, err := rs.DecodeInterleaved(hdrCW)
		if err != nil {
			continue
		}
		decSM, decRing, decHdr, decMask, ok := ckUnpackProdHeader(plain)
		if ok && decSM == pr.sm && decRing == pr.ring {
			subMode, ringMode, hdr, mask, found = decSM, decRing, decHdr, decMask, true
			break
		}
	}
	if !found {
		return nil, errors.New("cabeçalho Chroma Key (YCK1) não detectado")
	}
	if hdr.Flags&FlagVisualFiller != 0 {
		return nil, errors.New("frame visual filler Chroma Key")
	}
	if hdr.PayloadLen == 0 {
		hdr.ArtTheme = (subMode & 0x0F) | ((ringMode & 0x01) << 4)
		return &DecodeFrameResult{
			Header:     hdr,
			HeaderKind: HeaderKindChromaKey,
			Payload:    nil,
		}, nil
	}

	usedBlocks := (int(hdr.PayloadLen) + 178) / 179
	wantCWBytes := usedBlocks * 255
	gotCW := make([]byte, wantCWBytes)
	bitPos := 0
	totalBits := wantCWBytes * 8
	putBit := func(b byte) {
		if bitPos < totalBits && b != 0 {
			gotCW[bitPos>>3] |= 1 << uint(7-(bitPos&7))
		}
		bitPos++
	}

	subX, subY := cellW/8, cellH/8
	n8 := subX * subY

	for _, cell := range ckProdPayloadOrdRing[ringMode] {
		if bitPos >= totalBits {
			break
		}
		if mask[cell] == 0 {
			continue
		}
		mx, my := cell%ckProdGridW, cell/ckProdGridW
		px0, py0 := mx*cellW, my*cellH
		for k := 0; k < n8 && bitPos < totalBits; k++ {
			sx := px0 + (k%subX)*8
			sy := py0 + (k/subX)*8
			switch subMode {
			case CKSubModeMatrix:
				soft := ckProdRead8x8MatrixSoft(Y, w, sx, sy)
				for i := 0; i < 4; i++ {
					if soft[i] >= 0 {
						putBit(1)
					} else {
						putBit(0)
					}
				}
			case CKSubModeHalftone:
				sc := ckProdRead8x8HalftoneScores(Y, w, sx, sy)
				best := 0
				for s := 1; s < 4; s++ {
					if sc[s] > sc[best] {
						best = s
					}
				}
				putBit(byte((best >> 1) & 1))
				putBit(byte(best & 1))
			default:
				sc := ckProdRead8x8HatchScores(Y, w, sx, sy)
				best := 0
				for s := 1; s < 4; s++ {
					if sc[s] > sc[best] {
						best = s
					}
				}
				putBit(byte((best >> 1) & 1))
				putBit(byte(best & 1))
			}
		}
	}

	recPl, corr, rsErr := rs.DecodeInterleaved(gotCW)
	if rsErr != nil {
		return nil, fmt.Errorf("RS Chroma Key falhou no frame %d: %w", hdr.FrameIndex, rsErr)
	}
	if len(recPl) < int(hdr.PayloadLen) {
		return nil, fmt.Errorf("payload Chroma Key curto (%d < %d)", len(recPl), hdr.PayloadLen)
	}

	hdr.ArtTheme = (subMode & 0x0F) | ((ringMode & 0x01) << 4)
	return &DecodeFrameResult{
		Header:         hdr,
		HeaderKind:     HeaderKindChromaKey,
		Payload:        recPl[:hdr.PayloadLen],
		CorrectedBytes: corr,
		RawByteCount:   wantCWBytes,
	}, nil
}

// ============================================================================
// TEXT OVERLAY RENDERER (FFmpeg TrueType antialiased bold + outline & shadow!)
// ============================================================================

func escapeFFmpegFilterPath(p string) string {
	s := filepath.ToSlash(p)
	s = strings.ReplaceAll(s, `\`, `/`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

func findSystemBoldFont() string {
	candidates := []string{
		`C:\Windows\Fonts\segoeuib.ttf`,
		`C:\Windows\Fonts\arialbd.ttf`,
		`C:\Windows\Fonts\calibrib.ttf`,
		`C:\Windows\Fonts\verdanab.ttf`,
		`/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf`,
		`/System/Library/Fonts/Helvetica.ttc`,
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func normalizeHexColor(c, def string) string {
	s := strings.TrimSpace(strings.TrimPrefix(c, "#"))
	if len(s) == 6 {
		if _, err := strconv.ParseUint(s, 16, 32); err == nil {
			return "0x" + strings.ToUpper(s)
		}
	}
	return def
}

// RenderTextOverlayRGBA renders crisp multiline TrueType text with outline & shadow onto a transparent
// (dstW x dstH) RGBA buffer using FFmpeg libfreetype drawtext.
func RenderTextOverlayRGBA(ffmpegPath string, dstW, dstH int, cfg ChromaKeyConfig, lowPrio bool) ([]byte, error) {
	txt := strings.TrimSpace(cfg.Text)
	if txt == "" {
		return nil, nil
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}

	// Write text to temp UTF-8 file so accents, colons (btweb://), quotes & newlines never need fragile escaping!
	tf, err := os.CreateTemp("", "ytcloud-txt-*.txt")
	if err != nil {
		return nil, err
	}
	tmpTxt := tf.Name()
	_, _ = tf.WriteString(txt)
	_ = tf.Close()
	defer os.Remove(tmpTxt)

	fontSize := int(math.Round(float64(dstH) * 0.068 * cfg.EffectiveTextSize()))
	if fontSize < 16 {
		fontSize = 16
	}
	if fontSize > dstH/2 {
		fontSize = dstH / 2
	}
	opacity := cfg.EffectiveTextOpacity()
	fgCol := normalizeHexColor(cfg.TextColor, "0xFFFFFF")
	outRaw := strings.ToLower(strings.TrimSpace(cfg.TextOutline))
	borderW := fontSize / 13
	if borderW < 2 {
		borderW = 2
	}
	borderCol := normalizeHexColor(cfg.TextOutline, "0x000000")
	if outRaw == "none" || outRaw == "off" || outRaw == "transparent" {
		borderW = 0
	}

	ox := math.Max(-1.0, math.Min(1.0, cfg.TextX))
	oy := math.Max(-1.0, math.Min(1.0, cfg.TextY))
	xExpr := fmt.Sprintf("(w-text_w)/2+(%.4f*w*0.46)", ox)
	yExpr := fmt.Sprintf("(h-text_h)/2+(%.4f*h*0.46)", oy)

	parts := []string{
		fmt.Sprintf("textfile='%s'", escapeFFmpegFilterPath(tmpTxt)),
		fmt.Sprintf("fontsize=%d", fontSize),
		fmt.Sprintf("fontcolor=%s@%.2f", fgCol, opacity),
		fmt.Sprintf("x=%s", xExpr),
		fmt.Sprintf("y=%s", yExpr),
		"text_align=M+C",
		"line_spacing=10",
	}
	if font := findSystemBoldFont(); font != "" {
		parts = append(parts, fmt.Sprintf("fontfile='%s'", escapeFFmpegFilterPath(font)))
	}
	if borderW > 0 {
		parts = append(parts,
			fmt.Sprintf("borderw=%d", borderW),
			fmt.Sprintf("bordercolor=%s@%.2f", borderCol, math.Min(1.0, opacity*0.95)),
			fmt.Sprintf("shadowx=%d", maxIntCK(2, borderW/2)),
			fmt.Sprintf("shadowy=%d", maxIntCK(2, borderW/2)),
			fmt.Sprintf("shadowcolor=0x000000@%.2f", opacity*0.55),
		)
	}

	// color= outputs yuv420p by default (opaque alpha=255), so explicitly zero the RGBA alpha plane
	// with colorchannelmixer=aa=0.0 BEFORE drawtext paints the crisp antialiased text/outline/shadow!
	vf := "format=rgba,colorchannelmixer=aa=0.0,drawtext=" + strings.Join(parts, ":")
	cmd := exec.Command(ffmpegPath,
		"-loglevel", "error",
		"-f", "lavfi",
		"-i", fmt.Sprintf("color=c=black@0.0:s=%dx%d:d=0.1", dstW, dstH),
		"-vf", vf,
		"-frames:v", "1",
		"-f", "rawvideo", "-pix_fmt", "rgba", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(cmd, lowPrio)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil || len(out) < dstW*dstH*4 {
		return nil, fmt.Errorf("erro renderizando texto (%v): %s", err, strings.TrimSpace(stderr.String()))
	}
	return out[:dstW*dstH*4], nil
}

func maxIntCK(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ============================================================================
// FOREGROUND MEDIA STREAMER (videos, Shorts auto-crop, transparent PNG/WebP, & text!)
// ============================================================================

type ChromaKeySourceStream struct {
	dstW, dstH   int
	srcW, srcH   int
	offX, offY   int
	cfg          ChromaKeyConfig
	isStatic     bool
	staticMask   *ChromaKeyMaskFrame
	textRGBA     []byte // optional static text overlay composited on top of video frames!
	cmd          *exec.Cmd
	stdout       io.ReadCloser
	rawSubFrame  *YUVFrame
	placedCanvas *YUVFrame
}

func probeMediaDimensions(ffprobePath, ffmpegPath, mediaPath string, lowPrio bool) (int, int) {
	if ffprobePath == "" {
		ffprobePath = "ffprobe"
	}
	cmd := exec.Command(ffprobePath,
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=width,height",
		"-of", "csv=p=0:s=x",
		mediaPath,
	)
	sysutil.ApplySubprocessAttrs(cmd, lowPrio)
	if out, err := cmd.Output(); err == nil {
		parts := strings.Split(strings.TrimSpace(string(out)), "x")
		if len(parts) == 2 {
			w, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
			h, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
			if w > 0 && h > 0 {
				return w, h
			}
		}
	}
	return 0, 0
}

func detectPortraitCropFilter(ffmpegPath, mediaPath string, srcW, srcH int, cfg ChromaKeyConfig, lowPrio bool) (cropFilter string, outW, outH int) {
	sw := 180
	sh := (srcH * sw / srcW) &^ 1
	if sh < 32 {
		return "", srcW, srcH
	}
	trySample := func(ss string) []byte {
		args := []string{"-loglevel", "error"}
		if ss != "" {
			args = append(args, "-ss", ss)
		}
		args = append(args, "-i", mediaPath, "-vf", fmt.Sprintf("scale=%d:%d", sw, sh), "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1")
		c := exec.Command(ffmpegPath, args...)
		sysutil.ApplySubprocessAttrs(c, lowPrio)
		out, err := c.Output()
		if err != nil || len(out) < sw*sh*3/2 {
			return nil
		}
		return out
	}
	raw := trySample("1.0")
	if raw == nil {
		raw = trySample("")
	}
	if raw == nil {
		return "", srcW, srcH
	}
	sampleFr := NewYUVFrame(sw, sh)
	copy(sampleFr.Buf, raw[:len(sampleFr.Buf)])
	fg := ExtractChromaKeyForeground(sampleFr, cfg)

	minY, maxY := sh, -1
	for y := 0; y < sh; y++ {
		cnt := 0
		row := fg.Alpha[y*sw:]
		for x := 0; x < sw; x++ {
			if row[x] > 0.25 {
				cnt++
			}
		}
		if cnt >= 3 {
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxY <= minY {
		return "", srcW, srcH
	}
	span := maxY - minY
	pad := int(float64(span) * 0.24)
	if pad < sh/12 {
		pad = sh / 12
	}
	cMinY := minY - pad
	if cMinY < 0 {
		cMinY = 0
	}
	cMaxY := maxY + pad
	if cMaxY >= sh {
		cMaxY = sh - 1
	}
	origY := (cMinY * srcH / sh) &^ 1
	origH := ((cMaxY - cMinY + 1) * srcH / sh) &^ 1
	if origH < srcW/2 {
		origH = (srcW / 2) &^ 1
	}
	if origY+origH > srcH {
		origH = (srcH - origY) &^ 1
	}
	if origH >= srcH-16 {
		return "", srcW, srcH
	}
	return fmt.Sprintf("crop=%d:%d:0:%d", srcW, origH, origY), srcW, origH
}

func blitSubFrameOntoCanvas(dst, sub *YUVFrame, offX, offY int, keyY, keyU, keyV byte) {
	dw, dh := dst.Width, dst.Height
	sw, sh := sub.Width, sub.Height
	dY, dU, dV := dst.YPlane(), dst.UPlane(), dst.VPlane()
	for i := range dY {
		dY[i] = keyY
	}
	for i := range dU {
		dU[i] = keyU
		dV[i] = keyV
	}
	ox := offX &^ 1
	oy := offY &^ 1
	sY, sU, sV := sub.YPlane(), sub.UPlane(), sub.VPlane()
	for y := 0; y < sh; y++ {
		dy := oy + y
		if dy < 0 || dy >= dh {
			continue
		}
		xStart := 0
		if ox < 0 {
			xStart = -ox
		}
		xEnd := sw
		if ox+xEnd > dw {
			xEnd = dw - ox
		}
		if xStart < xEnd {
			copy(dY[dy*dw+ox+xStart:dy*dw+ox+xEnd], sY[y*sw+xStart:y*sw+xEnd])
		}
	}
	dcw, dch := dw/2, dh/2
	scw, sch := sw/2, sh/2
	cox, coy := ox/2, oy/2
	for y := 0; y < sch; y++ {
		dy := coy + y
		if dy < 0 || dy >= dch {
			continue
		}
		xStart := 0
		if cox < 0 {
			xStart = -cox
		}
		xEnd := scw
		if cox+xEnd > dcw {
			xEnd = dcw - cox
		}
		if xStart < xEnd {
			copy(dU[dy*dcw+cox+xStart:dy*dcw+cox+xEnd], sU[y*scw+xStart:y*scw+xEnd])
			copy(dV[dy*dcw+cox+xStart:dy*dcw+cox+xEnd], sV[y*scw+xStart:y*scw+xEnd])
		}
	}
}

func blitRGBAOntoCanvas(dstW, dstH int, subRGBA []byte, sw, sh, offX, offY int) []byte {
	canvas := make([]byte, dstW*dstH*4)
	for y := 0; y < sh; y++ {
		dy := offY + y
		if dy < 0 || dy >= dstH {
			continue
		}
		xStart := 0
		if offX < 0 {
			xStart = -offX
		}
		xEnd := sw
		if offX+xEnd > dstW {
			xEnd = dstW - offX
		}
		if xStart < xEnd {
			copy(canvas[(dy*dstW+offX+xStart)*4:(dy*dstW+offX+xEnd)*4], subRGBA[(y*sw+xStart)*4:(y*sw+xEnd)*4])
		}
	}
	return canvas
}

func rgbaHasNativeTransparency(rgba []byte) bool {
	var minA byte = 255
	var maxA byte = 0
	for i := 3; i < len(rgba); i += 4 {
		a := rgba[i]
		if a < minA {
			minA = a
		}
		if a > maxA {
			maxA = a
		}
	}
	return minA < 245 && maxA > 12
}

func computeChromaKeyPlacement(srcW, srcH, dstW, dstH int, cfg ChromaKeyConfig) (tw, th, offX, offY int) {
	if srcW <= 0 || srcH <= 0 {
		srcW, srcH = dstW, dstH
	}
	scaleFit := math.Min(float64(dstW)/float64(srcW), float64(dstH)/float64(srcH))
	effScale := scaleFit * cfg.EffectiveScale()
	tw = int(math.Round(float64(srcW)*effScale)) &^ 1
	th = int(math.Round(float64(srcH)*effScale)) &^ 1
	if tw < 16 {
		tw = 16
	}
	if th < 16 {
		th = 16
	}
	if tw > dstW*2 {
		tw = dstW * 2
	}
	if th > dstH*2 {
		th = dstH * 2
	}
	cx := (dstW - tw) / 2
	cy := (dstH - th) / 2
	offX = cx + int(math.Round(cfg.OffsetX*float64(dstW)*0.45))
	offY = cy + int(math.Round(cfg.OffsetY*float64(dstH)*0.45))
	return tw, th, offX &^ 1, offY &^ 1
}

func sampleCornerKeyYUV(sub *YUVFrame, cfg ChromaKeyConfig) (byte, byte, byte) {
	if ky, ku, kv, _, _, _, ok := ParseKeyColorHex(cfg.ColorHex); ok {
		return ky, ku, kv
	}
	Y, U, V := sub.YPlane(), sub.UPlane(), sub.VPlane()
	cw := sub.Width / 2
	var sY, sU, sV int
	cnt := 0
	for dy := 0; dy < 4 && dy*2 < sub.Height; dy++ {
		for dx := 0; dx < 4 && dx*2 < sub.Width; dx++ {
			sY += int(Y[(dy*2)*sub.Width+dx*2])
			sU += int(U[dy*cw+dx])
			sV += int(V[dy*cw+dx])
			cnt++
		}
	}
	if cnt == 0 {
		return 145, 54, 34
	}
	return byte(sY / cnt), byte(sU / cnt), byte(sV / cnt)
}

func loadStaticMediaMask(ffmpegPath, ffprobePath, mediaPath string, dstW, dstH int, cfg ChromaKeyConfig, lowPrio bool) (*ChromaKeyMaskFrame, error) {
	srcW, srcH := probeMediaDimensions(ffprobePath, ffmpegPath, mediaPath, lowPrio)
	tw, th, offX, offY := computeChromaKeyPlacement(srcW, srcH, dstW, dstH, cfg)

	// 1. Decode as RGBA first so PNG/WebP/TIFF transparent logos preserve 100% native alpha & green colors!
	cmdRGBA := exec.Command(ffmpegPath,
		"-loglevel", "error",
		"-i", mediaPath,
		"-vf", fmt.Sprintf("scale=%d:%d:flags=lanczos", tw, th),
		"-frames:v", "1",
		"-f", "rawvideo", "-pix_fmt", "rgba", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(cmdRGBA, lowPrio)
	if rawRGBA, err := cmdRGBA.Output(); err == nil && len(rawRGBA) >= tw*th*4 {
		subRGBA := rawRGBA[:tw*th*4]
		if rgbaHasNativeTransparency(subRGBA) {
			canvasRGBA := blitRGBAOntoCanvas(dstW, dstH, subRGBA, tw, th, offX, offY)
			return BuildChromaKeyMaskFromRGBA(canvasRGBA, dstW, dstH, cfg, true), nil
		}
	}

	// 2. Opaque image (solid green/blue/black/white background) -> Chroma Key + Despill!
	cropVF := ""
	effW, effH := srcW, srcH
	if srcW > 0 && srcH > 0 && (cfg.AutoCrop == 1 || (cfg.AutoCrop == 0 && srcH > srcW*12/10)) {
		cropVF, effW, effH = detectPortraitCropFilter(ffmpegPath, mediaPath, srcW, srcH, cfg, lowPrio)
		tw, th, offX, offY = computeChromaKeyPlacement(effW, effH, dstW, dstH, cfg)
	}
	vfParts := []string{}
	if cropVF != "" {
		vfParts = append(vfParts, cropVF)
	}
	vfParts = append(vfParts, fmt.Sprintf("scale=%d:%d:flags=lanczos", tw, th))

	cmdYUV := exec.Command(ffmpegPath,
		"-loglevel", "error",
		"-i", mediaPath,
		"-vf", strings.Join(vfParts, ","),
		"-frames:v", "1",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(cmdYUV, lowPrio)
	out, err := cmdYUV.Output()
	if err != nil || len(out) < tw*th*3/2 {
		return nil, fmt.Errorf("erro lendo imagem Chroma Key: %w", err)
	}
	sub := NewYUVFrame(tw, th)
	copy(sub.Buf, out[:len(sub.Buf)])
	ky, ku, kv := sampleCornerKeyYUV(sub, cfg)
	canvas := NewYUVFrame(dstW, dstH)
	blitSubFrameOntoCanvas(canvas, sub, offX, offY, ky, ku, kv)
	return ExtractChromaKeyForeground(canvas, cfg), nil
}

// OpenChromaKeyStream opens a local green-screen video, transparent PNG/WebP logo, and/or crisp text overlay.
func OpenChromaKeyStream(ffmpegPath, ffprobePath, mediaPath string, dstW, dstH, fps int, cfg ChromaKeyConfig, lowPrio bool) (*ChromaKeySourceStream, error) {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}

	var textRGBA []byte
	if cfg.HasText() {
		var err error
		textRGBA, err = RenderTextOverlayRGBA(ffmpegPath, dstW, dstH, cfg, lowPrio)
		if err != nil {
			return nil, err
		}
	}

	mediaPath = strings.Trim(strings.TrimSpace(mediaPath), `"`)
	// Text-only mode (no image/video file needed!)
	if mediaPath == "" {
		if len(textRGBA) == 0 {
			return nil, errors.New("nenhuma mídia Chroma Key ou texto informado")
		}
		fg := BuildChromaKeyMaskFromRGBA(textRGBA, dstW, dstH, cfg, true)
		return &ChromaKeySourceStream{
			dstW: dstW, dstH: dstH,
			cfg:        cfg,
			isStatic:   true,
			staticMask: fg,
		}, nil
	}

	if _, err := os.Stat(mediaPath); err != nil {
		return nil, fmt.Errorf("arquivo Chroma Key/Logo não encontrado: %w", err)
	}

	if isStaticImagePath(mediaPath) {
		fg, err := loadStaticMediaMask(ffmpegPath, ffprobePath, mediaPath, dstW, dstH, cfg, lowPrio)
		if err != nil {
			return nil, err
		}
		if len(textRGBA) > 0 {
			fg = MergeRGBAOntoMask(fg, textRGBA, cfg)
		}
		return &ChromaKeySourceStream{
			dstW: dstW, dstH: dstH,
			cfg:        cfg,
			isStatic:   true,
			staticMask: fg,
		}, nil
	}

	// Video/GIF stream with Chroma Key (+ optional text overlay composited on top!)
	srcW, srcH := probeMediaDimensions(ffprobePath, ffmpegPath, mediaPath, lowPrio)
	cropVF := ""
	effW, effH := srcW, srcH
	if srcW > 0 && srcH > 0 && (cfg.AutoCrop == 1 || (cfg.AutoCrop == 0 && srcH > srcW*12/10)) {
		cropVF, effW, effH = detectPortraitCropFilter(ffmpegPath, mediaPath, srcW, srcH, cfg, lowPrio)
	}
	tw, th, offX, offY := computeChromaKeyPlacement(effW, effH, dstW, dstH, cfg)

	vfParts := []string{}
	if cropVF != "" {
		vfParts = append(vfParts, cropVF)
	}
	vfParts = append(vfParts, fmt.Sprintf("scale=%d:%d:flags=lanczos", tw, th))
	if fps > 0 {
		vfParts = append(vfParts, fmt.Sprintf("fps=%d", fps))
	}
	cmd := exec.Command(ffmpegPath,
		"-loglevel", "error",
		"-stream_loop", "-1",
		"-i", mediaPath,
		"-vf", strings.Join(vfParts, ","),
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(cmd, lowPrio)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("erro iniciando FFmpeg para vídeo Chroma Key: %w", err)
	}
	return &ChromaKeySourceStream{
		dstW: dstW, dstH: dstH,
		srcW: tw, srcH: th,
		offX: offX, offY: offY,
		cfg:          cfg,
		textRGBA:     textRGBA,
		cmd:          cmd,
		stdout:       stdout,
		rawSubFrame:  NewYUVFrame(tw, th),
		placedCanvas: NewYUVFrame(dstW, dstH),
	}, nil
}

// NextFrame reads and extracts the next despilled/alpha foreground + 80x45 silhouette safety mask.
func (s *ChromaKeySourceStream) NextFrame() (*ChromaKeyMaskFrame, error) {
	if s.isStatic {
		return s.staticMask, nil
	}
	if err := readFullChunked(s.stdout, s.rawSubFrame.Buf); err != nil {
		return nil, err
	}
	ky, ku, kv := sampleCornerKeyYUV(s.rawSubFrame, s.cfg)
	blitSubFrameOntoCanvas(s.placedCanvas, s.rawSubFrame, s.offX, s.offY, ky, ku, kv)
	fg := ExtractChromaKeyForeground(s.placedCanvas, s.cfg)
	if len(s.textRGBA) > 0 {
		fg = MergeRGBAOntoMask(fg, s.textRGBA, s.cfg)
	}
	return fg, nil
}

func (s *ChromaKeySourceStream) Close() {
	if s == nil {
		return
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
}

// ExtractChromaKeyPreviewFrames decodes up to nFrames real foreground frames (supports video, transparent PNG/WebP, & text!).
func ExtractChromaKeyPreviewFrames(ffmpegPath, ffprobePath, mediaPath string, dstW, dstH, nFrames, fps int, cfg ChromaKeyConfig) ([]*ChromaKeyMaskFrame, error) {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}

	var textRGBA []byte
	if cfg.HasText() {
		var err error
		textRGBA, err = RenderTextOverlayRGBA(ffmpegPath, dstW, dstH, cfg, true)
		if err != nil {
			return nil, err
		}
	}

	mediaPath = strings.Trim(strings.TrimSpace(mediaPath), `"`)
	if mediaPath == "" {
		if len(textRGBA) == 0 {
			return nil, errors.New("nenhuma mídia ou texto")
		}
		return []*ChromaKeyMaskFrame{BuildChromaKeyMaskFromRGBA(textRGBA, dstW, dstH, cfg, true)}, nil
	}
	if _, err := os.Stat(mediaPath); err != nil {
		return nil, err
	}
	if isStaticImagePath(mediaPath) {
		fg, err := loadStaticMediaMask(ffmpegPath, ffprobePath, mediaPath, dstW, dstH, cfg, true)
		if err != nil {
			return nil, err
		}
		if len(textRGBA) > 0 {
			fg = MergeRGBAOntoMask(fg, textRGBA, cfg)
		}
		return []*ChromaKeyMaskFrame{fg}, nil
	}

	srcW, srcH := probeMediaDimensions(ffprobePath, ffmpegPath, mediaPath, true)
	cropVF := ""
	effW, effH := srcW, srcH
	if srcW > 0 && srcH > 0 && (cfg.AutoCrop == 1 || (cfg.AutoCrop == 0 && srcH > srcW*12/10)) {
		cropVF, effW, effH = detectPortraitCropFilter(ffmpegPath, mediaPath, srcW, srcH, cfg, true)
	}
	tw, th, offX, offY := computeChromaKeyPlacement(effW, effH, dstW, dstH, cfg)

	vfParts := []string{}
	if cropVF != "" {
		vfParts = append(vfParts, cropVF)
	}
	vfParts = append(vfParts, fmt.Sprintf("scale=%d:%d:flags=lanczos", tw, th))
	if fps > 0 {
		vfParts = append(vfParts, fmt.Sprintf("fps=%d", fps))
	}

	args := []string{"-loglevel", "error", "-ss", "0.8", "-i", mediaPath, "-vf", strings.Join(vfParts, ","), "-frames:v", strconv.Itoa(nFrames), "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1"}
	cmd := exec.Command(ffmpegPath, args...)
	sysutil.ApplySubprocessAttrs(cmd, true)
	raw, err := cmd.Output()
	if err != nil || len(raw) < tw*th*3/2 {
		args = []string{"-loglevel", "error", "-i", mediaPath, "-vf", strings.Join(vfParts, ","), "-frames:v", strconv.Itoa(nFrames), "-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1"}
		cmd = exec.Command(ffmpegPath, args...)
		sysutil.ApplySubprocessAttrs(cmd, true)
		raw, err = cmd.Output()
	}
	if err != nil {
		return nil, err
	}
	frBytes := tw * th * 3 / 2
	got := len(raw) / frBytes
	if got <= 0 {
		return nil, errors.New("nenhum frame decodificado do Chroma Key")
	}
	out := make([]*ChromaKeyMaskFrame, 0, got)
	sub := NewYUVFrame(tw, th)
	canvas := NewYUVFrame(dstW, dstH)
	for i := 0; i < got; i++ {
		copy(sub.Buf, raw[i*frBytes:(i+1)*frBytes])
		ky, ku, kv := sampleCornerKeyYUV(sub, cfg)
		blitSubFrameOntoCanvas(canvas, sub, offX, offY, ky, ku, kv)
		fg := ExtractChromaKeyForeground(canvas, cfg)
		if len(textRGBA) > 0 {
			fg = MergeRGBAOntoMask(fg, textRGBA, cfg)
		}
		out = append(out, fg)
	}
	return out, nil
}
