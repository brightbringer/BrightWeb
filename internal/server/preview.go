package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"ytcloud/internal/codec"
	"ytcloud/internal/media"
	"ytcloud/internal/sysutil"
	"ytcloud/internal/youtube"
)

var (
	steamboatOnce   sync.Once
	steamboatFrames [][]byte // nFrames slices of 320x180 grayscale Y
	steamboatW      int
	steamboatH      int

	previewPalOnce sync.Once
	previewPalette color.Palette
	grayLUT        [256]uint8

	previewCacheMu sync.Mutex
	previewCache   = map[string][]byte{}
)

func loadSteamboatHost() ([][]byte, int, int) {
	steamboatOnce.Do(func() {
		f, err := webFS.Open("web/previews/steamboat_host.gif")
		if err != nil {
			return
		}
		defer f.Close()
		g, err := gif.DecodeAll(f)
		if err != nil || len(g.Image) == 0 {
			return
		}
		w := g.Config.Width
		h := g.Config.Height
		if w <= 0 || h <= 0 {
			b := g.Image[0].Bounds()
			w, h = b.Dx(), b.Dy()
		}
		frames := make([][]byte, 0, len(g.Image))
		canvas := make([]byte, w*h)
		for _, img := range g.Image {
			b := img.Bounds()
			pal := img.Palette
			for y := b.Min.Y; y < b.Max.Y && y < h; y++ {
				for x := b.Min.X; x < b.Max.X && x < w; x++ {
					ci := img.ColorIndexAt(x, y)
					r, gr, bl, a := pal[ci].RGBA()
					if a == 0 {
						continue
					}
					lum := (r*299 + gr*587 + bl*114) / 1000
					canvas[y*w+x] = byte(lum >> 8)
				}
			}
			cp := make([]byte, len(canvas))
			copy(cp, canvas)
			frames = append(frames, cp)
		}
		steamboatW, steamboatH, steamboatFrames = w, h, frames
	})
	return steamboatFrames, steamboatW, steamboatH
}

func getPreviewPalette() color.Palette {
	previewPalOnce.Do(func() {
		// 216-color 6x6x6 uniform RGB cube + 32 dedicated smooth grayscale tones = 248 colors!
		pal := make(color.Palette, 0, 248)
		for r := 0; r < 6; r++ {
			for g := 0; g < 6; g++ {
				for b := 0; b < 6; b++ {
					pal = append(pal, color.RGBA{
						R: uint8(r * 51),
						G: uint8(g * 51),
						B: uint8(b * 51),
						A: 255,
					})
				}
			}
		}
		for i := 0; i < 32; i++ {
			v := uint8(i * 255 / 31)
			pal = append(pal, color.RGBA{R: v, G: v, B: v, A: 255})
		}
		for v := 0; v < 256; v++ {
			grayLUT[v] = uint8(216 + (v*31+127)/255)
		}
		previewPalette = pal
	})
	return previewPalette
}

// upscaleGray4x expands a 320x180 grayscale slice into a 1280x720 YUVFrame Y-plane with smooth bilinear interpolation.
func upscaleGray4x(src []byte, sw, sh int, dst *codec.YUVFrame) {
	Y := dst.YPlane()
	dw, dh := dst.Width, dst.Height
	for y := 0; y < dh; y++ {
		sy := y >> 2
		sy1 := sy + 1
		if sy1 >= sh {
			sy1 = sh - 1
		}
		wy := y & 3
		iwy := 4 - wy
		sRow0 := sy * sw
		sRow1 := sy1 * sw
		dRow := y * dw
		for x := 0; x < dw; x++ {
			sx := x >> 2
			sx1 := sx + 1
			if sx1 >= sw {
				sx1 = sw - 1
			}
			wx := x & 3
			iwx := 4 - wx
			v00 := int(src[sRow0+sx])
			v10 := int(src[sRow0+sx1])
			v01 := int(src[sRow1+sx])
			v11 := int(src[sRow1+sx1])
			val := ((v00*iwx+v10*wx)*iwy + (v01*iwx+v11*wx)*wy + 8) >> 4
			Y[dRow+x] = byte(val)
		}
	}
}

