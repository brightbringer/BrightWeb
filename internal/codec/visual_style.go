package codec

import (
	"math"
	"strings"
)

// ChromaKeyConfig configures an optional foreground overlay (green/blue/custom-color video or image,
// native transparent PNG/WebP logo, and/or crisp HD text/watermark). Free space around the foreground
// silhouette — excluding semi-transparent edges and a safety margin — dynamically carries RS-protected
// optical data frame by frame!
type ChromaKeyConfig struct {
	Source      string  `json:"source,omitempty"`       // Local video/image path or YouTube URL (resolved before encode)
	ColorHex    string  `json:"color_hex,omitempty"`    // "" or "auto" = auto-detect from corners; or "#00FF00"
	Tolerance   float64 `json:"tolerance,omitempty"`    // 0 = default (30); 8..90 chroma distance lower bound
	Softness    float64 `json:"softness,omitempty"`     // 0 = default (32); 4..80 smoothstep edge feather width
	Despill     float64 `json:"despill,omitempty"`      // 0 = default (0.95); <0 = off (0); 0.05..1.0 color spill removal
	Scale       float64 `json:"scale,omitempty"`        // 0 = default (1.0); 0.20..2.0 foreground scale multiplier
	OffsetX     float64 `json:"offset_x,omitempty"`     // -1.0..+1.0 horizontal offset (-1 left, 0 center, +1 right)
	OffsetY     float64 `json:"offset_y,omitempty"`     // -1.0..+1.0 vertical offset (-1 top, 0 center, +1 bottom)
	AutoCrop    int     `json:"auto_crop,omitempty"`    // 0 = auto (on for portrait 9:16), 1 = force on, -1 = off
	EdgeMargin  int     `json:"edge_margin,omitempty"`  // 0 = default (8px @ 720p, scales with res); 4..32 px safety moat around edges/semi-transparency
	AlphaCutoff float64 `json:"alpha_cutoff,omitempty"` // 0 = default (0.01 = 1%); 0.005..0.20 min opacity excluded from data & noise floor
	ShowMask    bool    `json:"show_mask,omitempty"`    // Preview-only: visualize data cells vs protected edge/foreground zone
	Text        string  `json:"text,omitempty"`         // Optional foreground text / watermark (supports multiline \n)
	TextColor   string  `json:"text_color,omitempty"`   // "#FFFFFF" default
	TextOutline string  `json:"text_outline,omitempty"` // "#000000" default, or "none"
	TextSize    float64 `json:"text_size,omitempty"`    // 0 = default (1.0); 0.35..3.5
	TextX       float64 `json:"text_x,omitempty"`       // -1.0..+1.0 horizontal center
	TextY       float64 `json:"text_y,omitempty"`       // -1.0..+1.0 vertical center
	TextOpacity float64 `json:"text_opacity,omitempty"` // 0 = default (1.0); 0.20..1.0
}

func (c ChromaKeyConfig) HasMedia() bool {
	return strings.TrimSpace(c.Source) != ""
}

func (c ChromaKeyConfig) HasText() bool {
	return strings.TrimSpace(c.Text) != ""
}

func (c ChromaKeyConfig) Enabled() bool {
	return c.HasMedia() || c.HasText()
}

func (c ChromaKeyConfig) EffectiveEdgeMargin(frameWidth int) int {
	base := c.EdgeMargin
	if base <= 0 {
		base = 8 // Safe default at 720p (absorbs VP9/H.264 4:2:0 chroma + deblocking bleed!)
	}
	if base < 4 {
		base = 4
	}
	if base > 36 {
		base = 36
	}
	if frameWidth <= 0 {
		return base
	}
	scaled := int(math.Round(float64(base) * float64(frameWidth) / 1280.0))
	if scaled < base {
		scaled = base
	}
	return scaled
}

