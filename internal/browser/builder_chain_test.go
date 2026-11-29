package browser

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ytcloud/internal/media"
	"ytcloud/internal/packer"
	"ytcloud/internal/sysutil"
)

// TestBuilderZeroTracePlaylistAndPlausibleDeniability verifies:
//  1. Built-in Web Builder exports compact HTML + btweb-project.json with Zero-Trace SiteMeta.
//  2. Publishing Open Web (YTWB001) & Password-Protected BrightVault-compatible (YTPUB001) packages
//     embeds SiteMeta in Frame 0.
//  3. Zero-Trace PeekOpticalItemMeta reads real button titles from Frame 0 pixels ONLY, returns
//     identical "locked_or_ineligible" for locked videos without password AND plain non-site videos
//     (Plausible Deniability!), and unlocks the real title/files when the right password is given.
//  4. Non-HTML download packages render clean download buttons in renderDirectoryIndexHTML.
func TestBuilderZeroTracePlaylistAndPlausibleDeniability(t *testing.T) {
	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		t.Skip("FFmpeg indisponível")
	}

	tmpDir := t.TempDir()
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Export a Web Builder project with a Zero-Trace Playlist Chain block
	proj := BuilderProject{
		Title:    "Portal Secreto Óptico",
		Subtitle: "Hub Zero-Trace com títulos no Frame 0",
		Icon:     "☀️",
		Category: "Portal",
		Version:  "2.1",
		Theme:    "dark-neon",
		Accent:   "#38bdf8",
		Blocks: []BuilderBlock{
			{ID: "b1", Type: "hero", Title: "Portal Secreto Óptico", Subtitle: "Zero rastros no YouTube"},
			{ID: "b2", Type: "button", Label: "Abrir Cofre Direto", URL: "btweb://dQw4w9WgXcQ", Password: "chave-botao-123"},
			{ID: "b3", Type: "cards", Items: []BuilderCardItem{{Icon: "🔐", Title: "Multi-camada", URL: "btweb://abc12345678", Password: "camada1||camada2"}}},
			{ID: "b4", Type: "playlist", Title: "Itens em Cadeia", URL: "https://youtube.com/playlist?list=PLTEST", Password: "senha-super-secreta", Style: "cards", ShowSearch: true, ShowTabs: true, ShowUnlock: true},
		},
	}
	siteDir := filepath.Join(tmpDir, "exported_site")
	if _, err := ExportBuilderProject(proj, siteDir); err != nil {
		t.Fatalf("ExportBuilderProject failed: %v", err)
	}
	htmlBytes, err := os.ReadFile(filepath.Join(siteDir, "index.html"))
	htmlStr := string(htmlBytes)
	if err != nil || !strings.Contains(htmlStr, "data-bt-playlist") {
		t.Fatalf("exported HTML missing playlist chain widget")
	}
	for _, want := range []string{`data-bt-pw="chave-botao-123"`, `data-bt-pw="camada1||camada2"`, `data-bt-pw="senha-super-secreta"`} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("exported HTML missing direct-unlock password attr %s", want)
		}
	}

	// 2. Publish the exported site as an Open Optical Web video (YTWB001) with disguised filename!
	openVid := filepath.Join(tmpDir, "chuva_relaxante_01.mp4")
	_, err = srv.PublishSiteToVideo(PublishOptions{
		FolderPath: siteDir,
		OutputPath: openVid,
		Resolution: "720p",
		Profile:    "y4-gray",
		VideoCodec: "h264",
		FPS:        15,
	}, nil)
	if err != nil {
		t.Fatalf("PublishSiteToVideo (open) failed: %v", err)
	}

	// 3. Publish a password-protected BrightVault-style Download Package (no index.html, YTPUB001!)
	dlDir := filepath.Join(tmpDir, "dl_pkg")
	_ = os.MkdirAll(dlDir, 0o755)
	_ = os.WriteFile(filepath.Join(dlDir, "manual_secreto.txt"), []byte("Conteudo do pacote publico protegido por senha!"), 0o644)
	lockedVid := filepath.Join(tmpDir, "paisagem_4k_02.mp4")
	_, err = srv.PublishSiteToVideo(PublishOptions{
		FolderPath: dlDir,
		OutputPath: lockedVid,
		Resolution: "720p",
		Profile:    "y4-gray",
		VideoCodec: "h264",
		FPS:        15,
		Passwords:  []string{"senha-super-secreta"},
		SiteMeta: &packer.SiteMetadata{
			Title:    "Pacote de Manuais PDF",
			Subtitle: "Download público protegido",
			Icon:     "📦",
			Category: "Downloads",
			Version:  "1.0",
		},
	}, nil)
	if err != nil {
		t.Fatalf("PublishSiteToVideo (locked download) failed: %v", err)
	}

	// 4. Create a plain decoy MP4 video with NO optical data at all
	decoyVid := filepath.Join(tmpDir, "video_comum_03.mp4")
	cmd := exec.Command(tools.FFmpegPath, "-y", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=640x360:d=0.5", "-c:v", "libx264", "-pix_fmt", "yuv420p", decoyVid)
	sysutil.ApplySubprocessAttrs(cmd, true)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("decoy mp4 failed: %v %s", err, string(out))
	}

	// 5. Verify Zero-Trace Frame-0 Peek on all 3 videos!
	openMeta := srv.PeekOpticalItemMeta(openVid, nil, true)
	if openMeta.Status != "open" || openMeta.Title != "Portal Secreto Óptico" || openMeta.Category != "Portal" || openMeta.Version != "2.1" {
		t.Fatalf("unexpected open Frame-0 peek: %+v", openMeta)
	}

	// Plausible Deniability: locked video without password MUST look identical to plain decoy video!
	lockedNoPW := srv.PeekOpticalItemMeta(lockedVid, nil, true)
	decoyMeta := srv.PeekOpticalItemMeta(decoyVid, nil, true)
	if lockedNoPW.Status != "locked_or_ineligible" || decoyMeta.Status != "locked_or_ineligible" {
		t.Fatalf("plausible deniability violated: locked=%+v decoy=%+v", lockedNoPW, decoyMeta)
	}
	if lockedNoPW.Title != "" || decoyMeta.Title != "" {
		t.Fatalf("title leaked on locked/decoy video!")
	}

	// Unlock locked video with correct password -> reveals Frame-0 SiteMeta!
	unlockedMeta := srv.PeekOpticalItemMeta(lockedVid, []string{"senha-super-secreta"}, true)
	if unlockedMeta.Status != "unlocked" || unlockedMeta.Title != "Pacote de Manuais PDF" || unlockedMeta.Category != "Downloads" || unlockedMeta.HasIndex {
		t.Fatalf("unexpected unlocked Frame-0 peek: %+v", unlockedMeta)
	}

	// 6. Verify MountMultiVideoSite on locked download package + Directory Index download link!
	site, layers, err := srv.MountMultiVideoSite([]string{lockedVid}, lockedVid, "", lockedVid, nil, nil)
	if err != nil || site != nil || layers != 1 {
		t.Fatalf("expected password prompt on locked download package, got site=%v layers=%d err=%v", site, layers, err)
	}
	// Verify plain decoy returns an error classified as Plausible Deniability!
	_, _, decErr := srv.MountMultiVideoSite([]string{decoyVid}, decoyVid, "", decoyVid, nil, nil)
	if !isPlausibleDeniabilityError(decErr) {
		t.Fatalf("expected decoy error to trigger neutral plausible deniability prompt, got: %v", decErr)
	}
	// Mount locked download package with right password -> opens Directory Index with Download button!
	mountedDL, _, err := srv.MountMultiVideoSite([]string{lockedVid}, lockedVid, "", lockedVid, []string{"senha-super-secreta"}, nil)
	if err != nil || mountedDL == nil {
		t.Fatalf("failed mounting unlocked download package: %v", err)
	}
	if mountedDL.Title != "Pacote de Manuais PDF" || mountedDL.EntryPath != "" {
		t.Fatalf("unexpected mounted download package metadata: title=%q entry=%q", mountedDL.Title, mountedDL.EntryPath)
	}
	idxHTML := string(renderDirectoryIndexHTML(mountedDL))
	if !strings.Contains(idxHTML, `download="manual_secreto.txt"`) {
		t.Fatalf("directory index missing direct download button for manual_secreto.txt")
	}
	t.Logf("PASS Zero-Trace Builder + Frame-0 Peek + Plausible Deniability + Download Hub!")
}