var bayer2x2 = [2][2]int{
	{-12, 12},
	{4, -4},
}

// downsampleYUVToPaletted converts a 1280x720 YUV420p frame into a crisp 320x180 paletted GIF frame.
// When zoom2x is true (used for fine 8x8 geometric/angular patterns), it crops the top-center 640x360
// region at 2:1 so every 8x8 tile renders at 4x4 pixels (making lines, crystals, triangles & Truchet curves
// clearly visible while still showing the top header bar when hide_header=false!).
func downsampleYUVToPaletted(f *codec.YUVFrame, pal color.Palette) *image.Paletted {
	return downsampleYUVToPalettedMode(f, pal, false)
}

func downsampleYUVToPalettedMode(f *codec.YUVFrame, pal color.Palette, zoom2x bool) *image.Paletted {
	return downsampleYUVToPalettedSize(f, pal, 320, 180, zoom2x)
}

func downsampleYUVToPalettedSize(f *codec.YUVFrame, pal color.Palette, pw, ph int, zoom2x bool) *image.Paletted {
	img := image.NewPaletted(image.Rect(0, 0, pw, ph), pal)
	Y := f.YPlane()
	U := f.UPlane()
	V := f.VPlane()
	w := f.Width
	uvW := w / 2

	step := w / pw
	if step < 1 {
		step = 1
	}
	xOff := 0
	if zoom2x && step >= 4 && f.Width >= pw*2 && f.Height >= ph*2 {
		step = 2
		xOff = (f.Width - pw*2) / 2
	}

	for py := 0; py < ph; py++ {
		sy := py*step + step/2
		if sy >= f.Height {
			sy = f.Height - 1
		}
		cy := sy >> 1
		yOff := sy * w
		uvOff := cy * uvW
		dRow := py * pw
		bRow := bayer2x2[py&1]
		for px := 0; px < pw; px++ {
			sx := xOff + px*step + step/2
			if sx >= w {
				sx = w - 1
			}
			yv := int(Y[yOff+sx])
			uv := int(U[uvOff+(sx>>1)]) - 128
			vv := int(V[uvOff+(sx>>1)]) - 128

			// Fast studio-range BT.601 YUV -> RGB
			c := yv - 16
			if c < 0 {
				c = 0
			}
			r := (298*c + 409*vv + 128) >> 8
			g := (298*c - 100*uv - 208*vv + 128) >> 8
			b := (298*c + 516*uv + 128) >> 8

			d := bRow[px&1]
			// Use dedicated 32-step grayscale ramp for near-neutral pixels (cleaner Steamboat Willie & B&W header!)
			maxDiff := r - g
			if maxDiff < 0 {
				maxDiff = -maxDiff
			}
			dg := g - b
			if dg < 0 {
				dg = -dg
			}
			if dg > maxDiff {
				maxDiff = dg
			}
			if maxDiff <= 8 {
				lum := (r + g + b) / 3
				if lum < 0 {
					lum = 0
				} else if lum > 255 {
					lum = 255
				}
				img.Pix[dRow+px] = grayLUT[lum]
				continue
			}

			r += d
			g += d
			b += d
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
			ri := (r*5 + 127) / 255
			gi := (g*5 + 127) / 255
			bi := (b*5 + 127) / 255
			img.Pix[dRow+px] = uint8(ri*36 + gi*6 + bi)
		}
	}
	return img
}

// GeneratePreviewGIF renders an authentic 10-frame animated GIF using the real YTCloud optical codec
// for any combination of (profile, theme, maskIntensity, hideHeaderBar, useHost) — including the real top header bar!
func GeneratePreviewGIF(profCode, themeCode, intensityCode string, hideHeader bool) ([]byte, error) {
	return GeneratePreviewGIFWithHost(profCode, themeCode, intensityCode, hideHeader, false)
}

func GeneratePreviewGIFWithHost(profCode, themeCode, intensityCode string, hideHeader, forceHost bool) ([]byte, error) {
	return GeneratePreviewGIFCustom(profCode, themeCode, intensityCode, hideHeader, forceHost, false, false)
}