func (c ChromaKeyConfig) EffectiveAlphaCutoff() float32 {
	a := c.AlphaCutoff
	if a <= 0 {
		return 0.01 // Strict 1%: any pixel >= 1% opacity is 100% excluded from data!
	}
	if a > 1.0 && a <= 100.0 {
		a = a / 100.0
	}
	if a < 0.005 {
		a = 0.005
	}
	if a > 0.25 {
		a = 0.25
	}
	return float32(a)
}

func (c ChromaKeyConfig) EffectiveTextSize() float64 {
	if c.TextSize <= 0 {
		return 1.0
	}
	if c.TextSize < 0.35 {
		return 0.35
	}
	if c.TextSize > 3.5 {
		return 3.5
	}
	return c.TextSize
}

func (c ChromaKeyConfig) EffectiveTextOpacity() float64 {
	if c.TextOpacity <= 0 {
		return 1.0
	}
	if c.TextOpacity > 1.0 && c.TextOpacity <= 100.0 {
		return math.Min(1.0, c.TextOpacity/100.0)
	}
	if c.TextOpacity < 0.20 {
		return 0.20
	}
	if c.TextOpacity > 1.0 {
		return 1.0
	}
	return c.TextOpacity
}

func (c ChromaKeyConfig) EffectiveTolerance() float64 {
	if c.Tolerance <= 0 {
		return 30.0
	}
	if c.Tolerance < 6 {
		return 6
	}
	if c.Tolerance > 95 {
		return 95
	}
	return c.Tolerance
}

func (c ChromaKeyConfig) EffectiveSoftness() float64 {
	if c.Softness <= 0 {
		return 32.0
	}
	if c.Softness < 4 {
		return 4
	}
	if c.Softness > 90 {
		return 90
	}
	return c.Softness
}

func (c ChromaKeyConfig) EffectiveDespill() float64 {
	if c.Despill < 0 {
		return 0.0
	}
	if c.Despill == 0 {
		return 0.95
	}
	if c.Despill > 1.0 {
		if c.Despill <= 100.0 {
			return c.Despill / 100.0
		}
		return 1.0
	}
	return c.Despill
}

func (c ChromaKeyConfig) EffectiveScale() float64 {
	if c.Scale <= 0 {
		return 1.0
	}
	if c.Scale < 0.20 {
		return 0.20
	}
	if c.Scale > 2.0 {
		return 2.0
	}
	return c.Scale
}

// VisualStyle holds optional user-configured visual/aesthetic parameters for masks,
// filters, and procedural generators. All zero values preserve exact legacy defaults.
type VisualStyle struct {
	HueDeg           float64         `json:"hue_deg,omitempty"`           // -180..+180 deg static hue rotation
	VignetteStrength float64         `json:"vignette_strength,omitempty"` // 0 = default (0.70); 0.05..1.0 = custom (5%..100%); <0 = 0%
	FractalScale     float64         `json:"fractal_scale,omitempty"`     // 0 = default (1.0x); 0.25..4.0x zoom/scale multiplier
	FractalParamA    float64         `json:"fractal_param_a,omitempty"`   // -1.5..+1.5 (Julia cRe delta / Mandelbrot Re / DeepDream freq)
	FractalParamB    float64         `json:"fractal_param_b,omitempty"`   // -1.5..+1.5 (Julia cIm delta / Mandelbrot Im / DeepDream swirl)
	FocusX           float64         `json:"focus_x,omitempty"`           // -1.0..+1.0 focal point X (-1 left, +1 right)
	FocusY           float64         `json:"focus_y,omitempty"`           // -1.0..+1.0 focal point Y (-1 top, +1 bottom)
	MotionPrompt     string          `json:"motion_prompt,omitempty"`     // Free-form PT/EN motion & hue prompt
	ChromaKey        ChromaKeyConfig `json:"chroma_key,omitempty"`        // Optional foreground video/image chroma-key overlay
}

