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
// HATCHING LAB — 6 DISTINCT ARTISTIC HATCHING / ENGRAVING FORMATS (8x to 12x VHS)
//   1. hatch-pen       : Fine Pen-and-Ink Engraving (0/45/90/135 deg period-4 lines, cream paper, 8x VHS)
//   2. hatch-cross     : Manga Cross-Hatch / Screentone (8 orthogonal states 3b/8x8, B&W ink, 12x VHS!)
//   3. hatch-color     : Colored Pencil Sketchbook (0/45/90/135 deg lines preserving full host color, 8x VHS)
//   4. hatch-woodcut   : Bold Woodcut / Cordel Linocut (thick 4px carved gouges, 3b/8x8, 12x VHS!)
//   5. hatch-blueprint : Architectural CAD Blueprint (Prussian blue + white edge outlines + 4-angle hatch, 8x VHS)
//   6. hatch-guilloche : Banknote Intaglio / Currency Engraving (wavy olive-green Guilloche lines, 8x VHS)
// ============================================================================

// 4 strictly orthogonal period-4 fine line bases in 8x8 (0 deg, 90 deg, +45 deg, -45 deg):
// dot(T_i, T_j) == 0 for ALL i != j, exact 32 (+1) and 32 (-1) pixels per 8x8!
var hatchFine4 [4][64]float64

// 4 curved banknote intaglio bases (smooth wavy sinusoidal strokes in 4 angles, exact zero mean)
var hatchWave4 [4][64]float64

func init() {
	for dy := 0; dy < 8; dy++ {
		for dx := 0; dx < 8; dx++ {
			i := dy*8 + dx
			// 0: Horizontal fine strokes (2px ink / 2px gap)
			if (dy & 3) < 2 {
				hatchFine4[0][i] = 1
			} else {
				hatchFine4[0][i] = -1
			}
			// 1: Vertical fine strokes
			if (dx & 3) < 2 {
				hatchFine4[1][i] = 1
			} else {
				hatchFine4[1][i] = -1
			}
			// 2: +45 deg diagonal fine strokes (/)
			if ((dx + dy) & 3) < 2 {
				hatchFine4[2][i] = 1
			} else {
				hatchFine4[2][i] = -1
			}
			// 3: -45 deg counter-diagonal fine strokes (\)
			if ((dx - dy + 8) & 3) < 2 {
				hatchFine4[3][i] = 1
			} else {
				hatchFine4[3][i] = -1
			}

			// Smooth cosine Guilloché banknote strokes (period-4 harmonic in 4 orthogonal directions!)
			// Using cos(pi*(u+0.5)/2) gives exact orthogonality AND buttery engraved lines!
			fx := float64(dx) + 0.5
			fy := float64(dy) + 0.5
			hatchWave4[0][i] = math.Cos(math.Pi * fy / 2.0)
			hatchWave4[1][i] = math.Cos(math.Pi * fx / 2.0)
			hatchWave4[2][i] = math.Cos(math.Pi * (fx + fy) / 2.0)
			hatchWave4[3][i] = math.Cos(math.Pi * (fx - fy) / 2.0)
		}
	}
}

// Helper: project an 8x8 Y block onto ONE chosen orthogonal template T[sym] (zeroing out the other 3 orthogonal templates!)
// Preserves all sharp image edges NOT colliding with the 4 hatch templates -> zero host interference!
func applyOrthogonalHatch4(Y []byte, stride, px, py int, tpl [4][64]float64, sym int, targetAmp float64, contrastScale, baseLift float64) {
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
	// Precompute norm^2 for each template
	var norm2 [4]float64
	for t := 0; t < 4; t++ {
		var s float64
		for i := 0; i < 64; i++ {
			s += tpl[t][i] * tpl[t][i]
		}
		norm2[t] = s
	}
	// 3-iteration clamped Gram-Schmidt projection: sets <buf, tpl[sym]> = targetAmp and <buf, tpl[other]> = 0!
	for iter := 0; iter < 3; iter++ {
		var deltas [4]float64
		maxD := 0.0
		for t := 0; t < 4; t++ {
			var dot float64
			for i := 0; i < 64; i++ {
				dot += buf[i] * tpl[t][i]
			}
			cur := dot / norm2[t]
			want := 0.0
			if t == sym {
				want = targetAmp
			}
			d := want - cur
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

func decodeHatch4(src *YUVFrame, tpl [4][64]float64, rawLen int, useSign bool) []byte {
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
			putBit(byte((bestT >> 1) & 1))
			putBit(byte(bestT & 1))
			if useSign {
				if dots[bestT] >= 0 {
					putBit(1)
				} else {
					putBit(0)
				}
			}
		}
	}
	return out
}

func hatchCap2b(w, h int) int { return ((w / 8) * (h / 8) * 2) / 8 }
func hatchCap3b(w, h int) int { return ((w / 8) * (h / 8) * 3) / 8 }

// --- 1. BICO DE PENA / GRAVURA CLÁSSICA (8.0x VHS: 4 fine line angles on warm antique paper) ---
func encodeHatchPen(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	// Warm cream antique sketchbook paper
	for i := range U {
		U[i] = 119
		V[i] = 136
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next2()
			// Darker areas get bolder pen pressure, brighter areas stay lighter (minimum 38 for VP9!)
			var s float64
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					s += float64(row[dx])
				}
			}
			darkness := 1.0 - math.Max(0, math.Min(1, (s/64.0-16.0)/219.0))
			amp := 40.0 + 18.0*darkness
			applyOrthogonalHatch4(Y, w, px, py, hatchFine4, sym, amp, 0.72, 34.0)
		}
	}
}