// ParseVisualStyleQuery extracts VisualStyle parameters from URL query parameters.
func ParseVisualStyleQuery(q url.Values) codec.VisualStyle {
	pf := func(k string) float64 {
		v := strings.TrimSpace(q.Get(k))
		if v == "" {
			return 0
		}
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	vs := codec.VisualStyle{
		HueDeg:           pf("hue"),
		VignetteStrength: pf("vignette"),
		FractalScale:     pf("scale"),
		FractalParamA:    pf("param_a"),
		FractalParamB:    pf("param_b"),
		FocusX:           pf("focus_x"),
		FocusY:           pf("focus_y"),
		MotionPrompt:     strings.TrimSpace(q.Get("motion_prompt")),
		ChromaKey: codec.ChromaKeyConfig{
			Source:      strings.Trim(strings.TrimSpace(q.Get("ck_source")), `"`),
			ColorHex:    strings.TrimSpace(q.Get("ck_color")),
			Tolerance:   pf("ck_tol"),
			Softness:    pf("ck_soft"),
			Despill:     pf("ck_despill"),
			Scale:       pf("ck_scale"),
			OffsetX:     pf("ck_ox"),
			OffsetY:     pf("ck_oy"),
			EdgeMargin:  int(math.Round(pf("ck_margin"))),
			AlphaCutoff: pf("ck_alpha"),
			ShowMask:    q.Get("ck_show_mask") == "1" || q.Get("ck_show_mask") == "true",
			Text:        q.Get("ck_text"),
			TextColor:   strings.TrimSpace(q.Get("ck_text_color")),
			TextOutline: strings.TrimSpace(q.Get("ck_text_outline")),
			TextSize:    pf("ck_text_size"),
			TextX:       pf("ck_text_x"),
			TextY:       pf("ck_text_y"),
			TextOpacity: pf("ck_text_op"),
		},
	}
	if q.Get("vignette") == "0" {
		vs.VignetteStrength = -1 // explicit 0% vignette
	}
	if q.Get("ck_despill") == "0" {
		vs.ChromaKey.Despill = -1 // explicit 0% despill
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("ck_autocrop"))) {
	case "1", "true", "on":
		vs.ChromaKey.AutoCrop = 1
	case "0", "false", "off", "-1":
		vs.ChromaKey.AutoCrop = -1
	}
	return vs
}

var (
	ckCacheMu       sync.Mutex
	ckPreviewFrames = map[string][]*codec.ChromaKeyMaskFrame{}
)

func ckCachedURLPath(rawURL string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	cacheDir := filepath.Join(os.TempDir(), "ytcloud-ck-cache")
	return filepath.Join(cacheDir, "ck_"+hex.EncodeToString(h[:8])+".mp4")
}