// ResolvedMotion is the deterministic motion/color animation plan parsed from MotionPrompt.
type ResolvedMotion struct {
	SpeedMult           float64 // default 1.0
	Reverse             bool
	Frozen              bool
	HueSpeedDegPerFrame float64 // continuous hue rotation deg/frame
	HuePulseAmp         float64 // sinusoidal hue oscillation deg
	HuePulseFreq        float64 // rad/frame
	HueFixedShift       float64 // color keyword shift (e.g. "roxo", "ciano", "fogo")
	ZoomRate            float64 // exponential zoom per frame (+ zooms in, - zooms out)
	OrbitRadius         float64 // focus orbit radius [0..0.45]
	OrbitSpeed          float64 // rad/frame
	SwirlSpeed          float64 // extra rotation rad/frame
	BreatheAmp          float64 // rhythmic scale breathing amplitude
}

func (s VisualStyle) EffectiveVignetteStrength() float64 {
	if s.VignetteStrength < 0 {
		return 0.0
	}
	if s.VignetteStrength == 0 {
		return 0.70
	}
	if s.VignetteStrength > 1.0 {
		if s.VignetteStrength <= 100.0 {
			return s.VignetteStrength / 100.0
		}
		return 1.0
	}
	return s.VignetteStrength
}

func (s VisualStyle) EffectiveScale() float64 {
	if s.FractalScale <= 0 {
		return 1.0
	}
	if s.FractalScale < 0.2 {
		return 0.2
	}
	if s.FractalScale > 5.0 {
		return 5.0
	}
	return s.FractalScale
}

func (s VisualStyle) HasCustomGeometry() bool {
	if math.Abs(s.FractalParamA) > 1e-4 || math.Abs(s.FractalParamB) > 1e-4 ||
		math.Abs(s.FocusX) > 1e-4 || math.Abs(s.FocusY) > 1e-4 {
		return true
	}
	if s.FractalScale > 0 && math.Abs(s.FractalScale-1.0) > 1e-3 {
		return true
	}
	m := ParseMotionPrompt(s.MotionPrompt)
	return m.Frozen || m.Reverse || math.Abs(m.SpeedMult-1.0) > 1e-3 ||
		math.Abs(m.ZoomRate) > 1e-4 || m.OrbitRadius > 1e-4 ||
		math.Abs(m.SwirlSpeed) > 1e-4 || m.BreatheAmp > 1e-4
}

func (s VisualStyle) HasCustomHue() bool {
	if math.Abs(s.HueDeg) > 1e-3 {
		return true
	}
	m := ParseMotionPrompt(s.MotionPrompt)
	return math.Abs(m.HueSpeedDegPerFrame) > 1e-4 || math.Abs(m.HuePulseAmp) > 1e-4 || math.Abs(m.HueFixedShift) > 1e-3
}

func (s VisualStyle) HasAnyCustom() bool {
	return s.HasCustomHue() || s.HasCustomGeometry() || s.VignetteStrength != 0 || strings.TrimSpace(s.MotionPrompt) != ""
}

// EffectiveHueDeg computes the total hue rotation (degrees) for a given frame index.
func (s VisualStyle) EffectiveHueDeg(frameIdx int) float64 {
	m := ParseMotionPrompt(s.MotionPrompt)
	f := float64(frameIdx)
	if m.Reverse {
		f = -f
	}
	deg := s.HueDeg + m.HueFixedShift + f*m.HueSpeedDegPerFrame
	if m.HuePulseAmp != 0 {
		deg += m.HuePulseAmp * math.Sin(f*m.HuePulseFreq)
	}
	return deg
}