// --- 2. HACHURA CRUZADA / MANGÁ (12.0x VHS: 3b/8x8 crisp B&W ink-on-white + shadow cross-tone!) ---
func encodeHatchCross(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	// Pure B&W Manga ink paper
	for i := range U {
		U[i] = 128
		V[i] = 128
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next3()
			tIdx := sym >> 1
			sign := 1.0
			if (sym & 1) == 0 {
				sign = -1.0
			}
			// High-contrast crisp Manga ink look (preserves sharp edges via orthogonal projection!)
			applyOrthogonalHatch4(Y, w, px, py, hatchFine4, tIdx, sign*52.0, 0.76, 26.0)
		}
	}
}

// --- 3. HACHURA COLORIDA / LÁPIS DE COR (8.0x VHS: full vibrant host colors + crisp pencil strokes!) ---
func encodeHatchColor(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	// Slight colored-pencil sketchbook saturation boost
	for i := range U {
		U[i] = v2ClampByte(128.0+(float64(U[i])-128.0)*1.15, 20, 236)
		V[i] = v2ClampByte(128.0+(float64(V[i])-128.0)*1.15, 20, 236)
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next2()
			applyOrthogonalHatch4(Y, w, px, py, hatchFine4, sym, 42.0, 0.84, 20.0)
		}
	}
}

// --- 4. XILOGRAVURA / CORDEL (12.0x VHS: bold 4px woodcut gouge strokes, warm craft paper!) ---
func encodeHatchWoodcut(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	hY := host.YPlane()
	// Warm aged Cordel kraft-paper tint
	for i := range U {
		U[i] = 114
		V[i] = 142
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next3()
			tIdx := sym >> 1
			sign := 1.0
			if (sym & 1) == 0 {
				sign = -1.0
			}
			// Posterized woodcut contrast: shadows drop deep black, highlights pop cream!
			var sum float64
			for dy := 0; dy < 8; dy++ {
				row := hY[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					sum += float64(row[dx])
				}
			}
			norm := (sum/64.0 - 16.0) / 219.0
			// S-curve woodcut contrast
			sCurve := norm * norm * (3.0 - 2.0*norm)
			mean := 68.0 + sCurve*112.0
			tpl := v3DitherTpl[tIdx]
			for dy := 0; dy < 8; dy++ {
				row := Y[(py+dy)*w+px:]
				for dx := 0; dx < 8; dx++ {
					// Add bold carved woodcut gouge texture along the stroke
					v := mean + sign*54.0*tpl[dy*8+dx]
					row[dx] = v2ClampByte(v, 16, 235)
				}
			}
		}
	}
}

func decodeHatchWoodcut(src *YUVFrame, rawLen int) []byte {
	return decodeStealthDitherGrid(src, 0, 0, src.Width, src.Height, rawLen)
}

// --- 5. BLUEPRINT / DESENHO TÉCNICO (8.0x VHS: Prussian blue + Sobel white edges + 4-angle drafting hatch!) ---
func encodeHatchBlueprint(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	hY := host.YPlane()
	// Classic Prussian Architectural Blueprint Cyan-Blue paper!
	for i := range U {
		U[i] = 176
		V[i] = 94
	}
	// Pre-render glowing white CAD edge-detection contour map + subtle blueprint shading into Y!
	for y := 0; y < h; y++ {
		ym := y - 1
		if ym < 0 {
			ym = 0
		}
		yp := y + 1
		if yp >= h {
			yp = h - 1
		}
		row := Y[y*w:]
		for x := 0; x < w; x++ {
			xm := x - 1
			if xm < 0 {
				xm = 0
			}
			xp := x + 1
			if xp >= w {
				xp = w - 1
			}
			gx := float64(hY[y*w+xp]) - float64(hY[y*w+xm])
			gy := float64(hY[yp*w+x]) - float64(hY[ym*w+x])
			edge := math.Hypot(gx, gy) * 1.45
			// Subtle CAD architectural grid lines every 64px!
			grid := 0.0
			if x%64 == 0 || y%64 == 0 {
				grid = 28.0
			}
			base := 56.0 + (float64(hY[y*w+x])-16.0)*0.34 + edge + grid
			row[x] = v2ClampByte(base, 24, 230)
		}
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next2()
			applyOrthogonalHatch4(Y, w, px, py, hatchFine4, sym, 42.0, 1.0, 0.0)
		}
	}
}