// ResolveChromaKeyMedia resolves a local video/image path OR downloads & caches a remote/YouTube
// green-screen link into a local temp file so both Live Preview and Encoding reuse it instantly!
func ResolveChromaKeyMedia(tools media.ToolStatus, ytOpts youtube.YtDlpOptions, rawSource string) (localPath string, fromURL bool, err error) {
	src := strings.Trim(strings.TrimSpace(rawSource), `"`)
	if src == "" {
		return "", false, fmt.Errorf("informe um arquivo de vídeo/imagem ou link do YouTube")
	}
	lower := strings.ToLower(src)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		st, sErr := os.Stat(src)
		if sErr != nil || st.IsDir() {
			return "", false, fmt.Errorf("arquivo Chroma Key não encontrado: %s", src)
		}
		return src, false, nil
	}

	target := ckCachedURLPath(src)
	if st, sErr := os.Stat(target); sErr == nil && st.Size() > 1024 {
		return target, true, nil
	}
	if !tools.HasYtDlp {
		return "", true, fmt.Errorf("yt-dlp necessário para baixar vídeos Chroma Key do YouTube")
	}
	_ = os.MkdirAll(filepath.Dir(target), 0o755)
	tmpOut := target + ".tmp.%(ext)s"
	runDL := func(extraArgs []string, fmtStr string) (string, error) {
		args := []string{"--no-playlist", "--no-warnings"}
		if tools.FFmpegPath != "" {
			args = append(args, "--ffmpeg-location", filepath.Dir(tools.FFmpegPath))
		}
		if tools.JSRuntime != "" {
			args = append(args, "--js-runtimes", tools.JSRuntime)
		}
		if ytOpts.CookiesBrowser != "" {
			args = append(args, "--cookies-from-browser", ytOpts.CookiesBrowser)
		} else if ytOpts.CookiesFile != "" {
			args = append(args, "--cookies", ytOpts.CookiesFile)
		}
		args = append(args, extraArgs...)
		args = append(args, "-f", fmtStr, "--merge-output-format", "mp4", "-o", tmpOut, src)
		cmd := exec.Command(tools.YtDlpPath, args...)
		sysutil.ApplySubprocessAttrs(cmd, true)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		e := cmd.Run()
		return strings.TrimSpace(stderr.String()), e
	}

	fmtPref := "bestvideo[height<=1080][ext=mp4]+bestaudio[ext=m4a]/bestvideo[height<=1080]/best[height<=1080]/best"
	errMsg, dlErr := runDL(nil, fmtPref)
	if dlErr != nil {
		errMsg, dlErr = runDL([]string{"--extractor-args", "youtube:player_client=android,web"}, fmtPref)
	}
	if dlErr != nil {
		errMsg, dlErr = runDL([]string{"--extractor-args", "youtube:player_client=android,web"}, "best")
	}
	if dlErr != nil {
		return "", true, fmt.Errorf("erro baixando vídeo Chroma Key: %v — %s", dlErr, errMsg)
	}
	matches, _ := filepath.Glob(target + ".tmp.*")
	for _, m := range matches {
		if strings.HasSuffix(m, ".part") {
			continue
		}
		_ = os.Remove(target)
		if rErr := os.Rename(m, target); rErr == nil {
			return target, true, nil
		}
		return m, true, nil
	}
	return "", true, fmt.Errorf("não foi possível localizar o vídeo Chroma Key baixado")
}

func loadChromaKeyPreviewFrames(cfg codec.ChromaKeyConfig, w, h, nFrames int) []*codec.ChromaKeyMaskFrame {
	if !cfg.Enabled() {
		return nil
	}
	src := strings.Trim(strings.TrimSpace(cfg.Source), `"`)
	localPath := ""
	var mtime int64
	var sz int64
	if src != "" {
		localPath = src
		lower := strings.ToLower(src)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			cached := ckCachedURLPath(src)
			if st, err := os.Stat(cached); err == nil && st.Size() > 1024 {
				localPath = cached
				mtime, sz = st.ModTime().UnixNano(), st.Size()
			} else if !cfg.HasText() {
				return nil
			} else {
				localPath = ""
			}
		} else if st, err := os.Stat(localPath); err == nil && !st.IsDir() {
			mtime, sz = st.ModTime().UnixNano(), st.Size()
		} else if !cfg.HasText() {
			return nil
		} else {
			localPath = ""
		}
	}
	key := fmt.Sprintf("%s|%d|%d|%s|%.1f|%.1f|%.2f|%.2f|%.2f|%.2f|%d|%d|%.4f|t:%s|%s|%s|%.2f|%.2f|%.2f|%.2f",
		localPath, mtime, sz,
		cfg.ColorHex, cfg.Tolerance, cfg.Softness, cfg.Despill, cfg.Scale, cfg.OffsetX, cfg.OffsetY, cfg.AutoCrop,
		cfg.EdgeMargin, cfg.AlphaCutoff,
		cfg.Text, cfg.TextColor, cfg.TextOutline, cfg.TextSize, cfg.TextX, cfg.TextY, cfg.TextOpacity)
	ckCacheMu.Lock()
	if cached, ok := ckPreviewFrames[key]; ok {
		ckCacheMu.Unlock()
		return cached
	}
	ckCacheMu.Unlock()

	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		return nil
	}
	frames, err := codec.ExtractChromaKeyPreviewFrames(tools.FFmpegPath, tools.FFprobePath, localPath, w, h, nFrames, 12, cfg)
	if err != nil || len(frames) == 0 {
		return nil
	}
	ckCacheMu.Lock()
	if len(ckPreviewFrames) > 8 {
		ckPreviewFrames = map[string][]*codec.ChromaKeyMaskFrame{}
	}
	ckPreviewFrames[key] = frames
	ckCacheMu.Unlock()
	return frames
}