// EffectiveFocus returns the animated (focusX, focusY) and zoom multiplier for frameIdx.
func (s VisualStyle) EffectiveCamera(frameIdx int) (fx, fy, scale, rotRad, effFrame float64) {
	m := ParseMotionPrompt(s.MotionPrompt)
	f := float64(frameIdx)
	if m.Frozen {
		f = 0
	} else {
		f *= m.SpeedMult
		if m.Reverse {
			f = -f
		}
	}
	fx = s.FocusX
	fy = s.FocusY
	if m.OrbitRadius > 0 {
		fx += m.OrbitRadius * math.Cos(f*m.OrbitSpeed)
		fy += m.OrbitRadius * math.Sin(f*m.OrbitSpeed)
	}
	if fx < -1.2 {
		fx = -1.2
	} else if fx > 1.2 {
		fx = 1.2
	}
	if fy < -1.2 {
		fy = -1.2
	} else if fy > 1.2 {
		fy = 1.2
	}
	scale = s.EffectiveScale()
	if m.ZoomRate != 0 {
		// Smooth periodic/continuous zoom curve that never overflows to 0 or inf on long videos
		cyc := math.Mod(math.Abs(f), 360.0)
		if m.ZoomRate > 0 {
			scale *= math.Pow(1.0+m.ZoomRate, cyc)
		} else {
			scale *= math.Pow(1.0/(1.0-m.ZoomRate), cyc)
		}
	}
	if m.BreatheAmp > 0 {
		scale *= 1.0 + m.BreatheAmp*math.Sin(f*0.18)
	}
	if scale < 0.12 {
		scale = 0.12
	} else if scale > 24.0 {
		scale = 24.0
	}
	rotRad = f * m.SwirlSpeed
	return fx, fy, scale, rotRad, f
}

