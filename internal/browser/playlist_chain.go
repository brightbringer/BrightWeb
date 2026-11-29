package browser

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ytcloud/internal/codec"
	"ytcloud/internal/crypto"
	"ytcloud/internal/media"
	"ytcloud/internal/packer"
	"ytcloud/internal/sysutil"
	"ytcloud/internal/youtube"
)

// ============================================================================
// ZERO-TRACE PLAYLIST CHAIN ENGINE (Frame-0 Optical Peek + Persistent Cache)
// Discovers ONLY video IDs from YouTube playlists/channels (strictly discarding
// public YouTube titles/descriptions!) and reads each item's real button title,
// icon, subtitle, category & version strictly from the optical Frame 0 pixels!
// Password-protected items & non-site videos return the exact same neutral
// status ("locked_or_ineligible") for plausible deniability.
// ============================================================================

type PlaylistEntryItem struct {
	Index   int    `json:"index"`
	ID      string `json:"id"`
	Address string `json:"address"` // e.g. "btweb://<videoID>" or local path
}

type PlaylistEntriesResponse struct {
	Count int                 `json:"count"`
	Items []PlaylistEntryItem `json:"items"`
}

type PeekItemResponse struct {
	Status     string `json:"status"` // "open", "unlocked", "locked_or_ineligible"
	Address    string `json:"address"`
	ID         string `json:"id,omitempty"`
	Title      string `json:"title,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	Icon       string `json:"icon,omitempty"`
	Category   string `json:"category,omitempty"`
	Version    string `json:"version,omitempty"`
	FileCount  int    `json:"file_count,omitempty"`
	TotalBytes int64  `json:"total_bytes,omitempty"`
	HasIndex   bool   `json:"has_index,omitempty"`
	Cached     bool   `json:"cached,omitempty"`
}

type playlistCacheEntry struct {
	FetchedAt time.Time
	Resp      PlaylistEntriesResponse
}

var (
	plListCacheMu sync.Mutex
	plListCache   = map[string]playlistCacheEntry{}

	metaCacheMu     sync.Mutex
	metaCacheLoaded bool
	metaCacheMap    = map[string]PeekItemResponse{}

	peekSem = make(chan struct{}, 4) // bound concurrent Frame-0 peeks to 4 workers
)

func metaCachePath() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir, _ = os.UserConfigDir()
	}
	return filepath.Join(dir, "YTCloud", "btweb-meta-cache.json")
}

func loadMetaCacheLocked() {
	if metaCacheLoaded {
		return
	}
	metaCacheLoaded = true
	raw, err := os.ReadFile(metaCachePath())
	if err != nil {
		return
	}
	_ = json.Unmarshal(raw, &metaCacheMap)
}

func saveMetaCacheLocked() {
	p := metaCachePath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if len(metaCacheMap) > 2000 {
		// Keep bounded
		metaCacheMap = map[string]PeekItemResponse{}
	}
	if b, err := json.MarshalIndent(metaCacheMap, "", "  "); err == nil {
		_ = os.WriteFile(p, b, 0o600)
	}
}

func getCachedOpenMeta(key string) (PeekItemResponse, bool) {
	metaCacheMu.Lock()
	defer metaCacheMu.Unlock()
	loadMetaCacheLocked()
	v, ok := metaCacheMap[key]
	if ok {
		v.Cached = true
	}
	return v, ok
}

func putCachedOpenMeta(key string, resp PeekItemResponse) {
	if resp.Status != "open" {
		return // Never persist decrypted password-protected metadata to disk!
	}
	metaCacheMu.Lock()
	defer metaCacheMu.Unlock()
	loadMetaCacheLocked()
	resp.Cached = false
	metaCacheMap[key] = resp
	saveMetaCacheLocked()
}

// handlePlaylistEntries resolves a YouTube playlist/channel URL (or manual newline/pipe list of
// local videos / btweb:// links) into video IDs ONLY — strictly ignoring YouTube public titles!
func (s *Server) handlePlaylistEntries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "método não permitido")
		return
	}
	var req struct {
		URL         string `json:"url"`
		ForceReload bool   `json:"force_reload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		writeError(w, 400, "informe a URL da playlist/canal ou lista de vídeos")
		return
	}

	// Support manual multi-line or pipe-separated list (works offline with local .mp4s too!)
	if strings.Contains(rawURL, "\n") || strings.Contains(rawURL, "|") || !isRemoteURL(rawURL) {
		sep := strings.ReplaceAll(rawURL, "\r\n", "\n")
		sep = strings.ReplaceAll(sep, "|", "\n")
		lines := strings.Split(sep, "\n")
		items := make([]PlaylistEntryItem, 0, len(lines))
		for _, ln := range lines {
			ln = strings.Trim(strings.TrimSpace(ln), `"`)
			if ln == "" {
				continue
			}
			addr := ln
			id := filepath.Base(ln)
			if vid := extractYouTubeIDLoose(ln); vid != "" {
				id = vid
				addr = "btweb://" + vid
			} else if strings.HasPrefix(strings.ToLower(ln), "btweb://") {
				id = strings.TrimPrefix(ln, "btweb://")
				addr = ln
			}
			items = append(items, PlaylistEntryItem{
				Index:   len(items) + 1,
				ID:      id,
				Address: addr,
			})
		}
		writeJSON(w, PlaylistEntriesResponse{Count: len(items), Items: items})
		return
	}

	// Remote playlist / channel URL -> check 2-minute RAM cache
	if !req.ForceReload {
		plListCacheMu.Lock()
		if ce, ok := plListCache[rawURL]; ok && time.Since(ce.FetchedAt) < 2*time.Minute {
			plListCacheMu.Unlock()
			writeJSON(w, ce.Resp)
			return
		}
		plListCacheMu.Unlock()
	}

	tools := media.DetectTools()
	if !tools.HasYtDlp {
		writeError(w, 400, "yt-dlp não encontrado para ler playlists")
		return
	}

	runFlat := func(extra []string) ([]byte, error) {
		args := []string{"--flat-playlist", "--dump-single-json", "--no-warnings", "--skip-download"}
		if tools.JSRuntime != "" {
			args = append(args, "--js-runtimes", tools.JSRuntime)
		}
		args = append(args, extra...)
		args = append(args, rawURL)
		cmd := exec.Command(tools.YtDlpPath, args...)
		sysutil.ApplySubprocessAttrs(cmd, true)
		return cmd.Output()
	}

	out, err := runFlat(nil)
	if err != nil {
		out, err = runFlat([]string{"--extractor-args", "youtube:player_client=android,web"})
	}
	if err != nil {
		writeError(w, 400, "não foi possível listar os itens desta playlist")
		return
	}

	var parsed struct {
		ID      string `json:"id"`
		Entries []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		writeError(w, 400, "resposta de playlist inválida")
		return
	}

	items := make([]PlaylistEntryItem, 0, len(parsed.Entries))
	seenID := map[string]bool{}
	for _, ent := range parsed.Entries {
		vid := strings.TrimSpace(ent.ID)
		if vid == "" {
			vid = extractYouTubeIDLoose(ent.URL)
		}
		if vid == "" || seenID[vid] {
			continue
		}
		seenID[vid] = true
		items = append(items, PlaylistEntryItem{
			Index:   len(items) + 1,
			ID:      vid,
			Address: "btweb://" + vid,
		})
	}
	// Single video fallback
	if len(items) == 0 && parsed.ID != "" {
		items = append(items, PlaylistEntryItem{
			Index:   1,
			ID:      parsed.ID,
			Address: "btweb://" + parsed.ID,
		})
	}

	resp := PlaylistEntriesResponse{Count: len(items), Items: items}
	plListCacheMu.Lock()
	plListCache[rawURL] = playlistCacheEntry{FetchedAt: time.Now(), Resp: resp}
	plListCacheMu.Unlock()
	writeJSON(w, resp)
}