// ChromaKeyInspectResult reports live safety-mask health for the Expanded Preview Studio UI.
type ChromaKeyInspectResult struct {
	Active         bool    `json:"active"`
	FreePct        float64 `json:"free_pct"`
	HeaderBlocked  int     `json:"header_blocked"`
	HeaderMaxTol   int     `json:"header_max_tol"`
	HeaderRing     string  `json:"header_ring"`
	HasNativeAlpha bool    `json:"has_native_alpha"`
	Safe           bool    `json:"safe"`
	Warning        string  `json:"warning,omitempty"`
}

// InspectChromaKeyMask computes live safety & capacity telemetry for a ChromaKeyConfig (reusing preview cache!).
func InspectChromaKeyMask(cfg codec.ChromaKeyConfig) ChromaKeyInspectResult {
	if !cfg.Enabled() {
		return ChromaKeyInspectResult{Active: false, HeaderMaxTol: 38}
	}
	frames := loadChromaKeyPreviewFrames(cfg, 1280, 720, 4)
	if len(frames) == 0 {
		return ChromaKeyInspectResult{Active: false, HeaderMaxTol: 38}
	}
	var sumFree float64
	maxBlocked := 0
	ringName := "Topo/Rodapé"
	hasAlpha := false
	for _, fg := range frames {
		sumFree += fg.FreePct
		if fg.HeaderBlocked > maxBlocked {
			maxBlocked = fg.HeaderBlocked
		}
		if fg.HeaderRing == codec.CKRingLeftRight {
			ringName = "Laterais (auto)"
		}
		if fg.HasNativeAlpha {
			hasAlpha = true
		}
	}
	avgFree := math.Round((sumFree/float64(len(frames)))*10) / 10
	safe := avgFree >= 12.0 && maxBlocked <= 26
	warn := ""
	if avgFree < 12.0 {
		warn = "Quase toda a tela está coberta! Reduza a Escala ou Margem para liberar espaço aos dados."
	} else if maxBlocked > 32 {
		warn = fmt.Sprintf("Atenção: %d/38 células do anel de cabeçalho invadidas — afaste levemente o elemento das bordas!", maxBlocked)
	} else if maxBlocked > 20 {
		warn = fmt.Sprintf("Anel de cabeçalho (%s) com %d/38 células tocadas — ainda seguro, mas perto do limite.", ringName, maxBlocked)
	}
	return ChromaKeyInspectResult{
		Active:         true,
		FreePct:        avgFree,
		HeaderBlocked:  maxBlocked,
		HeaderMaxTol:   38,
		HeaderRing:     ringName,
		HasNativeAlpha: hasAlpha,
		Safe:           safe,
		Warning:        warn,
	}
}

var (
	hostImgCacheMu sync.Mutex
	hostImgCache   = map[string]*codec.YUVFrame{}
)