// --- 6. GRAVURA DE CÉDULA / GUILLOCHÉ INTAGLIO (8.0x VHS: banknote olive-green wavy sinusoidal engraving!) ---
func encodeHatchGuilloche(dst, host *YUVFrame, raw []byte, fi int) {
	w, h := dst.Width, dst.Height
	copy(dst.Buf, host.Buf)
	Y, U, V := dst.YPlane(), dst.UPlane(), dst.VPlane()
	// Classic US Dollar / Banknote olive-emerald security paper palette
	for i := range U {
		U[i] = 117
		V[i] = 119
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
	for by := 0; by < rows8; by++ {
		py := by * 8
		for bx := 0; bx < cols8; bx++ {
			px := bx * 8
			sym := next2()
			// Smooth cosine Guilloché engraving waves (peak amplitude ±56 -> RMS ~40!)
			applyOrthogonalHatch4(Y, w, px, py, hatchWave4, sym, 56.0, 0.78, 26.0)
		}
	}
}

func TestHatchingLab(t *testing.T) {
	if os.Getenv("YTCLOUD_HATCH_LAB") == "" {
		t.Skip("set YTCLOUD_HATCH_LAB=1 to run Hatching Lab")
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

	type hSpec struct {
		code string
		name string
		cap  func(w, h int) int
		enc  func(dst, host *YUVFrame, raw []byte, fi int)
		dec  func(src *YUVFrame, rawLen int) []byte
	}
	specs := []hSpec{
		{"hatch-pen", "Bico de Pena / Gravura (8x VHS)", hatchCap2b, encodeHatchPen, func(s *YUVFrame, n int) []byte { return decodeHatch4(s, hatchFine4, n, false) }},
		{"hatch-cross", "Hachura Manga P&B (12x VHS)", hatchCap3b, encodeHatchCross, func(s *YUVFrame, n int) []byte { return decodeHatch4(s, hatchFine4, n, true) }},
		{"hatch-color", "Lapis de Cor / Sketch Colorido (8x VHS)", hatchCap2b, encodeHatchColor, func(s *YUVFrame, n int) []byte { return decodeHatch4(s, hatchFine4, n, false) }},
		{"hatch-woodcut", "Xilogravura / Cordel (12x VHS)", hatchCap3b, encodeHatchWoodcut, decodeHatchWoodcut},
		{"hatch-blueprint", "Blueprint / Desenho Tecnico (8x VHS)", hatchCap2b, encodeHatchBlueprint, func(s *YUVFrame, n int) []byte { return decodeHatch4(s, hatchFine4, n, false) }},
		{"hatch-guilloche", "Gravura de Cedula / Guilloche (8x VHS)", hatchCap2b, encodeHatchGuilloche, func(s *YUVFrame, n int) []byte { return decodeHatch4(s, hatchWave4, n, false) }},
	}

	rs := GetRSCodec(179) // 30% FEC
	tmpDir := t.TempDir()
	refVHSRaw := stealthTotalBytes("stealth-vhs", w, h)

	// 3 columns x 2 rows high-res preview (480x270 per tile -> crisp strokes clearly visible!)
	const tileW, tileH = 480, 270
	const gifFrames = 8
	sheet := image.NewRGBA(image.Rect(0, 0, tileW*3, tileH*2))
	gifAnim := &gif.GIF{}
	gifCanvas := make([]*image.RGBA, gifFrames)
	for g := 0; g < gifFrames; g++ {
		gifCanvas[g] = image.NewRGBA(image.Rect(0, 0, tileW*3, tileH*2))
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
			ox, oy := (si%3)*tileW, (si/3)*tileH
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
		if f, err := os.Create(filepath.Join(artDir, "hatching_lab_preview.png")); err == nil {
			_ = png.Encode(f, sheet)
			_ = f.Close()
		}
		for g := 0; g < gifFrames; g++ {
			palImg := image.NewPaletted(gifCanvas[g].Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(palImg, palImg.Bounds(), gifCanvas[g], image.Point{})
			gifAnim.Image = append(gifAnim.Image, palImg)
			gifAnim.Delay = append(gifAnim.Delay, 12)
		}
		if f, err := os.Create(filepath.Join(artDir, "hatching_lab_motion.gif")); err == nil {
			_ = gif.EncodeAll(f, gifAnim)
			_ = f.Close()
		}
	}
}