func extractYouTubeIDLoose(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "btweb://") || strings.HasPrefix(low, "ytweb://") {
		rest := s[8:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			rest = rest[:slash]
		}
		if len(rest) == 11 && isYTIDChars(rest) {
			return rest
		}
	}
	if idx := strings.Index(s, "v="); idx >= 0 && idx+13 <= len(s) {
		cand := s[idx+2 : idx+13]
		if isYTIDChars(cand) {
			return cand
		}
	}
	for _, pref := range []string{"youtu.be/", "/shorts/", "/embed/"} {
		if idx := strings.Index(s, pref); idx >= 0 {
			rest := s[idx+len(pref):]
			if len(rest) >= 11 && isYTIDChars(rest[:11]) {
				return rest[:11]
			}
		}
	}
	if len(s) == 11 && isYTIDChars(s) {
		return s
	}
	return ""
}

func isYTIDChars(s string) bool {
	if len(s) != 11 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// peekManifestFromDirectStream reads ONLY the first ~4 frames from a direct HTTP video stream
// (downloading ~100-250 KB instead of the whole video!) and extracts the Frame-0 Manifest bytes.
func peekManifestFromDirectStream(ffmpegPath, streamURL string, w, h int) ([]byte, error) {
	if w <= 0 || h <= 0 {
		return nil, errors.New("dimensões desconhecidas")
	}
	cmd := exec.Command(ffmpegPath,
		"-loglevel", "error",
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "3",
		"-i", streamURL,
		"-frames:v", "6",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1",
	)
	sysutil.ApplySubprocessAttrs(cmd, true)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	frame := codec.NewYUVFrame(w, h)
	manifestSeen := map[uint32][]byte{}
	var hint codec.DecodeHint
	manifestSpread := false

	for fi := 0; fi < 6; fi++ {
		if _, err := io.ReadFull(stdout, frame.Buf); err != nil {
			break
		}
		res, decErr := codec.DecodeFrameWithHint(frame, hint)
		if decErr != nil {
			if fi == 0 && len(manifestSeen) == 0 {
				return nil, decErr
			}
			continue
		}
		if hint.HeaderKind == codec.HeaderKindUnknown {
			hint = codec.DecodeHint{HeaderKind: res.HeaderKind, ProfileID: res.Header.ProfileID}
			if res.HeaderKind == codec.HeaderKindChromaKey {
				hint.ExpectedPhase = int(res.Header.ArtTheme)
			}
		}
		if res.Header.Flags&codec.FlagManifest != 0 {
			if res.Header.Flags&codec.FlagSpread != 0 {
				manifestSpread = true
			}
			cp := make([]byte, len(res.Payload))
			copy(cp, res.Payload)
			manifestSeen[res.Header.FrameIndex] = cp
			// Check if we already have the full manifest length!
			if m0, ok := manifestSeen[0]; ok && len(m0) >= 4 {
				mLen := int(binary.LittleEndian.Uint32(m0[0:4]))
				hdrOff := 4
				if manifestSpread {
					hdrOff = 8
				}
				var buf bytes.Buffer
				complete := true
				for i := uint32(0); ; i++ {
					ch, ok := manifestSeen[i]
					if !ok {
						if buf.Len() >= hdrOff+mLen {
							break
						}
						complete = false
						break
					}
					buf.Write(ch)
					if buf.Len() >= hdrOff+mLen {
						break
					}
				}
				if complete && buf.Len() >= hdrOff+mLen {
					raw := buf.Bytes()
					out := make([]byte, mLen)
					copy(out, raw[hdrOff:hdrOff+mLen])
					return out, nil
				}
			}
		} else if len(manifestSeen) > 0 {
			break
		}
	}
	if len(manifestSeen) == 0 {
		return nil, errors.New("nenhum frame de manifesto encontrado")
	}
	var buf bytes.Buffer
	for i := uint32(0); i < uint32(len(manifestSeen)); i++ {
		ch, ok := manifestSeen[i]
		if !ok {
			return nil, errors.New("manifesto incompleto")
		}
		buf.Write(ch)
	}
	raw := buf.Bytes()
	hdrOff := 4
	if manifestSpread {
		hdrOff = 8
	}
	if len(raw) < hdrOff {
		return nil, errors.New("manifesto curto")
	}
	mLen := int(binary.LittleEndian.Uint32(raw[0:4]))
	if hdrOff+mLen > len(raw) {
		return nil, errors.New("manifesto truncado")
	}
	out := make([]byte, mLen)
	copy(out, raw[hdrOff:hdrOff+mLen])
	return out, nil
}

func buildPeekMetaFromManifest(m *packer.ContainerManifest, address, id, status string) PeekItemResponse {
	hasIdx := false
	for _, f := range m.Files {
		b := strings.ToLower(filepath.Base(f.RelPath))
		if b == "index.html" || b == "index.htm" {
			hasIdx = true
			break
		}
	}
	title := ""
	subtitle := ""
	icon := ""
	category := ""
	version := ""
	if m.SiteMeta != nil {
		title = strings.TrimSpace(m.SiteMeta.Title)
		subtitle = strings.TrimSpace(m.SiteMeta.Subtitle)
		icon = strings.TrimSpace(m.SiteMeta.Icon)
		category = strings.TrimSpace(m.SiteMeta.Category)
		version = strings.TrimSpace(m.SiteMeta.Version)
	}
	if title == "" {
		// Graceful fallback for older videos published before SiteMeta: use top folder or file name!
		if prefix := detectManifestRootPrefix(m.Files); prefix != "" {
			title = strings.TrimSuffix(prefix, "/")
		} else if len(m.Files) == 1 {
			title = filepath.Base(m.Files[0].RelPath)
		} else if hasIdx {
			title = fmt.Sprintf("Site Óptico (%d arquivos)", len(m.Files))
		} else {
			title = fmt.Sprintf("Arquivos para Download (%d)", len(m.Files))
		}
	}
	if icon == "" {
		if hasIdx {
			icon = "🌐"
		} else {
			icon = "📦"
		}
	}
	return PeekItemResponse{
		Status:     status,
		Address:    address,
		ID:         id,
		Title:      title,
		Subtitle:   subtitle,
		Icon:       icon,
		Category:   category,
		Version:    version,
		FileCount:  len(m.Files),
		TotalBytes: m.TotalSize,
		HasIndex:   hasIdx,
	}
}

// PeekOpticalItemMeta reads ONLY Frame 0 of a local video or YouTube optical video to recover its
// Zero-Trace SiteMeta (never using public YouTube titles!). Returns neutral "locked_or_ineligible"
// whenever the video is encrypted without matching password OR is a non-site video.
func (s *Server) PeekOpticalItemMeta(rawAddr string, passwords []string, forceReload bool) PeekItemResponse {
	addr := strings.TrimSpace(rawAddr)
	vidID := extractYouTubeIDLoose(addr)
	neutral := PeekItemResponse{
		Status:  "locked_or_ineligible",
		Address: addr,
		ID:      vidID,
	}
	if addr == "" {
		return neutral
	}

	cacheKey := addr
	if vidID != "" {
		cacheKey = "yt:" + vidID
	} else if st, err := os.Stat(strings.Trim(addr, `"`)); err == nil {
		cacheKey = fmt.Sprintf("file:%s|%d|%d", strings.Trim(addr, `"`), st.ModTime().UnixNano(), st.Size())
	}

	if !forceReload && len(passwords) == 0 {
		if cached, ok := getCachedOpenMeta(cacheKey); ok {
			cached.Address = addr
			return cached
		}
	}

	peekSem <- struct{}{}
	defer func() { <-peekSem }()

	tools := media.DetectTools()
	if !tools.HasFFmpeg {
		return neutral
	}

	var encManifest []byte
	localPath := strings.Trim(addr, `"`)
	if vidID != "" {
		ytURL := "https://www.youtube.com/watch?v=" + vidID
		if cachedFile := s.findCachedVideo(ytURL); cachedFile != "" {
			if dec, err := codec.DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, cachedFile, true, nil); err == nil {
				encManifest = dec.EncryptedManifest
			}
		} else if tools.HasYtDlp {
			info, err := youtube.ResolveDirectStreamURL(youtube.YtDlpOptions{
				YtDlpPath:  tools.YtDlpPath,
				FFmpegPath: tools.FFmpegPath,
				JSRuntime:  tools.JSRuntime,
			}, ytURL)
			if err == nil && info != nil && info.StreamURL != "" {
				if m, pErr := peekManifestFromDirectStream(tools.FFmpegPath, info.StreamURL, info.Width, info.Height); pErr == nil {
					encManifest = m
				}
			}
		}
	} else if isRemoteURL(localPath) {
		if cachedFile := s.findCachedVideo(localPath); cachedFile != "" {
			if dec, err := codec.DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, cachedFile, true, nil); err == nil {
				encManifest = dec.EncryptedManifest
			}
		}
	} else if _, err := os.Stat(localPath); err == nil {
		if dec, err := codec.DecodeVideoStream(tools.FFmpegPath, tools.FFprobePath, localPath, true, nil); err == nil {
			encManifest = dec.EncryptedManifest
		}
	}

	if len(encManifest) == 0 {
		return neutral
	}

	// Unwrap shard manifest (YTSH001) if shard 0 carries inner manifest
	if isShard, sInfo, sErr := crypto.ParseShardManifest(encManifest); isShard && sErr == nil && len(sInfo.InnerManifest) > 0 {
		encManifest = sInfo.InnerManifest
	}

	// 1. Open Optical Web (YTWB001)
	if isOpen, _, mBytes, oErr := crypto.ParseOpenWebManifest(encManifest); isOpen && oErr == nil {
		if manifest, err := packer.UnmarshalManifest(mBytes); err == nil {
			resp := buildPeekMetaFromManifest(manifest, addr, vidID, "open")
			putCachedOpenMeta(cacheKey, resp)
			return resp
		}
		return neutral
	}

	// 2. Password-protected Public Post-Quantum (YTPUB001) — ONLY reveal if passwords match!
	if isPub, layers, salt, contUUID, encM, pErr := crypto.ParsePublicManifest(encManifest); isPub && pErr == nil {
		cleanPWs, _ := crypto.NormalizePublicPasswords(passwords)
		if len(cleanPWs) == layers && layers > 0 {
			if mJSON, err := crypto.DecryptPublicCascade(cleanPWs, salt, encM, []byte("YTCloud-Public-Manifest:"+contUUID)); err == nil {
				if manifest, uErr := packer.UnmarshalManifest(mJSON); uErr == nil {
					return buildPeekMetaFromManifest(manifest, addr, vidID, "unlocked")
				}
			}
		}
		// Plausible deniability: identical response to non-site videos!
		return neutral
	}

	return neutral
}

func (s *Server) handlePlaylistPeekItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "método não permitido")
		return
	}
	var req struct {
		Address     string   `json:"address"`
		Passwords   []string `json:"passwords"`
		ForceReload bool     `json:"force_reload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	writeJSON(w, s.PeekOpticalItemMeta(req.Address, req.Passwords, req.ForceReload))
}