// loadPreviewHostImage decodes a local JPG/PNG image into a 1280x720 YUV420p frame (cover-cropped) with caching.
func loadPreviewHostImage(imgPath string, w, h int) *codec.YUVFrame {
	p := strings.Trim(strings.TrimSpace(imgPath), `"`)
	if p == "" {
		return nil
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() > 35*1024*1024 {
		return nil
	}
	key := fmt.Sprintf("%s|%d|%d", p, st.ModTime().UnixNano(), st.Size())
	hostImgCacheMu.Lock()
	if cached, ok := hostImgCache[key]; ok {
		hostImgCacheMu.Unlock()
		return cached
	}
	hostImgCacheMu.Unlock()

	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	// Cover crop to match w:h aspect
	srcAspect := float64(sw) / float64(sh)
	dstAspect := float64(w) / float64(h)
	cropW, cropH := float64(sw), float64(sh)
	if srcAspect > dstAspect {
		cropW = cropH * dstAspect
	} else {
		cropH = cropW / dstAspect
	}
	ox := float64(b.Min.X) + (float64(sw)-cropW)*0.5
	oy := float64(b.Min.Y) + (float64(sh)-cropH)*0.5

	out := codec.NewYUVFrame(w, h)
	Y, U, V := out.YPlane(), out.UPlane(), out.VPlane()
	uvW := w / 2
	clampB := func(v float64, lo, hi float64) byte {
		if v < lo {
			return byte(lo)
		}
		if v > hi {
			return byte(hi)
		}
		return byte(math.Round(v))
	}
	for y := 0; y < h; y++ {
		sy := int(oy + (float64(y)+0.5)*cropH/float64(h))
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		yOff := y * w
		evenY := (y & 1) == 0
		uvOff := (y >> 1) * uvW
		for x := 0; x < w; x++ {
			sx := int(ox + (float64(x)+0.5)*cropW/float64(w))
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			r16, g16, b16, _ := img.At(sx, sy).RGBA()
			rf, gf, bf := float64(r16>>8), float64(g16>>8), float64(b16>>8)
			Y[yOff+x] = clampB(16.0+(65.481*rf+128.553*gf+24.966*bf)/255.0, 16, 235)
			if evenY && (x&1) == 0 {
				U[uvOff+(x>>1)] = clampB(128.0+(-37.797*rf-74.203*gf+112.0*bf)/255.0, 16, 240)
				V[uvOff+(x>>1)] = clampB(128.0+(112.0*rf-93.786*gf-18.214*bf)/255.0, 16, 240)
			}
		}
	}

	hostImgCacheMu.Lock()
	if len(hostImgCache) > 8 {
		hostImgCache = map[string]*codec.YUVFrame{}
	}
	hostImgCache[key] = out
	hostImgCacheMu.Unlock()
	return out
}

func GeneratePreviewGIFCustom(profCode, themeCode, intensityCode string, hideHeader, forceHost, explicitHost, large bool) ([]byte, error) {
	return GeneratePreviewGIFStyled(profCode, themeCode, intensityCode, hideHeader, forceHost, explicitHost, large, "", codec.VisualStyle{})
}

func GeneratePreviewGIFStyled(profCode, themeCode, intensityCode string, hideHeader, forceHost, explicitHost, large bool, hostPath string, style codec.VisualStyle) ([]byte, error) {
	prof, err := codec.ProfileByCode(profCode)
	if err != nil {
		prof = codec.Profiles[codec.ProfileArtStego]
		profCode = prof.Code
	}
	maskIntensity := codec.ParseMaskIntensity(intensityCode)
	var useHost bool
	if explicitHost {
		useHost = forceHost
	} else {
		useHost = forceHost || prof.ArtMode == "video-fractal-chroma" || prof.ArtMode == "video-chroma-q4" || prof.ArtMode == "video-bw" || codec.IsStealthArtMode(prof.ArtMode)
	}
	canHide := codec.CanHideHeaderArtMode(prof.ArtMode, useHost)
	if hideHeader && !canHide {
		hideHeader = false
	}
	if themeCode == "" || themeCode == "auto" {
		themeCode = "fractal"
	}

	pw, ph := 320, 180
	if large {
		pw, ph = 640, 360
	}
	cacheKey := fmt.Sprintf("%s|%s|%d|%v|%v|%dx%d|%s|%.1f|%.2f|%.2f|%.2f|%.2f|%.2f|%.2f|%s|ck:%s|%s|%.1f|%.1f|%.2f|%.2f|%.2f|%.2f|%d|%d|%.4f|%v|t:%s|%s|%s|%.2f|%.2f|%.2f|%.2f",
		profCode, themeCode, maskIntensity, hideHeader, useHost, pw, ph, hostPath,
		style.HueDeg, style.VignetteStrength, style.FractalScale, style.FractalParamA, style.FractalParamB, style.FocusX, style.FocusY, style.MotionPrompt,
		style.ChromaKey.Source, style.ChromaKey.ColorHex, style.ChromaKey.Tolerance, style.ChromaKey.Softness, style.ChromaKey.Despill,
		style.ChromaKey.Scale, style.ChromaKey.OffsetX, style.ChromaKey.OffsetY, style.ChromaKey.AutoCrop,
		style.ChromaKey.EdgeMargin, style.ChromaKey.AlphaCutoff, style.ChromaKey.ShowMask,
		style.ChromaKey.Text, style.ChromaKey.TextColor, style.ChromaKey.TextOutline, style.ChromaKey.TextSize, style.ChromaKey.TextX, style.ChromaKey.TextY, style.ChromaKey.TextOpacity)
	previewCacheMu.Lock()
	if cached, ok := previewCache[cacheKey]; ok {
		previewCacheMu.Unlock()
		return cached, nil
	}
	previewCacheMu.Unlock()

	themeID, seed := codec.ResolveArtTheme(themeCode, "", 0x1928A1B2C3D4)
	const (
		w, h    = 1280, 720
		nFrames = 10
	)
	baseFlags := codec.BuildHeaderFlags(maskIntensity, hideHeader)
	if useHost && (prof.ArtMode == "subtractive-y2" || prof.ArtMode == "video-bw") {
		baseFlags |= codec.FlagHostManchester
	}
	if ((prof.ArtMode == "art-fullres" || prof.ArtMode == "art-fractal3d" || prof.ArtMode == "subtractive-y2") && style.HasCustomGeometry()) ||
		(prof.ArtMode == "video-fractal-chroma" && (style.HasCustomGeometry() || style.HasCustomHue())) {
		baseFlags |= codec.FlagHostManchester
	}
	capB := prof.PayloadCapacityLayoutWithFlags(w, h, true, baseFlags)
	if capB <= 0 {
		return nil, fmt.Errorf("capacidade inválida para preview")
	}
	rng := rand.New(rand.NewSource(1928))
	payload := make([]byte, capB)
	rng.Read(payload)

	var staticUserHost *codec.YUVFrame
	if useHost && hostPath != "" {
		staticUserHost = loadPreviewHostImage(hostPath, w, h)
	}
	var hostGray [][]byte
	var sw, sh int
	if useHost && staticUserHost == nil {
		hostGray, sw, sh = loadSteamboatHost()
	}

	pal := getPreviewPalette()
	dst := codec.NewYUVFrame(w, h)
	var hostBuf *codec.YUVFrame
	if useHost && staticUserHost == nil && len(hostGray) > 0 {
		hostBuf = codec.NewYUVFrame(w, h)
		// Subtle warm golden-sky tint on demo Steamboat host when showcasing Vignette Noir or Hue shift
		// so color-to-B&W degradê and Matiz rotation are immediately visible in preview!
		colorDemo := prof.ArtMode == "stealth-vignette" || prof.ArtMode == "stealth-vignette-turbo" ||
			prof.ArtMode == "stealth-halftone" || prof.ArtMode == "stealth-anaglyph" ||
			prof.ArtMode == "stealth-glass" || prof.ArtMode == "stealth-snow" || prof.ArtMode == "stealth-hatch-color" || style.HasCustomHue()
		if colorDemo {
			uvW, uvH := w/2, h/2
			uP, vP := hostBuf.UPlane(), hostBuf.VPlane()
			for cy := 0; cy < uvH; cy++ {
				fy := float64(cy) / float64(uvH)
				off := cy * uvW
				for cx := 0; cx < uvW; cx++ {
					fx := float64(cx) / float64(uvW)
					uP[off+cx] = byte(112 + int(32*math.Sin(fx*3.14+0.4)))
					vP[off+cx] = byte(148 - int(28*fy))
				}
			}
		} else {
			for i := range hostBuf.UPlane() {
				hostBuf.UPlane()[i] = 128
				hostBuf.VPlane()[i] = 128
			}
		}
	}

	outGIF := &gif.GIF{
		Image: make([]*image.Paletted, nFrames),
		Delay: make([]int, nFrames),
	}

	var ckFrames []*codec.ChromaKeyMaskFrame
	if style.ChromaKey.Enabled() {
		ckFrames = loadChromaKeyPreviewFrames(style.ChromaKey, w, h, nFrames)
	}
	ckSubMode := codec.ChromaKeySubModeForProfile(prof)

	for i := 0; i < nFrames; i++ {
		var curHost *codec.YUVFrame
		if staticUserHost != nil {
			curHost = staticUserHost
		} else if hostBuf != nil {
			upscaleGray4x(hostGray[i%len(hostGray)], sw, sh, hostBuf)
			curHost = hostBuf
		}
		payload[0] = byte(i * 37)
		payload[len(payload)/2] = byte(i * 73)
		hdr := codec.FrameHeader{
			ContainerID: seed,
			ArtTheme:    themeID,
			Flags:       baseFlags,
			FrameIndex:  uint32(i * 2),
			TotalFrames: uint32(nFrames * 2),
		}
		if len(ckFrames) > 0 {
			fg := ckFrames[i%len(ckFrames)]
			ckCap, _ := codec.ChromaKeyPayloadCapacity(fg, w, h, ckSubMode)
			pl := payload
			if ckCap > len(pl) {
				pl = make([]byte, ckCap)
				rng.Read(pl)
			} else if ckCap >= 0 {
				pl = pl[:ckCap]
			}
			// Only pass host background when user explicitly supplied a local host image (otherwise render crisp fractal/blueprint/popart!)
			var bgHost *codec.YUVFrame
			if staticUserHost != nil {
				bgHost = staticUserHost
			}
			if err := codec.EncodeChromaKeyFrame(dst, bgHost, fg, prof, hdr, pl, style); err != nil {
				return nil, err
			}
			if style.ChromaKey.ShowMask {
				codec.DrawChromaKeyMaskOverlay(dst, fg)
			}
			outGIF.Image[i] = downsampleYUVToPalettedSize(dst, pal, pw, ph, false)
			outGIF.Delay[i] = 10
			continue
		}
		if err := codec.EncodeFrameWithHostAndStyle(dst, curHost, prof, hdr, payload, style); err != nil {
			return nil, err
		}
		zoom2x := !large && codec.IsGeometricArtMode(prof.ArtMode) && !useHost
		outGIF.Image[i] = downsampleYUVToPalettedSize(dst, pal, pw, ph, zoom2x)
		outGIF.Delay[i] = 14
	}

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, outGIF); err != nil {
		return nil, err
	}
	raw := buf.Bytes()

	previewCacheMu.Lock()
	if len(previewCache) > 64 {
		previewCache = map[string][]byte{}
	}
	previewCache[cacheKey] = raw
	previewCacheMu.Unlock()

	return raw, nil
}