// ParseMotionPrompt interprets free-form Portuguese & English visual motion/hue prompts
// (e.g. "zoom infinito + arco-íris lento", "orbitar foco e pulsar cores", "espiral rápida roxa").
func ParseMotionPrompt(prompt string) ResolvedMotion {
	m := ResolvedMotion{SpeedMult: 1.0}
	p := strings.ToLower(strings.TrimSpace(prompt))
	if p == "" {
		return m
	}
	// Strip common Portuguese accents for resilient matching
	repl := strings.NewReplacer(
		"á", "a", "à", "a", "ã", "a", "â", "a",
		"é", "e", "ê", "e",
		"í", "i",
		"ó", "o", "ô", "o", "õ", "o",
		"ú", "u",
		"ç", "c",
	)
	p = repl.Replace(p)

	// Speed modifiers
	speedFactor := 1.0
	switch {
	case strings.Contains(p, "congelar") || strings.Contains(p, "parado") || strings.Contains(p, "estatico") || strings.Contains(p, "freeze") || strings.Contains(p, "static"):
		m.Frozen = true
		m.SpeedMult = 0.0
	case strings.Contains(p, "caos") || strings.Contains(p, "turbo") || strings.Contains(p, "frenet") || strings.Contains(p, "extremo") || strings.Contains(p, "hyper"):
		m.SpeedMult = 2.6
		speedFactor = 2.2
	case strings.Contains(p, "rapido") || strings.Contains(p, "veloz") || strings.Contains(p, "aceler") || strings.Contains(p, "fast") || strings.Contains(p, "intenso"):
		m.SpeedMult = 1.85
		speedFactor = 1.65
	case strings.Contains(p, "lento") || strings.Contains(p, "suave") || strings.Contains(p, "calmo") || strings.Contains(p, "zen") || strings.Contains(p, "slow") || strings.Contains(p, "devagar"):
		m.SpeedMult = 0.45
		speedFactor = 0.55
	}
	if strings.Contains(p, "reverso") || strings.Contains(p, "invert") || strings.Contains(p, "voltar") || strings.Contains(p, "reverse") {
		m.Reverse = true
	}

	// Hue animation commands
	if strings.Contains(p, "arco-iris") || strings.Contains(p, "arco iris") || strings.Contains(p, "rainbow") ||
		strings.Contains(p, "psicodel") || strings.Contains(p, "ciclo") || strings.Contains(p, "girar matiz") ||
		strings.Contains(p, "mudar cor") || strings.Contains(p, "alterar matiz") || strings.Contains(p, "hue") ||
		strings.Contains(p, "matiz") || strings.Contains(p, "cores") {
		if strings.Contains(p, "pulsar") || strings.Contains(p, "pulse") || strings.Contains(p, "onda") || strings.Contains(p, "oscil") {
			m.HuePulseAmp = 65.0
			m.HuePulseFreq = 0.28 * speedFactor
		} else {
			m.HueSpeedDegPerFrame = 8.0 * speedFactor
		}
	}
	if strings.Contains(p, "pulsar") || strings.Contains(p, "pulse") {
		if m.HuePulseAmp == 0 {
			m.HuePulseAmp = 48.0
			m.HuePulseFreq = 0.26 * speedFactor
		}
		m.BreatheAmp = 0.18
	}
	if strings.Contains(p, "respir") || strings.Contains(p, "breathe") {
		m.BreatheAmp = 0.22
	}

	// Color mood shifts
	switch {
	case strings.Contains(p, "roxo") || strings.Contains(p, "violeta") || strings.Contains(p, "purple") || strings.Contains(p, "magenta"):
		m.HueFixedShift = 75.0
	case strings.Contains(p, "ciano") || strings.Contains(p, "azul") || strings.Contains(p, "gelo") || strings.Contains(p, "frio") || strings.Contains(p, "cyan") || strings.Contains(p, "blue"):
		m.HueFixedShift = 145.0
	case strings.Contains(p, "verde") || strings.Contains(p, "matrix") || strings.Contains(p, "esmeralda") || strings.Contains(p, "green"):
		m.HueFixedShift = -115.0
	case strings.Contains(p, "fogo") || strings.Contains(p, "vermelho") || strings.Contains(p, "quente") || strings.Contains(p, "ouro") || strings.Contains(p, "dourado") || strings.Contains(p, "fire") || strings.Contains(p, "warm"):
		m.HueFixedShift = -35.0
	}

	// Spatial / fractal camera commands
	if strings.Contains(p, "zoom") || strings.Contains(p, "mergulh") || strings.Contains(p, "infinito") || strings.Contains(p, "aproxim") {
		rate := 0.022 * speedFactor
		if strings.Contains(p, "afastar") || strings.Contains(p, "zoom out") || strings.Contains(p, "abrir") {
			rate = -rate
		}
		m.ZoomRate = rate
	}
	if strings.Contains(p, "orbit") || strings.Contains(p, "flutu") || strings.Contains(p, "deriva") || strings.Contains(p, "balanc") || strings.Contains(p, "circular") || strings.Contains(p, "drift") {
		m.OrbitRadius = 0.28
		m.OrbitSpeed = 0.14 * speedFactor
	}
	if strings.Contains(p, "espiral") || strings.Contains(p, "rodar") || strings.Contains(p, "girar") || strings.Contains(p, "vortice") || strings.Contains(p, "spin") || strings.Contains(p, "swirl") {
		// Don't spin if user ONLY said "girar matiz" without spiral/spin
		if !strings.Contains(p, "girar matiz") || strings.Contains(p, "espiral") || strings.Contains(p, "rodar") || strings.Contains(p, "vortice") {
			m.SwirlSpeed = 0.09 * speedFactor
		}
	}
	return m
}

// ApplyYUVHueShift rotates the U/V chroma plane of f by deg degrees around (128,128).
// Leaves Y (luminance) 100% untouched!
func ApplyYUVHueShift(f *YUVFrame, deg float64) {
	if math.Abs(deg) < 0.25 {
		return
	}
	rad := deg * math.Pi / 180.0
	cosF := int32(math.Round(math.Cos(rad) * 1024.0))
	sinF := int32(math.Round(math.Sin(rad) * 1024.0))
	U, V := f.UPlane(), f.VPlane()
	for i := range U {
		du := int32(U[i]) - 128
		dv := int32(V[i]) - 128
		nu := 128 + ((du*cosF - dv*sinF + 512) >> 10)
		nv := 128 + ((du*sinF + dv*cosF + 512) >> 10)
		U[i] = clampYUV(nu, 16, 240)
		V[i] = clampYUV(nv, 16, 240)
	}
}

