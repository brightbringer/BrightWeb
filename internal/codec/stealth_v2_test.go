package codec

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestStealthV2ProductionAndVisualStyle(t *testing.T) {
	const w, h = 1280, 720
	host := NewYUVFrame(w, h)
	RenderProceduralArt(host, 5, 0xCAFEBABE, ArtThemeDeepDreamL2, 32, 224, true)

	// 1. Test all 5 new high-density stealth masks (hidden header + normal header, with Hue/Vignette/MotionPrompt!)
	v2Profiles := []struct {
		code  string
		style VisualStyle
	}{
		{"stealth-vhs-turbo", VisualStyle{HueDeg: 65, MotionPrompt: "arco-iris lento"}},
		{"stealth-sepia", VisualStyle{HueDeg: 135, MotionPrompt: "pulsar cores"}},
		{"stealth-vignette", VisualStyle{HueDeg: -45, VignetteStrength: 0.35}},
		{"stealth-vignette", VisualStyle{HueDeg: 90, VignetteStrength: 1.00}},
		{"stealth-vignette-turbo", VisualStyle{HueDeg: -120, VignetteStrength: 0.85, MotionPrompt: "girar matiz suave"}},
		{"stealth-crt", VisualStyle{HueDeg: 110, MotionPrompt: "arco-iris rapido"}},
		{"stealth-dither", VisualStyle{HueDeg: 95, MotionPrompt: "arco-iris lento"}},
		{"stealth-cctv", VisualStyle{HueDeg: -60, MotionPrompt: "pulsar cores"}},
		{"stealth-halftone", VisualStyle{HueDeg: 45}},
		{"stealth-thermal", VisualStyle{HueDeg: 140, MotionPrompt: "girar matiz suave"}},
		{"stealth-anaglyph", VisualStyle{HueDeg: -85}},
		{"stealth-glass", VisualStyle{HueDeg: 55}},
		{"stealth-snow", VisualStyle{HueDeg: -30}},
		{"stealth-woodcut", VisualStyle{HueDeg: 85, MotionPrompt: "arco-iris lento"}},
		{"stealth-hatch-manga", VisualStyle{HueDeg: -75}},
		{"stealth-hatch-pen", VisualStyle{HueDeg: 40}},
		{"stealth-hatch-color", VisualStyle{HueDeg: -110}},
		{"stealth-blueprint", VisualStyle{HueDeg: 135, MotionPrompt: "pulsar cores"}},
		{"stealth-guilloche", VisualStyle{HueDeg: 60}},
	}

	dst := NewYUVFrame(w, h)
	for _, tc := range v2Profiles {
		prof, err := ProfileByCode(tc.code)
		if err != nil {
			t.Fatalf("ProfileByCode(%s): %v", tc.code, err)
		}
		for _, hideHdr := range []bool{true, false} {
			flags := BuildHeaderFlags(MaskIntensityDefault, hideHdr)
			capB := prof.PayloadCapacityLayoutWithFlags(w, h, true, flags)
			if capB < 1000 {
				t.Fatalf("%s (hide=%v): capacity unexpectedly low: %d", tc.code, hideHdr, capB)
			}
			pl := make([]byte, capB)
			_, _ = rand.Read(pl)
			hdr := FrameHeader{
				ContainerID: 0x1122334455667788,
				ArtTheme:    ArtThemeMandelbrot,
				Flags:       flags,
				FrameIndex:  3,
				TotalFrames: 12,
			}
			if err := EncodeFrameWithHostAndStyle(dst, host, prof, hdr, pl, tc.style); err != nil {
				t.Fatalf("encode %s (hide=%v): %v", tc.code, hideHdr, err)
			}
			res, err := DecodeFrame(dst)
			if err != nil {
				t.Fatalf("decode %s (hide=%v): %v", tc.code, hideHdr, err)
			}
			if res.Header.ProfileID != prof.ID {
				t.Fatalf("%s (hide=%v): profile mismatch got %d want %d", tc.code, hideHdr, res.Header.ProfileID, prof.ID)
			}
			if !bytes.Equal(res.Payload, pl) {
				t.Fatalf("%s (hide=%v): payload mismatch (corr=%d)", tc.code, hideHdr, res.CorrectedBytes)
			}
		}
	}

	// 2. Test subtractive art & fractal profiles WITH custom fractal geometry + focus + hue + motion prompt!
	customFractalStyle := VisualStyle{
		HueDeg:        80,
		FractalScale:  1.8,
		FractalParamA: 0.45,
		FractalParamB: -0.35,
		FocusX:        0.35,
		FocusY:        -0.25,
		MotionPrompt:  "zoom infinito + orbitar foco + arco-iris lento",
	}
	artProfs := []string{"art-fullres", "art-fractal3d", "art-stego", "video-fractal", "art-crystal", "art-chroma"}
	for _, code := range artProfs {
		prof, err := ProfileByCode(code)
		if err != nil {
			t.Fatalf("ProfileByCode(%s): %v", code, err)
		}
		flags := BuildHeaderFlags(MaskIntensityDefault, false)
		if (prof.ArtMode == "art-fullres" || prof.ArtMode == "art-fractal3d" || prof.ArtMode == "subtractive-y2" || prof.ArtMode == "video-fractal-chroma") {
			flags |= FlagHostManchester
		}
		capB := prof.PayloadCapacityLayoutWithFlags(w, h, true, flags)
		pl := make([]byte, capB)
		_, _ = rand.Read(pl)
		hdr := FrameHeader{
			ContainerID: 0xABCDEF0123456789,
			ArtTheme:    ArtThemeJuliaTuring,
			Flags:       flags,
			FrameIndex:  4,
			TotalFrames: 10,
		}
		var hPtr *YUVFrame
		if code == "video-fractal" {
			hPtr = host
		}
		if err := EncodeFrameWithHostAndStyle(dst, hPtr, prof, hdr, pl, customFractalStyle); err != nil {
			t.Fatalf("encode styled %s: %v", code, err)
		}
		res, err := DecodeFrame(dst)
		if err != nil {
			t.Fatalf("decode styled %s: %v", code, err)
		}
		if !bytes.Equal(res.Payload, pl) {
			t.Fatalf("payload mismatch styled %s", code)
		}
	}
}