func (s *Server) handlePreviewGIF(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prof := q.Get("profile")
	theme := q.Get("theme")
	intensity := q.Get("intensity")
	hideHdr := q.Get("hide_header") == "1" || q.Get("hide_header") == "true"
	rawUseHost := q.Get("use_host")
	explicitHost := rawUseHost != ""
	useHost := rawUseHost == "1" || rawUseHost == "true"
	large := q.Get("size") == "large" || q.Get("size") == "hd"
	hostPath := q.Get("host_path")
	style := ParseVisualStyleQuery(q)

	data, err := GeneratePreviewGIFStyled(prof, theme, intensity, hideHdr, useHost, explicitHost, large, hostPath, style)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/gif")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handlePreviewAudio(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	style := q.Get("style")
	mood := q.Get("mood")
	prompt := q.Get("prompt")
	var insts []string
	if raw := strings.TrimSpace(q.Get("instruments")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				insts = append(insts, p)
			}
		}
	}
	var seed uint64 = 0x9E3779B97F4A7C15
	if sStr := strings.TrimSpace(q.Get("seed")); sStr != "" {
		if parsed, err := strconv.ParseUint(sStr, 10, 64); err == nil && parsed != 0 {
			seed = parsed
		}
	}
	wav := codec.SynthMusicWAV(16.0, codec.MusicOptions{
		Style:       style,
		Mood:        mood,
		Instruments: insts,
		Prompt:      prompt,
		Seed:        seed,
	})
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(wav)
}

func (s *Server) handleResolveChromaKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	tools := media.DetectTools()
	localPath, fromURL, err := ResolveChromaKeyMedia(tools, s.ytDlpOpts(), req.Source)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"local_path": localPath,
		"from_url":   fromURL,
		"name":       filepath.Base(localPath),
	})
}

func (s *Server) handleInspectChromaKey(w http.ResponseWriter, r *http.Request) {
	var cfg codec.ChromaKeyConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	writeJSON(w, InspectChromaKeyMask(cfg))
}