// ApplyYUVHueShiftPlanes rotates separate U and V slices by deg degrees around (128,128).
func ApplyYUVHueShiftPlanes(U, V []byte, deg float64, lo, hi int) {
	if math.Abs(deg) < 0.25 {
		return
	}
	rad := deg * math.Pi / 180.0
	cosF := int32(math.Round(math.Cos(rad) * 1024.0))
	sinF := int32(math.Round(math.Sin(rad) * 1024.0))
	lo32, hi32 := int32(lo), int32(hi)
	for i := range U {
		du := int32(U[i]) - 128
		dv := int32(V[i]) - 128
		nu := 128 + ((du*cosF - dv*sinF + 512) >> 10)
		nv := 128 + ((du*sinF + dv*cosF + 512) >> 10)
		U[i] = clampYUV(nu, lo32, hi32)
		V[i] = clampYUV(nv, lo32, hi32)
	}
}

// warpYUVCamera applies a fast nearest/bilinear pan+zoom+rotation transform to dst
// for procedural themes that don't natively take camera coordinates (Aurora, Waves, Lightning, etc.).
func warpYUVCamera(dst *YUVFrame, fx, fy, scale, rotRad float64, drawChroma bool) {
	if math.Abs(fx) < 1e-3 && math.Abs(fy) < 1e-3 && math.Abs(scale-1.0) < 1e-3 && math.Abs(rotRad) < 1e-3 {
		return
	}
	w, h := dst.Width, dst.Height
	orig := make([]byte, len(dst.Buf))
	copy(orig, dst.Buf)
	srcY := orig[:w*h]
	dstY := dst.YPlane()
	invScale := 1.0 / scale
	cosR, sinR := math.Cos(-rotRad), math.Sin(-rotRad)
	hw, hh := float64(w)*0.5, float64(h)*0.5
	cxOff, cyOff := fx*hw*0.65, fy*hh*0.65

	ddParallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			dy := (float64(y) - hh) * invScale
			row := dstY[y*w : (y+1)*w]
			for x := 0; x < w; x++ {
				dx := (float64(x) - hw) * invScale
				sx := int(math.Round(hw + cxOff + dx*cosR - dy*sinR))
				sy := int(math.Round(hh + cyOff + dx*sinR + dy*cosR))
				// Seamless mirror-wrap so edges never clip to black!
				if sx < 0 {
					sx = -sx
				}
				if sx >= w {
					sx = (2*w - 1 - sx) % w
					if sx < 0 {
						sx = 0
					}
				}
				if sy < 0 {
					sy = -sy
				}
				if sy >= h {
					sy = (2*h - 1 - sy) % h
					if sy < 0 {
						sy = 0
					}
				}
				row[x] = srcY[sy*w+sx]
			}
		}
	})

	if drawChroma {
		uvW, uvH := w/2, h/2
		yLen := w * h
		uvLen := uvW * uvH
		srcU := orig[yLen : yLen+uvLen]
		srcV := orig[yLen+uvLen:]
		dstU, dstV := dst.UPlane(), dst.VPlane()
		uhw, uhh := float64(uvW)*0.5, float64(uvH)*0.5
		ucx, ucy := fx*uhw*0.65, fy*uhh*0.65
		for y := 0; y < uvH; y++ {
			dy := (float64(y) - uhh) * invScale
			dOff := y * uvW
			for x := 0; x < uvW; x++ {
				dx := (float64(x) - uhw) * invScale
				sx := int(math.Round(uhw + ucx + dx*cosR - dy*sinR))
				sy := int(math.Round(uhh + ucy + dx*sinR + dy*cosR))
				if sx < 0 {
					sx = -sx
				}
				if sx >= uvW {
					sx = (2*uvW - 1 - sx) % uvW
					if sx < 0 {
						sx = 0
					}
				}
				if sy < 0 {
					sy = -sy
				}
				if sy >= uvH {
					sy = (2*uvH - 1 - sy) % uvH
					if sy < 0 {
						sy = 0
					}
				}
				idx := sy*uvW + sx
				dstU[dOff+x] = srcU[idx]
				dstV[dOff+x] = srcV[idx]
			}
		}
	}
}
