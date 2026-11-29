package codec

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"ytcloud/internal/sysutil"
)

// encodeStreamWithChromaKey encodes an encrypted manifest + payload into a video where a real
// Chroma Key (green/blue/custom screen) foreground video or image is composited IN FRONT of the
// chosen optical background. Each frame dynamically packs as many RS-protected bytes as fit in
// the free background macroblocks around that frame's moving silhouette!
func encodeStreamWithChromaKey(
	opts VideoEncodeOptions,
	res Resolution,
	bgProf Profile,
	vCodec string,
	crf int,
	fps int,
	ffmpeg string,
	ckPath string,
	encryptedManifest []byte,
	encryptedPayload []byte,
) (*VideoEncodeStats, error) {
	if _, _, ok := ckGridCellSize(res.Width, res.Height); !ok {
		return nil, fmt.Errorf("resolução %dx%d não suporta grade Chroma Key 80×45", res.Width, res.Height)
	}

	ckStream, err := OpenChromaKeyStream(ffmpeg, opts.FFprobePath, ckPath, res.Width, res.Height, fps, opts.VisualStyle.ChromaKey, opts.LowPriority)
	if err != nil {
		return nil, err
	}
	defer ckStream.Close()

	// Peek frame 0 so we can estimate total frames for progress bar & ambient audio duration
	firstFG, err := ckStream.NextFrame()
	if err != nil {
		return nil, fmt.Errorf("erro lendo primeiro frame do vídeo Chroma Key: %w", err)
	}
	subMode := ChromaKeySubModeForProfile(bgProf)
	firstCap, _ := ChromaKeyPayloadCapacity(firstFG, res.Width, res.Height, subMode)
	if firstCap <= 0 {
		return nil, errors.New("o vídeo/imagem Chroma Key cobriu quase 100% da tela — reduza a Escala ou ajuste a Cor-Chave/Tolerância para liberar espaço aos dados")
	}

	// Build Manifest-First blob: [4B len][encryptedManifest]
	manifestBlob := make([]byte, 4+len(encryptedManifest))
	binary.LittleEndian.PutUint32(manifestBlob[0:4], uint32(len(encryptedManifest)))
	copy(manifestBlob[4:], encryptedManifest)

	estMan := (len(manifestBlob) + firstCap - 1) / firstCap
	if estMan < 1 {
		estMan = 1
	}
	estData := 0
	if len(encryptedPayload) > 0 {
		estData = (len(encryptedPayload) + firstCap - 1) / firstCap
	}
	estTotal := estMan + estData
	if opts.TargetFrames > estTotal {
		estTotal = opts.TargetFrames
	}

	threads := opts.Threads
	if threads <= 0 {
		threads = GetMaxWorkers()
	}
	if threads < 1 {
		threads = 2
	}

	maxrate, bufsize := "18M", "36M"
	if res.Width <= 1280 {
		maxrate, bufsize = "14M", "28M"
	} else if res.Width <= 1920 {
		maxrate, bufsize = "18M", "36M"
	} else if res.Width <= 2560 {
		maxrate, bufsize = "24M", "48M"
	} else {
		maxrate, bufsize = "28M", "56M"
	}

	// Resolve audio (auto prefers host/chromakey audio if present, else ambient if bgProf generates audio)
	audioMode := strings.ToLower(strings.TrimSpace(opts.AudioMode))
	if audioMode == "" || audioMode == "auto" {
		if ckPath != "" && !isNoAudioMediaPath(ckPath) {
			audioMode = "host"
		} else if bgProf.GenerateAudio {
			audioMode = "ambient"
		} else if opts.HostVideoPath != "" && !isNoAudioMediaPath(opts.HostVideoPath) {
			audioMode = "host"
		} else {
			audioMode = "none"
		}
	}
	var audioInputPath, tempAudioPath string
	switch audioMode {
	case "ambient":
		durSec := float64(estTotal+fps*4) / float64(fps)
		if durSec < 3.0 {
			durSec = 3.0
		}
		mOpts := opts.MusicOpts
		if mOpts.Seed == 0 {
			mOpts.Seed = opts.ContainerID
		}
		wavBytes := SynthMusicWAV(durSec, mOpts)
		tempAudioPath = opts.OutputPath + ".ambient.wav"
		if err := os.WriteFile(tempAudioPath, wavBytes, 0o600); err == nil {
			defer os.Remove(tempAudioPath)
			audioInputPath = tempAudioPath
		}
	case "host":
		if opts.HostVideoPath != "" && !isNoAudioMediaPath(opts.HostVideoPath) {
			if _, err := os.Stat(opts.HostVideoPath); err == nil {
				audioInputPath = opts.HostVideoPath
			}
		}
		if audioInputPath == "" && ckPath != "" && !isNoAudioMediaPath(ckPath) {
			audioInputPath = ckPath
		}
	case "file":
		if opts.AudioPath != "" {
			if _, err := os.Stat(opts.AudioPath); err == nil {
				audioInputPath = opts.AudioPath
			}
		}
	}

	// Optional background host video or photo
	var (
		hostCmd       *exec.Cmd
		hostStdout    io.ReadCloser
		staticHostBuf *YUVFrame
	)
	if opts.HostVideoPath != "" {
		if _, err := os.Stat(opts.HostVideoPath); err == nil {
			if isStaticImagePath(opts.HostVideoPath) {
				if imgFr, err := loadStaticHostImage(ffmpeg, opts.HostVideoPath, res.Width, res.Height, opts.LowPriority); err == nil {
					staticHostBuf = imgFr
				} else {
					return nil, err
				}
			} else {
				hCmd := exec.Command(ffmpeg,
					"-loglevel", "error",
					"-threads", strconv.Itoa(threads),
					"-stream_loop", "-1",
					"-i", opts.HostVideoPath,
					"-vf", fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,fps=%d", res.Width, res.Height, res.Width, res.Height, fps),
					"-f", "rawvideo", "-pix_fmt", "yuv420p", "pipe:1",
				)
				sysutil.ApplySubprocessAttrs(hCmd, opts.LowPriority)
				if hs, err := hCmd.StdoutPipe(); err == nil {
					if err := hCmd.Start(); err == nil {
						hostCmd = hCmd
						hostStdout = hs
						defer func() {
							_ = hostCmd.Process.Kill()
							_ = hostCmd.Wait()
						}()
					}
				}
			}
		}
	}

	// Build FFmpeg command (use CRF tuned for Chroma Key sharpness + crisp 0% BER optical background)
	effCRF := crf
	if vCodec == "h264" && (effCRF <= 0 || effCRF > 26) {
		effCRF = 24
	} else if vCodec == "vp9" && (effCRF <= 0 || effCRF > 38) {
		effCRF = 36
	} else if vCodec == "av1" && (effCRF <= 0 || effCRF > 38) {
		effCRF = 36
	}

	args := []string{
		"-y",
		"-loglevel", "error",
		"-threads", strconv.Itoa(threads),
		"-f", "rawvideo",
		"-pixel_format", "yuv420p",
		"-video_size", fmt.Sprintf("%dx%d", res.Width, res.Height),
		"-framerate", strconv.Itoa(fps),
		"-i", "pipe:0",
	}
	ext := strings.ToLower(filepath.Ext(opts.OutputPath))
	if audioInputPath != "" {
		aCodec := "aac"
		aBitrate := "128k"
		if ext == ".webm" || ext == ".mkv" {
			aCodec = "libopus"
			aBitrate = "96k"
		}
		args = append(args,
			"-stream_loop", "-1", "-i", audioInputPath,
			"-map", "0:v:0", "-map", "1:a:0?",
			"-c:a", aCodec, "-b:a", aBitrate,
			"-shortest",
		)
	}
	switch vCodec {
	case "av1":
		args = append(args,
			"-c:v", "libaom-av1", "-b:v", "0", "-crf", strconv.Itoa(effCRF),
			"-row-mt", "1", "-threads", strconv.Itoa(threads),
			"-cpu-used", "8", "-usage", "realtime", "-tiles", "2x2",
			"-pix_fmt", "yuv420p", "-g", strconv.Itoa(fps),
		)
		if ext == ".mp4" {
			args = append(args, "-movflags", "+faststart")
		}
		args = append(args, opts.OutputPath)
	case "vp9":
		args = append(args,
			"-c:v", "libvpx-vp9", "-b:v", "0", "-crf", strconv.Itoa(effCRF),
			"-row-mt", "1", "-threads", strconv.Itoa(threads),
			"-cpu-used", "5", "-deadline", "good",
			"-pix_fmt", "yuv420p", "-g", strconv.Itoa(fps),
			opts.OutputPath,
		)
	case "hevc":
		args = append(args,
			"-c:v", "libx265", "-preset", "fast", "-crf", strconv.Itoa(effCRF),
			"-x265-params", "log-level=error:bframes=0:ref=1", "-tag:v", "hvc1",
			"-pix_fmt", "yuv420p", "-g", strconv.Itoa(fps), "-movflags", "+faststart",
			opts.OutputPath,
		)
	default:
		args = append(args,
			"-c:v", "libx264", "-preset", "medium", "-crf", strconv.Itoa(effCRF),
			"-maxrate", maxrate, "-bufsize", bufsize,
			"-threads", strconv.Itoa(threads),
			"-x264-params", "deblock=0:0:rc-lookahead=8:ref=1:bframes=0",
			"-pix_fmt", "yuv420p", "-g", strconv.Itoa(fps), "-movflags", "+faststart",
			opts.OutputPath,
		)
	}

	if opts.Ctx != nil && opts.Ctx.Err() != nil {
		return nil, opts.Ctx.Err()
	}
	cmd := exec.Command(ffmpeg, args...)
	sysutil.ApplySubprocessAttrs(cmd, opts.LowPriority)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("erro abrindo pipe FFmpeg: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("erro iniciando FFmpeg: %w", err)
	}

	encDoneCh := make(chan struct{})
	defer close(encDoneCh)
	if opts.Ctx != nil {
		go func() {
			select {
			case <-opts.Ctx.Done():
				_ = stdin.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				if hostCmd != nil && hostCmd.Process != nil {
					_ = hostCmd.Process.Kill()
				}
				ckStream.Close()
			case <-encDoneCh:
			}
		}()
	}

	// Bounded multi-core worker pool preserving strict frame ordering
	encWorkers := threads
	if encWorkers > 6 {
		encWorkers = 6
	}
	if encWorkers < 1 {
		encWorkers = 1
	}
	type ckResult struct {
		outBuf *YUVFrame
		err    error
	}
	type ckJob struct {
		outBuf    *YUVFrame
		hostBuf   *YUVFrame
		ownedHost bool
		fg        *ChromaKeyMaskFrame
		hdr       FrameHeader
		chunk     []byte
		done      chan ckResult
	}

	bufCap := encWorkers + 2
	freeOut := make(chan *YUVFrame, bufCap)
	for i := 0; i < bufCap; i++ {
		freeOut <- NewYUVFrame(res.Width, res.Height)
	}
	var freeHost chan *YUVFrame
	if hostStdout != nil {
		freeHost = make(chan *YUVFrame, bufCap)
		for i := 0; i < bufCap; i++ {
			freeHost <- NewYUVFrame(res.Width, res.Height)
		}
	}

	workCh := make(chan ckJob, bufCap)
	orderCh := make(chan chan ckResult, bufCap)
	var encWG sync.WaitGroup
	for wi := 0; wi < encWorkers; wi++ {
		encWG.Add(1)
		go func() {
			defer encWG.Done()
			for job := range workCh {
				err := EncodeChromaKeyFrame(job.outBuf, job.hostBuf, job.fg, bgProf, job.hdr, job.chunk, opts.VisualStyle)
				if job.ownedHost && freeHost != nil && job.hostBuf != nil {
					freeHost <- job.hostBuf
				}
				job.done <- ckResult{outBuf: job.outBuf, err: err}
			}
		}()
	}

	var (
		writeErr   error
		writeErrMu sync.Mutex
		writerDone = make(chan struct{})
	)
	getWriteErr := func() error {
		writeErrMu.Lock()
		defer writeErrMu.Unlock()
		return writeErr
	}
	setWriteErr := func(e error) {
		writeErrMu.Lock()
		if writeErr == nil {
			writeErr = e
		}
		writeErrMu.Unlock()
	}

	go func() {
		defer close(writerDone)
		written := 0
		for doneCh := range orderCh {
			r := <-doneCh
			if getWriteErr() == nil {
				if r.err != nil {
					setWriteErr(r.err)
				} else if err := writeChunked(stdin, r.outBuf.Buf); err != nil {
					if opts.Ctx != nil && opts.Ctx.Err() != nil {
						setWriteErr(opts.Ctx.Err())
					} else {
						setWriteErr(fmt.Errorf("erro escrevendo frame Chroma Key %d no FFmpeg: %w", written, err))
					}
				} else {
					written++
					if opts.OnProgress != nil {
						tot := estTotal
						if written > tot {
							tot = written
						}
						opts.OnProgress(written, tot)
					}
				}
			}
			freeOut <- r.outBuf
		}
	}()

	finishPipe := func() error {
		close(workCh)
		encWG.Wait()
		close(orderCh)
		<-writerDone
		return getWriteErr()
	}
	abortEnc := func(e error) error {
		_ = finishPipe()
		_ = stdin.Close()
		_ = cmd.Wait()
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			_ = os.Remove(opts.OutputPath)
			return opts.Ctx.Err()
		}
		return e
	}

	acquireHost := func() (*YUVFrame, bool) {
		if staticHostBuf != nil {
			return staticHostBuf, false
		}
		if hostStdout != nil && freeHost != nil {
			hb := <-freeHost
			if err := readFullChunked(hostStdout, hb.Buf); err == nil {
				return hb, true
			}
			freeHost <- hb
		}
		return nil, false
	}

	nextFG := func() (*ChromaKeyMaskFrame, error) {
		if firstFG != nil {
			f := firstFG
			firstFG = nil
			return f, nil
		}
		return ckStream.NextFrame()
	}

	submit := func(fg *ChromaKeyMaskFrame, hdr FrameHeader, chunk []byte) error {
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			setWriteErr(opts.Ctx.Err())
			return opts.Ctx.Err()
		}
		if err := getWriteErr(); err != nil {
			return err
		}
		outBuf := <-freeOut
		hb, owned := acquireHost()
		doneCh := make(chan ckResult, 1)
		orderCh <- doneCh
		workCh <- ckJob{
			outBuf:    outBuf,
			hostBuf:   hb,
			ownedHost: owned,
			fg:        fg,
			hdr:       hdr,
			chunk:     chunk,
			done:      doneCh,
		}
		return nil
	}

	var (
		frameIdx       int
		manifestFrames int
		dataFrames     int
		totalPaySum    int
		zeroCapStreak  int
	)

	// 1. Stream Manifest frames first (Manifest-First layout, variable per-frame capacity!)
	mOff := 0
	for mOff < len(manifestBlob) {
		fg, err := nextFG()
		if err != nil {
			return nil, abortEnc(fmt.Errorf("erro lendo frame Chroma Key %d: %w", frameIdx, err))
		}
		capB, _ := ChromaKeyPayloadCapacity(fg, res.Width, res.Height, subMode)
		if capB <= 0 {
			zeroCapStreak++
			if zeroCapStreak > 30 {
				return nil, abortEnc(errors.New("vídeo Chroma Key bloqueou toda a tela por >30 frames seguidos"))
			}
			hdr := FrameHeader{ContainerID: opts.ContainerID, ArtTheme: opts.ArtTheme, FrameIndex: uint32(frameIdx), Flags: FlagVisualFiller}
			if err := submit(fg, hdr, nil); err != nil {
				return nil, abortEnc(err)
			}
			frameIdx++
			continue
		}
		zeroCapStreak = 0
		end := mOff + capB
		if end > len(manifestBlob) {
			end = len(manifestBlob)
		}
		flags := FlagManifest
		var totF uint32
		if end >= len(manifestBlob) && len(encryptedPayload) == 0 {
			flags |= FlagLastFrame
			totF = uint32(frameIdx + 1)
		}
		hdr := FrameHeader{
			ContainerID: opts.ContainerID,
			ArtTheme:    opts.ArtTheme,
			FrameIndex:  uint32(frameIdx),
			TotalFrames: totF,
			Flags:       flags,
		}
		if err := submit(fg, hdr, manifestBlob[mOff:end]); err != nil {
			return nil, abortEnc(err)
		}
		totalPaySum += end - mOff
		mOff = end
		manifestFrames++
		frameIdx++
	}

	// 2. Stream encrypted payload dynamically across free Chroma Key silhouette area!
	pOff := 0
	for pOff < len(encryptedPayload) {
		fg, err := nextFG()
		if err != nil {
			return nil, abortEnc(fmt.Errorf("erro lendo frame Chroma Key %d: %w", frameIdx, err))
		}
		capB, _ := ChromaKeyPayloadCapacity(fg, res.Width, res.Height, subMode)
		if capB <= 0 {
			zeroCapStreak++
			if zeroCapStreak > 30 {
				return nil, abortEnc(errors.New("vídeo Chroma Key bloqueou toda a tela por >30 frames seguidos"))
			}
			hdr := FrameHeader{ContainerID: opts.ContainerID, ArtTheme: opts.ArtTheme, FrameIndex: uint32(frameIdx), Flags: FlagVisualFiller}
			if err := submit(fg, hdr, nil); err != nil {
				return nil, abortEnc(err)
			}
			frameIdx++
			continue
		}
		zeroCapStreak = 0
		end := pOff + capB
		if end > len(encryptedPayload) {
			end = len(encryptedPayload)
		}
		var flags uint8
		var totF uint32
		if end >= len(encryptedPayload) {
			flags |= FlagLastFrame
			totF = uint32(frameIdx + 1)
		}
		hdr := FrameHeader{
			ContainerID: opts.ContainerID,
			ArtTheme:    opts.ArtTheme,
			FrameIndex:  uint32(frameIdx),
			TotalFrames: totF,
			Flags:       flags,
		}
		if err := submit(fg, hdr, encryptedPayload[pOff:end]); err != nil {
			return nil, abortEnc(err)
		}
		totalPaySum += end - pOff
		pOff = end
		dataFrames++
		frameIdx++
	}

	// 3. Optional trailing visual-continuation frames when TargetFrames > frameIdx
	for frameIdx < opts.TargetFrames {
		fg, err := nextFG()
		if err != nil {
			break
		}
		hdr := FrameHeader{
			ContainerID: opts.ContainerID,
			ArtTheme:    opts.ArtTheme,
			FrameIndex:  uint32(frameIdx),
			Flags:       FlagVisualFiller,
		}
		if err := submit(fg, hdr, nil); err != nil {
			return nil, abortEnc(err)
		}
		frameIdx++
	}

	if err := finishPipe(); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			_ = os.Remove(opts.OutputPath)
			return nil, opts.Ctx.Err()
		}
		return nil, err
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			_ = os.Remove(opts.OutputPath)
			return nil, opts.Ctx.Err()
		}
		return nil, fmt.Errorf("FFmpeg falhou no Chroma Key: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	st, err := os.Stat(opts.OutputPath)
	if err != nil {
		return nil, err
	}
	avgPay := firstCap
	if manifestFrames+dataFrames > 0 {
		avgPay = totalPaySum / (manifestFrames + dataFrames)
	}
	return &VideoEncodeStats{
		OutputPath:      opts.OutputPath,
		Width:           res.Width,
		Height:          res.Height,
		FPS:             fps,
		ProfileCode:     ProfileChromaKey.String(),
		VideoCodec:      vCodec,
		ManifestFrames:  manifestFrames,
		DataFrames:      dataFrames,
		TotalFrames:     frameIdx,
		VideoSizeBytes:  st.Size(),
		PayloadPerFrame: avgPay,
	}, nil
}

func (id ProfileID) String() string {
	if p, ok := Profiles[id]; ok {
		return p.Code
	}
	return fmt.Sprintf("profile-%d", id)
}
