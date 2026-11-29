package codec

import (
	"bytes"
	"crypto/rand"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"ytcloud/internal/media"
)

// TestChromaKeyProductionStream verifies the full end-to-end production Chroma Key pipeline:
// EncodeStreamToVideo (variable per-frame silhouette capacity!) -> FFmpeg H.264/VP9 ->
// DecodeVideoStream & DecodeVideoProgressive (100% blind, zero knowledge of green-screen source!).
func TestChromaKeyProductionStream(t *testing.T) {
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	tmpDir := t.TempDir()
	// Generate a crisp synthetic green-screen PNG (a solid colorful character centered on #00FF00)
	gsPNG := filepath.Join(tmpDir, "subject_green.png")
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			dx, dy := float64(x-320), float64(y-190)
			if dx*dx/(90*90)+dy*dy/(110*110) <= 1.0 {
				// Warm white/tan furry character body
				img.Set(x, y, color.RGBA{R: 225, G: 205, B: 185, A: 255})
			} else {
				// Pure chroma-key green screen
				img.Set(x, y, color.RGBA{R: 0, G: 255, B: 0, A: 255})
			}
		}
	}
	f, err := os.Create(gsPNG)
	if err != nil {
		t.Fatal(err)
	}
	_ = png.Encode(f, img)
	_ = f.Close()

	// Also test real dancing-kitten green-screen Short if present on dev machine!
	realShort := `C:\Users\mathe\.gemini\antigravity\brain\4587ad20-5bae-4c03-a984-8dc228b6d652\scratch\greenscreen_short.mp4`
	sources := []struct {
		label string
		path  string
	}{
		{"synthetic-png", gsPNG},
	}
	if _, err := os.Stat(realShort); err == nil {
		sources = append(sources, struct {
			label string
			path  string
		}{"real-kittens-mp4", realShort})
	}

	cases := []struct {
		resCode string
		prof    string
		vCodec  string
		paySize int
	}{
		{"720p", "y8-gray", "h264", 18 * 1024},
		{"720p", "art-fullres", "vp9", 10 * 1024},
		{"720p", "stealth-halftone", "h264", 10 * 1024},
		{"1080p", "stealth-blueprint", "h264", 16 * 1024},
	}

	for _, src := range sources {
		for _, tc := range cases {
			name := src.label + "_" + tc.resCode + "_" + tc.prof + "_" + tc.vCodec
			t.Run(name, func(t *testing.T) {
				manifest := []byte(`{"v":2,"chroma_key_test":"` + name + `"}`)
				payload := make([]byte, tc.paySize)
				_, _ = rand.Read(payload)
				ext := ".mp4"
				if tc.vCodec == "vp9" {
					ext = ".webm"
				}
				outVid := filepath.Join(tmpDir, name+ext)

				stats, err := EncodeStreamToVideo(VideoEncodeOptions{
					FFmpegPath:     tools.FFmpegPath,
					FFprobePath:    tools.FFprobePath,
					OutputPath:     outVid,
					ResolutionCode: tc.resCode,
					ProfileCode:    tc.prof,
					VideoCodec:     tc.vCodec,
					FPS:            15,
					ContainerID:    0xC0FFEE123456,
					ArtTheme:       ArtThemeDeepDreamL2,
					ChromaKeyPath:  src.path,
					AudioMode:      "none",
					VisualStyle: VisualStyle{
						HueDeg: 25,
						ChromaKey: ChromaKeyConfig{
							Source:   src.path,
							ColorHex: "auto",
							Scale:    1.0,
						},
					},
				}, manifest, payload)
				if err != nil {
					t.Fatalf("EncodeStreamToVideo failed: %v", err)
				}

				// 1. Blind DecodeVideoStream (BrightVault path)
				dec, err := DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, outVid, false, nil)
				if err != nil {
					t.Fatalf("DecodeVideoStream failed: %v", err)
				}
				if !bytes.Equal(dec.EncryptedManifest, manifest) {
					t.Fatalf("manifest mismatch: got %d B, want %d B", len(dec.EncryptedManifest), len(manifest))
				}
				if !bytes.Equal(dec.EncryptedPayload, payload) {
					t.Fatalf("payload mismatch: got %d B, want %d B", len(dec.EncryptedPayload), len(payload))
				}

				// 2. Blind DecodeVideoStreamProgressive (BrightWeb streaming path!)
				prog, err := DecodeVideoStreamProgressive(tools.FFmpegPath, tools.FFprobePath, outVid, 0, 0, ProgressiveHooks{})
				if err != nil {
					t.Fatalf("DecodeVideoProgressive failed: %v", err)
				}
				if !bytes.Equal(prog.EncryptedManifest, manifest) || !bytes.Equal(prog.EncryptedPayload, payload) {
					t.Fatalf("DecodeVideoProgressive mismatch")
				}

				t.Logf("PASS %s | %d frames (avg %d B/fr) | size=%.1f KB | corr=%d B",
					name, stats.TotalFrames, stats.PayloadPerFrame, float64(stats.VideoSizeBytes)/1024, dec.TotalCorrectedBytes)
			})
		}
	}

	// Extra tests: Transparent PNG Logo (with semi-transparent soft shadow & green pixels!),
	// Text-Only HD Watermark near bottom edge (verifies Adaptive Left/Right Header Ring!),
	// and Combined Logo + Text + Blindada EdgeMargin (24px)!
	t.Run("transparent-png-logo-with-soft-shadow", func(t *testing.T) {
		logoPNG := filepath.Join(tmpDir, "logo_alpha_shadow.png")
		img := image.NewNRGBA(image.Rect(0, 0, 400, 400))
		for y := 0; y < 400; y++ {
			for x := 0; x < 400; x++ {
				d := float64((x-200)*(x-200) + (y-200)*(y-200))
				r := 0.0
				if d > 0 {
					r = float64(d)
				}
				switch {
				case r <= 90*90:
					// Solid PURE GREEN logo core — proves native RGBA alpha preserves green without keying it out!
					img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 235, B: 80, A: 255})
				case r <= 145*145:
					// Semi-transparent soft glow/shadow (alpha 5%..65%) — must be 100% excluded from data cells!
					frac := 1.0 - (r-90*90)/(145*145-90*90)
					img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 40, B: 20, A: uint8(14 + frac*150)})
				default:
					img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
				}
			}
		}
		lf, err := os.Create(logoPNG)
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(lf, img)
		_ = lf.Close()

		cfg := ChromaKeyConfig{
			Source:      logoPNG,
			Scale:       0.65,
			EdgeMargin:  16,   // Segura (16px)
			AlphaCutoff: 0.01, // Strict 1% cutoff
			Text:        "BRIGHTVAULT HD\nbtweb://demo.btw",
			TextColor:   "#FFFFFF",
			TextOutline: "#000000",
			TextSize:    1.1,
			TextY:       0.72,
			TextOpacity: 0.85,
		}
		frames, err := ExtractChromaKeyPreviewFrames(tools.FFmpegPath, tools.FFprobePath, logoPNG, 1280, 720, 1, 15, cfg)
		if err != nil || len(frames) == 0 {
			t.Fatalf("ExtractChromaKeyPreviewFrames failed: %v", err)
		}
		if !frames[0].HasNativeAlpha {
			t.Fatalf("expected HasNativeAlpha=true for transparent PNG logo")
		}

		manifest := []byte(`{"v":2,"test":"png-alpha-logo+text"}`)
		payload := make([]byte, 12*1024)
		_, _ = rand.Read(payload)
		outVid := filepath.Join(tmpDir, "logo_alpha_text.webm")
		stats, err := EncodeStreamToVideo(VideoEncodeOptions{
			FFmpegPath:     tools.FFmpegPath,
			FFprobePath:    tools.FFprobePath,
			OutputPath:     outVid,
			ResolutionCode: "720p",
			ProfileCode:    "art-fullres",
			VideoCodec:     "vp9",
			FPS:            15,
			ContainerID:    0x778899AABB,
			ArtTheme:       ArtThemeDeepDreamL2,
			ChromaKeyPath:  logoPNG,
			AudioMode:      "none",
			VisualStyle:    VisualStyle{ChromaKey: cfg},
		}, manifest, payload)
		if err != nil {
			t.Fatalf("EncodeStreamToVideo failed: %v", err)
		}
		dec, err := DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, outVid, false, nil)
		if err != nil {
			t.Fatalf("DecodeVideoStream failed: %v", err)
		}
		if !bytes.Equal(dec.EncryptedManifest, manifest) || !bytes.Equal(dec.EncryptedPayload, payload) {
			t.Fatalf("logo+text roundtrip mismatch")
		}
		t.Logf("PASS transparent-png-logo+text | free=%.1f%% | ring=%d blocked=%d | %d frames | corr=%d B",
			frames[0].FreePct, frames[0].HeaderRing, frames[0].HeaderBlocked, stats.TotalFrames, dec.TotalCorrectedBytes)
	})

	t.Run("text-only-bottom-banner-adaptive-ring", func(t *testing.T) {
		// Wide banner placed directly on the bottom edge forces Adaptive Left/Right Header Ring!
		cfg := ChromaKeyConfig{
			Text:        "BANNER LARGO NO RODAPE - PROTECAO ADAPTATIVA",
			TextColor:   "#FFEA00",
			TextOutline: "#000000",
			TextSize:    1.35,
			TextY:       1.0,
			EdgeMargin:  24, // Blindada (24px!)
			AlphaCutoff: 0.01,
		}
		frames, err := ExtractChromaKeyPreviewFrames(tools.FFmpegPath, tools.FFprobePath, "", 1280, 720, 1, 15, cfg)
		if err != nil || len(frames) == 0 {
			t.Fatalf("text-only preview failed: %v", err)
		}
		if frames[0].HeaderRing != CKRingLeftRight {
			t.Fatalf("expected adaptive CKRingLeftRight for wide bottom banner, got ring=%d (blocked=%d)", frames[0].HeaderRing, frames[0].HeaderBlocked)
		}

		manifest := []byte(`{"v":2,"test":"text-only-adaptive-ring"}`)
		payload := make([]byte, 14*1024)
		_, _ = rand.Read(payload)
		outVid := filepath.Join(tmpDir, "text_only_banner.mp4")
		_, err = EncodeStreamToVideo(VideoEncodeOptions{
			FFmpegPath:     tools.FFmpegPath,
			FFprobePath:    tools.FFprobePath,
			OutputPath:     outVid,
			ResolutionCode: "720p",
			ProfileCode:    "y8-gray",
			VideoCodec:     "h264",
			FPS:            15,
			ContainerID:    0xAABBCCDDEE,
			AudioMode:      "none",
			VisualStyle:    VisualStyle{ChromaKey: cfg},
		}, manifest, payload)
		if err != nil {
			t.Fatalf("EncodeStreamToVideo text-only failed: %v", err)
		}
		dec, err := DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, outVid, false, nil)
		if err != nil {
			t.Fatalf("DecodeVideoStream text-only failed: %v", err)
		}
		if !bytes.Equal(dec.EncryptedManifest, manifest) || !bytes.Equal(dec.EncryptedPayload, payload) {
			t.Fatalf("text-only roundtrip mismatch")
		}
		prog, err := DecodeVideoStreamProgressive(tools.FFmpegPath, tools.FFprobePath, outVid, 0, 0, ProgressiveHooks{})
		if err != nil || !bytes.Equal(prog.EncryptedManifest, manifest) || !bytes.Equal(prog.EncryptedPayload, payload) {
			t.Fatalf("text-only progressive decode failed: %v", err)
		}
		t.Logf("PASS text-only bottom banner | adaptive ring=Left/Right (blocked=%d/38) | free=%.1f%% | corr=%d B",
			frames[0].HeaderBlocked, frames[0].FreePct, dec.TotalCorrectedBytes)
	})
}
