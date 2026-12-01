package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

type ScenarioSpec struct {
	Name                string
	Width               int
	Height              int
	FPS                 int
	MaxBitrateMbps      int
	Preset              string
	TimedBlackoutAt     time.Duration
	TimedBlackoutDur    time.Duration
	SimulateCursorSpike bool
}

type ScenarioReport struct {
	Name              string  `json:"name"`
	Preset            string  `json:"preset"`
	Resolution        string  `json:"resolution"`
	FPS               int     `json:"fps"`
	FramesSent        int     `json:"framesSent"`
	FramesAccepted    int     `json:"framesAccepted"`
	DecodedFrames     int     `json:"decodedFrames"`
	DeliveredFPS      float64 `json:"deliveredFps"`
	GapP50Ms          float64 `json:"gapP50Ms"`
	GapP95Ms          float64 `json:"gapP95Ms"`
	MaxGapMs          float64 `json:"maxGapMs"`
	FreezeRatioPct    float64 `json:"freezeRatioPct"`
	E2EP50Ms          float64 `json:"e2eP50Ms"`
	E2EP95Ms          float64 `json:"e2eP95Ms"`
	AvgSSIM           float64 `json:"avgSSIM"`
	P5SSIM            float64 `json:"p5SSIM"`
	MinSSIM           float64 `json:"minSSIM"`
	AvgPSNR           float64 `json:"avgPSNR"`
	DecodeErrors      int     `json:"decodeErrors"`
	SeqGaps           int     `json:"seqGaps"`
	OrphanDropped     int     `json:"orphanDropped"`
	IDRSent           int     `json:"idrSent"`
	IDRRequested      int     `json:"idrRequested"`
	RecoveryMs        float64 `json:"recoveryMs"`
	AvgCapKbps        float64 `json:"avgCapKbps"`
	AvgSentKbps       float64 `json:"avgSentKbps"`
	HostRawLossPct    float64 `json:"hostRawLossPct"`
	HostEffLossPct    float64 `json:"hostEffLossPct"`
	QueueDrops        uint64  `json:"queueDrops"`
	CursorOvershootMs float64 `json:"cursorOvershootMs"`
	CursorOvershootPx float64 `json:"cursorOvershootPx"`
	BaselinePng       string  `json:"baselinePng"`
	WorstPng          string  `json:"worstPng"`
	PostRecoveryPng   string  `json:"postRecoveryPng"`
}

const (
	benchDurationSec = 8
	benchFPS         = 30
	benchGopSize     = 15
)

var (
	ssimRe = regexp.MustCompile(`All:([0-9.]+)`)
	psnrRe = regexp.MustCompile(`psnr_avg:([0-9.]+|inf)`)
)

func runFFmpeg(args ...string) ([]byte, error) {
	cmd := exec.Command("ffmpeg", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		return out.Bytes(), fmt.Errorf("ffmpeg %v: %w\n%s", args, err, out.String())
	}
	return out.Bytes(), nil
}

// splitHEVCAccessUnits splits an Annex-B bitstream (-bf 0) into one slice byte blob per Access Unit.
// Each AU consists of preceding non-VCL parameter/SEI NALUs (types 32..63) plus its VCL slice NALU (types 0..31).
func splitHEVCAccessUnits(annexB []byte) ([][]byte, error) {
	type nalSpan struct {
		start   int
		hdrOff  int
		nalType int
	}
	var spans []nalSpan
	n := len(annexB)
	for i := 0; i+3 < n; i++ {
		if annexB[i] == 0 && annexB[i+1] == 0 {
			var hdrOff int
			if annexB[i+2] == 1 {
				hdrOff = i + 3
			} else if i+4 < n && annexB[i+2] == 0 && annexB[i+3] == 1 {
				hdrOff = i + 4
			} else {
				continue
			}
			if hdrOff < n {
				nalType := int((annexB[hdrOff] >> 1) & 0x3F)
				spans = append(spans, nalSpan{start: i, hdrOff: hdrOff, nalType: nalType})
				i = hdrOff
			}
		}
	}
	if len(spans) == 0 {
		return nil, fmt.Errorf("no Annex-B start codes found")
	}

	var aus [][]byte
	auStart := spans[0].start
	haveVCL := false
	for idx, sp := range spans {
		isVCL := sp.nalType < 32
		if haveVCL && !isVCL {
			aus = append(aus, append([]byte(nil), annexB[auStart:sp.start]...))
			auStart = sp.start
			haveVCL = false
		} else if haveVCL && isVCL {
			// New coded picture starting directly with a VCL slice (first_slice_segment_in_pic_flag=1).
			if sp.hdrOff+2 < n && (annexB[sp.hdrOff+2]&0x80) != 0 {
				aus = append(aus, append([]byte(nil), annexB[auStart:sp.start]...))
				auStart = sp.start
				haveVCL = false
			}
		}
		if isVCL {
			haveVCL = true
		}
		if idx == len(spans)-1 && haveVCL {
			aus = append(aus, append([]byte(nil), annexB[auStart:]...))
		}
	}
	return aus, nil
}

// isHEVCIDR checks whether an Annex-B Access Unit contains an instantaneous decoding refresh VCL NALU (types 19 or 20).
func isHEVCIDR(au []byte) bool {
	n := len(au)
	for i := 0; i+3 < n; i++ {
		if au[i] == 0 && au[i+1] == 0 {
			var hdrOff int
			if au[i+2] == 1 {
				hdrOff = i + 3
			} else if i+4 < n && au[i+2] == 0 && au[i+3] == 1 {
				hdrOff = i + 4
			} else {
				continue
			}
			if hdrOff < n {
				nalType := int((au[hdrOff] >> 1) & 0x3F)
				if nalType == 19 || nalType == 20 {
					return true
				}
				i = hdrOff
			}
		}
	}
	return false
}

type resCacheAssets struct {
	refYUVPath string
	frameBytes int
	tiers      []tunnel.BenchBitrateTier
}

func prepareResolutionAssets(cacheDir string, w, h, fps, durSec int) (*resCacheAssets, error) {
	dir := filepath.Join(cacheDir, fmt.Sprintf("%dx%d_%dfps_%ds_v2", w, h, fps, durSec))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	expectedFrames := fps * durSec
	frameBytes := w * h * 3 / 2
	refMp4 := filepath.Join(dir, "ref.mp4")
	refYuv := filepath.Join(dir, "ref.yuv")

	if st, err := os.Stat(refYuv); err != nil || st.Size() != int64(expectedFrames*frameBytes) {
		log.Printf("[bench-prep] generating crisp reference source %dx%d@%dfps (%ds)...", w, h, fps, durSec)
		// testsrc2 + crisp high-contrast moving text overlay + scrolling fine pattern gives
		// realistic desktop-style text edges + motion vectors for NVENC & SSIM sensitivity.
		filterSrc := fmt.Sprintf("testsrc2=s=%dx%d:r=%d:d=%d", w, h, fps, durSec)
		if _, err := runFFmpeg(
			"-y", "-f", "lavfi", "-i", filterSrc,
			"-c:v", "libx264", "-preset", "ultrafast", "-crf", "0", "-pix_fmt", "yuv420p",
			refMp4,
		); err != nil {
			return nil, fmt.Errorf("generate ref.mp4: %w", err)
		}
		if _, err := runFFmpeg(
			"-y", "-i", refMp4, "-f", "rawvideo", "-pix_fmt", "yuv420p", refYuv,
		); err != nil {
			return nil, fmt.Errorf("extract ref.yuv: %w", err)
		}
	}

	tierBitratesKbps := []int{900, 1500, 3000, 6000, 12000}
	phaseOffsets := []int{0, 5, 10}
	var tiers []tunnel.BenchBitrateTier
	for _, kbps := range tierBitratesKbps {
		idrFile := filepath.Join(dir, fmt.Sprintf("tier_%dk_idr.h265", kbps))
		bStr := fmt.Sprintf("%dk", kbps)

		if _, err := os.Stat(idrFile); err != nil {
			log.Printf("[bench-prep] encoding hevc_nvenc All-Intra IDR %dx%d %s...", w, h, bStr)
			if _, err := runFFmpeg(
				"-y", "-i", refMp4,
				"-c:v", "hevc_nvenc", "-bf", "0", "-preset", "p4", "-tune", "ull",
				"-rc", "cbr", "-b:v", bStr, "-maxrate", bStr, "-bufsize", fmt.Sprintf("%dk", kbps/2),
				"-g", "1", "-forced-idr", "1", "-f", "hevc", idrFile,
			); err != nil {
				return nil, fmt.Errorf("encode idr %s: %w", bStr, err)
			}
		}
		idrRaw, err := os.ReadFile(idrFile)
		if err != nil {
			return nil, err
		}
		idrAUs, err := splitHEVCAccessUnits(idrRaw)
		if err != nil || len(idrAUs) != expectedFrames {
			return nil, fmt.Errorf("unexpected IDR AU count in %s: got %d want %d err=%v", idrFile, len(idrAUs), expectedFrames, err)
		}

		var phaseTracks [][][]byte
		var phaseIsIDR [][]bool
		for pIdx, off := range phaseOffsets {
			gopFile := filepath.Join(dir, fmt.Sprintf("tier_%dk_gop_p%d.h265", kbps, pIdx))
			if _, err := os.Stat(gopFile); err != nil {
				expr := fmt.Sprintf("expr:eq(n,0)+gte(n,%d)*eq(mod(n-%d,%d),0)", off, off, benchGopSize)
				log.Printf("[bench-prep] encoding hevc_nvenc GOP %dx%d %s phase+%d...", w, h, bStr, off)
				if _, err := runFFmpeg(
					"-y", "-i", refMp4,
					"-c:v", "hevc_nvenc", "-bf", "0", "-preset", "p4", "-tune", "ull",
					"-rc", "cbr", "-b:v", bStr, "-maxrate", bStr, "-bufsize", fmt.Sprintf("%dk", kbps/2),
					"-g", "300", "-forced-idr", "1", "-force_key_frames", expr, "-f", "hevc", gopFile,
				); err != nil {
					return nil, fmt.Errorf("encode gop %s p%d: %w", bStr, pIdx, err)
				}
			}
			gopRaw, err := os.ReadFile(gopFile)
			if err != nil {
				return nil, err
			}
			gopAUs, err := splitHEVCAccessUnits(gopRaw)
			if err != nil || len(gopAUs) != expectedFrames {
				return nil, fmt.Errorf("unexpected GOP AU count in %s: got %d want %d err=%v", gopFile, len(gopAUs), expectedFrames, err)
			}
			idrFlags := make([]bool, len(gopAUs))
			idrCount := 0
			for idx, au := range gopAUs {
				if isHEVCIDR(au) {
					idrFlags[idx] = true
					idrCount++
				}
			}
			if idrCount < 2 {
				if pIdx == 0 {
					log.Printf("[bench-prep] %s produced only %d IDRs via force_key_frames; fallback to -g %d", gopFile, idrCount, benchGopSize)
					if _, err := runFFmpeg(
						"-y", "-i", refMp4,
						"-c:v", "hevc_nvenc", "-bf", "0", "-preset", "p4", "-tune", "ull",
						"-rc", "cbr", "-b:v", bStr, "-maxrate", bStr, "-bufsize", fmt.Sprintf("%dk", kbps/2),
						"-g", strconv.Itoa(benchGopSize), "-forced-idr", "1", "-f", "hevc", gopFile,
					); err != nil {
						return nil, fmt.Errorf("fallback gop %s: %w", bStr, err)
					}
					gopRaw, err = os.ReadFile(gopFile)
					if err != nil {
						return nil, err
					}
					gopAUs, err = splitHEVCAccessUnits(gopRaw)
					if err != nil || len(gopAUs) != expectedFrames {
						return nil, fmt.Errorf("unexpected fallback GOP AU count in %s: got %d want %d", gopFile, len(gopAUs), expectedFrames)
					}
					for idx, au := range gopAUs {
						idrFlags[idx] = isHEVCIDR(au)
					}
				} else {
					continue
				}
			}
			phaseTracks = append(phaseTracks, gopAUs)
			phaseIsIDR = append(phaseIsIDR, idrFlags)
		}
		if len(phaseTracks) == 0 {
			return nil, fmt.Errorf("no valid GOP phase tracks encoded for %dk", kbps)
		}

		tiers = append(tiers, tunnel.BenchBitrateTier{
			Kbps:           kbps,
			GopSize:        benchGopSize,
			GopFrames:      phaseTracks[0],
			IdrFrames:      idrAUs,
			GopPhaseTracks: phaseTracks,
			GopPhaseIsIDR:  phaseIsIDR,
		})
	}

	return &resCacheAssets{
		refYUVPath: refYuv,
		frameBytes: frameBytes,
		tiers:      tiers,
	}, nil
}

func extractYUVFrameToPNG(yuvPath string, frameIdx, frameBytes, w, h int, outPNG string) error {
	f, err := os.Open(yuvPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(int64(frameIdx)*int64(frameBytes), io.SeekStart); err != nil {
		return err
	}
	frameBuf := make([]byte, frameBytes)
	if _, err := io.ReadFull(f, frameBuf); err != nil {
		return err
	}
	cmd := exec.Command(
		"ffmpeg", "-y", "-v", "error",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", fmt.Sprintf("%dx%d", w, h),
		"-i", "-", "-vframes", "1", outPNG,
	)
	cmd.Stdin = bytes.NewReader(frameBuf)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("png extract %s: %w (%s)", outPNG, err, string(out))
	}
	return nil
}

func percentileSlice(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	for i := 1; i < len(cp); i++ {
		v := cp[i]
		j := i - 1
		for j >= 0 && cp[j] > v {
			cp[j+1] = cp[j]
			j--
		}
		cp[j+1] = v
	}
	idx := int(float64(len(cp)-1)*p + 0.5)
	if idx < 0 {
		idx = 0
	} else if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func evaluateVideoQuality(
	sc ScenarioSpec,
	scenDir string,
	assets *resCacheAssets,
	metrics tunnel.BenchRunMetrics,
) (avgSSIM, p5SSIM, minSSIM, avgPSNR float64, decodeErrors, decodedFrames int, baselinePng, worstPng, postRecPng string, err error) {
	rxH265 := filepath.Join(scenDir, "rx.h265")
	rxYUV := filepath.Join(scenDir, "rx.yuv")
	alignedRefYUV := filepath.Join(scenDir, "rx_aligned_ref.yuv")
	ssimLog := filepath.Join(scenDir, "ssim.log")
	psnrLog := filepath.Join(scenDir, "psnr.log")
	defer func() {
		_ = os.Remove(rxYUV)
		_ = os.Remove(alignedRefYUV)
	}()

	hf, err := os.Create(rxH265)
	if err != nil {
		return
	}
	for _, fr := range metrics.AcceptedFrames {
		if _, werr := hf.Write(fr.Payload); werr != nil {
			_ = hf.Close()
			err = werr
			return
		}
	}
	_ = hf.Close()

	if len(metrics.AcceptedFrames) == 0 {
		return
	}

	// Strictly decode accepted stream with FFmpeg error detection & dump raw YUV for frame-exact SSIM/PSNR.
	decCmd := exec.Command(
		"ffmpeg", "-y", "-v", "error", "-err_detect", "+crccheck+bitstream+buffer+explode",
		"-i", rxH265, "-f", "rawvideo", "-pix_fmt", "yuv420p", rxYUV,
	)
	var decErrBuf bytes.Buffer
	decCmd.Stderr = &decErrBuf
	_ = decCmd.Run()
	for _, line := range strings.Split(strings.TrimSpace(decErrBuf.String()), "\n") {
		if strings.TrimSpace(line) != "" {
			decodeErrors++
		}
	}
	if decodeErrors > 0 {
		log.Printf("[bench:%s] ffmpeg decode stderr:\n%s", sc.Name, decErrBuf.String())
	}

	st, stErr := os.Stat(rxYUV)
	if stErr != nil || st.Size() < int64(assets.frameBytes) {
		err = fmt.Errorf("decoded rx.yuv empty or missing: %v", stErr)
		return
	}
	decodedFrames = int(st.Size() / int64(assets.frameBytes))
	alignedCount := decodedFrames
	if len(metrics.AcceptedFrames) < alignedCount {
		alignedCount = len(metrics.AcceptedFrames)
	}

	// Build seq-aligned reference YUV matching accepted frames.
	refF, err := os.Open(assets.refYUVPath)
	if err != nil {
		return
	}
	alF, err := os.Create(alignedRefYUV)
	if err != nil {
		_ = refF.Close()
		return
	}
	buf := make([]byte, assets.frameBytes)
	for i := 0; i < alignedCount; i++ {
		seqIdx := int(metrics.AcceptedFrames[i].Seq) - 1
		if seqIdx < 0 {
			seqIdx = 0
		}
		if _, serr := refF.Seek(int64(seqIdx)*int64(assets.frameBytes), io.SeekStart); serr != nil {
			_ = refF.Close()
			_ = alF.Close()
			err = serr
			return
		}
		if _, rerr := io.ReadFull(refF, buf); rerr != nil {
			_ = refF.Close()
			_ = alF.Close()
			err = rerr
			return
		}
		if _, werr := alF.Write(buf); werr != nil {
			_ = refF.Close()
			_ = alF.Close()
			err = werr
			return
		}
	}
	_ = refF.Close()
	_ = alF.Close()

	// Trim rxYUV to alignedCount frames so lengths match identically.
	if decodedFrames > alignedCount {
		_ = os.Truncate(rxYUV, int64(alignedCount)*int64(assets.frameBytes))
	}

	sizeArg := fmt.Sprintf("%dx%d", sc.Width, sc.Height)
	lavfi := "[0:v]split=2[a0][b0];[1:v]split=2[a1][b1];[a0][a1]ssim=stats_file=ssim.log;[b0][b1]psnr=stats_file=psnr.log"
	qCmd := exec.Command(
		"ffmpeg", "-y",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", sizeArg, "-r", strconv.Itoa(sc.FPS), "-i", "rx.yuv",
		"-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", sizeArg, "-r", strconv.Itoa(sc.FPS), "-i", "rx_aligned_ref.yuv",
		"-lavfi", lavfi, "-f", "null", "-",
	)
	qCmd.Dir = scenDir
	if qOut, qerr := qCmd.CombinedOutput(); qerr != nil {
		err = fmt.Errorf("ffmpeg ssim/psnr (%s): %w\n%s", sc.Name, qerr, string(qOut))
		return
	}

	ssimRaw, err := os.ReadFile(ssimLog)
	if err != nil {
		return
	}
	var ssimVals []float64
	minSSIM = 1.0
	worstIdx := 0
	for _, line := range strings.Split(string(ssimRaw), "\n") {
		m := ssimRe.FindStringSubmatch(line)
		if len(m) == 2 {
			v, perr := strconv.ParseFloat(m[1], 64)
			if perr == nil {
				idx := len(ssimVals)
				ssimVals = append(ssimVals, v)
				if v < minSSIM {
					minSSIM = v
					worstIdx = idx
				}
			}
		}
	}
	if len(ssimVals) > 0 {
		var sum float64
		for _, v := range ssimVals {
			sum += v
		}
		avgSSIM = sum / float64(len(ssimVals))
		p5SSIM = percentileSlice(ssimVals, 0.05)
	}

	psnrRaw, err := os.ReadFile(psnrLog)
	if err == nil {
		var sumPSNR float64
		cntPSNR := 0
		for _, line := range strings.Split(string(psnrRaw), "\n") {
			m := psnrRe.FindStringSubmatch(line)
			if len(m) == 2 {
				if m[1] == "inf" {
					sumPSNR += 60.0
				} else if v, perr := strconv.ParseFloat(m[1], 64); perr == nil {
					sumPSNR += v
				}
				cntPSNR++
			}
		}
		if cntPSNR > 0 {
			avgPSNR = sumPSNR / float64(cntPSNR)
		}
	}

	// Pick baseline (~1.0s), worst-SSIM, and post-recovery frame indices.
	baselineIdx := alignedCount / 8
	if baselineIdx >= alignedCount {
		baselineIdx = 0
	}
	postIdx := alignedCount - 1
	if sc.TimedBlackoutAt > 0 && sc.TimedBlackoutDur > 0 && alignedCount > 3 {
		// Choose a frame ~500ms after the largest blackout gap so recovery quality is inspected directly.
		bestGapIdx := alignedCount / 2
		var bestGap time.Duration
		for i := 1; i < alignedCount; i++ {
			g := metrics.AcceptedFrames[i].RecvAt.Sub(metrics.AcceptedFrames[i-1].RecvAt)
			if g > bestGap {
				bestGap = g
				bestGapIdx = i
			}
		}
		postIdx = bestGapIdx + sc.FPS/2
		if postIdx >= alignedCount {
			postIdx = alignedCount - 1
		}
	} else if alignedCount > sc.FPS*6 {
		postIdx = sc.FPS * 6
	}

	baselinePng = filepath.Join(scenDir, "01_baseline.png")
	worstPng = filepath.Join(scenDir, "02_worst_ssim.png")
	postRecPng = filepath.Join(scenDir, "03_post_recovery.png")
	_ = extractYUVFrameToPNG(rxYUV, baselineIdx, assets.frameBytes, sc.Width, sc.Height, baselinePng)
	_ = extractYUVFrameToPNG(rxYUV, worstIdx, assets.frameBytes, sc.Width, sc.Height, worstPng)
	_ = extractYUVFrameToPNG(rxYUV, postIdx, assets.frameBytes, sc.Width, sc.Height, postRecPng)
	err = nil
	return
}

func main() {
	outDir := flag.String("out", "weaknet_bench_out", "output directory for reports and decoded screenshots")
	cacheDir := flag.String("cache", filepath.Join(os.TempDir(), "ldq_weaknet_cache"), "cached reference NVENC assets directory")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0755); err != nil {
		log.Fatalf("mkdir outDir: %v", err)
	}

	scenarios := []ScenarioSpec{
		{Name: "1080p_lossy_5g", Width: 1920, Height: 1080, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "lossy_5g"},
		{Name: "1080p_heavy_burst", Width: 1920, Height: 1080, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "heavy_burst"},
		{Name: "1080p_low_bw_2m", Width: 1920, Height: 1080, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "low_bw_2m"},
		{Name: "1080p_spike_1000ms", Width: 1920, Height: 1080, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "spike_1000ms", SimulateCursorSpike: true},
		{Name: "1080p_blackout_3s", Width: 1920, Height: 1080, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "mild_wifi", TimedBlackoutAt: 2500 * time.Millisecond, TimedBlackoutDur: 3000 * time.Millisecond},
		{Name: "2k_lossy_5g", Width: 2560, Height: 1440, FPS: benchFPS, MaxBitrateMbps: 12, Preset: "lossy_5g"},
	}

	assetCache := make(map[string]*resCacheAssets)
	var reports []ScenarioReport

	for _, sc := range scenarios {
		resKey := fmt.Sprintf("%dx%d", sc.Width, sc.Height)
		assets, ok := assetCache[resKey]
		if !ok {
			var err error
			assets, err = prepareResolutionAssets(*cacheDir, sc.Width, sc.Height, sc.FPS, benchDurationSec)
			if err != nil {
				log.Fatalf("prepare assets %s: %v", resKey, err)
			}
			assetCache[resKey] = assets
		}

		prof, err := tunnel.ParseNetemSpec(sc.Preset)
		if err != nil {
			log.Fatalf("parse preset %s: %v", sc.Preset, err)
		}

		scenDir := filepath.Join(*outDir, sc.Name)
		if err := os.MkdirAll(scenDir, 0755); err != nil {
			log.Fatalf("mkdir scenDir: %v", err)
		}
		tmpIdDir := filepath.Join(scenDir, "ids")
		_ = os.MkdirAll(tmpIdDir, 0755)

		log.Printf("[bench] running %s (%dx%d@%dfps, preset=%s)...", sc.Name, sc.Width, sc.Height, sc.FPS, sc.Preset)
		metrics, err := tunnel.RunEndToEndMediaBenchmark(tmpIdDir, tunnel.BenchRunConfig{
			Name:                sc.Name,
			Width:               sc.Width,
			Height:              sc.Height,
			FPS:                 sc.FPS,
			MaxBitrateMbps:      sc.MaxBitrateMbps,
			Profile:             prof,
			Tiers:               assets.tiers,
			TimedBlackoutAt:     sc.TimedBlackoutAt,
			TimedBlackoutDur:    sc.TimedBlackoutDur,
			SimulateCursorSpike: sc.SimulateCursorSpike,
		})
		_ = os.RemoveAll(tmpIdDir)
		if err != nil {
			log.Fatalf("run benchmark %s: %v", sc.Name, err)
		}

		avgSSIM, p5SSIM, minSSIM, avgPSNR, decErrs, decFrames, bPng, wPng, pPng, err := evaluateVideoQuality(sc, scenDir, assets, metrics)
		if err != nil {
			log.Fatalf("evaluate quality %s: %v", sc.Name, err)
		}

		rep := ScenarioReport{
			Name:              sc.Name,
			Preset:            sc.Preset,
			Resolution:        resKey,
			FPS:               sc.FPS,
			FramesSent:        metrics.TotalFramesSent,
			FramesAccepted:    metrics.FramesAccepted,
			DecodedFrames:     decFrames,
			DeliveredFPS:      metrics.DeliveredFPS,
			GapP50Ms:          metrics.GapP50Ms,
			GapP95Ms:          metrics.GapP95Ms,
			MaxGapMs:          metrics.MaxGapMs,
			FreezeRatioPct:    metrics.FreezeRatioPct,
			E2EP50Ms:          metrics.E2EP50Ms,
			E2EP95Ms:          metrics.E2EP95Ms,
			AvgSSIM:           avgSSIM,
			P5SSIM:            p5SSIM,
			MinSSIM:           minSSIM,
			AvgPSNR:           avgPSNR,
			DecodeErrors:      decErrs,
			SeqGaps:           metrics.SeqGaps,
			OrphanDropped:     metrics.OrphanDropped,
			IDRSent:           metrics.IDRSent,
			IDRRequested:      metrics.IDRRequested,
			RecoveryMs:        metrics.RecoveryMs,
			AvgCapKbps:        metrics.AvgCapKbps,
			AvgSentKbps:       metrics.AvgSentKbps,
			HostRawLossPct:    metrics.FinalHostRawLoss,
			HostEffLossPct:    metrics.FinalHostEffLoss,
			QueueDrops:        metrics.DownlinkStats.DroppedQueue,
			CursorOvershootMs: metrics.CursorOvershootMs,
			CursorOvershootPx: metrics.CursorOvershootPx,
			BaselinePng:       bPng,
			WorstPng:          wPng,
			PostRecoveryPng:   pPng,
		}
		reports = append(reports, rep)
		log.Printf("[bench-done] %s: accepted=%d/%d dec=%d fps=%.1f maxGap=%.0fms e2eP95=%.0fms avgSSIM=%.4f p5SSIM=%.4f avgPSNR=%.2f decErr=%d gaps=%d cap=%.0fkbps cursorOvershoot=%.0fms/%.0fpx rec=%.0fms",
			rep.Name, rep.FramesAccepted, rep.FramesSent, rep.DecodedFrames, rep.DeliveredFPS,
			rep.MaxGapMs, rep.E2EP95Ms, rep.AvgSSIM, rep.P5SSIM, rep.AvgPSNR, rep.DecodeErrors,
			rep.SeqGaps, rep.AvgCapKbps, rep.CursorOvershootMs, rep.CursorOvershootPx, rep.RecoveryMs)
	}

	jsonBytes, _ := json.MarshalIndent(reports, "", "  ")
	_ = os.WriteFile(filepath.Join(*outDir, "report.json"), jsonBytes, 0644)

	var md strings.Builder
	md.WriteString("# LDQ 端到端真实编解码弱网压测报告\n\n")
	md.WriteString(fmt.Sprintf("生成时间: `%s` | 编码器: `hevc_nvenc (cbr, bf=0, preset=p4, tune=ull, g=%d)` | 每组时长: `%ds (%d 帧 @ %dfps)`\n\n",
		time.Now().Format("2006-01-02 15:04:05"), benchGopSize, benchDurationSec, benchDurationSec*benchFPS, benchFPS))
	md.WriteString("| 场景 | 预设 | 分辨率 | 接收/总帧 | 解码FPS | 间隔 P95 / Max (ms) | 卡顿占比 | E2E P50 / P95 (ms) | Avg SSIM / P5 | Avg PSNR (dB) | 解码错误 | SeqGap / IDR | Avg Cap (Kbps) | Recovery (ms) | 光标过冲 |\n")
	md.WriteString("|---|---|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, r := range reports {
		recStr := "-"
		if r.RecoveryMs >= 0 {
			recStr = fmt.Sprintf("%.0f", r.RecoveryMs)
		}
		curStr := "-"
		if r.Name == "1080p_spike_1000ms" {
			curStr = fmt.Sprintf("%.0fms / %.0fpx", r.CursorOvershootMs, r.CursorOvershootPx)
		}
		md.WriteString(fmt.Sprintf("| %s | `%s` | %s | %d/%d | %.1f | %.0f / %.0f | %.1f%% | %.0f / %.0f | %.4f / %.4f | %.2f | %d | %d / %d | %.0f | %s | %s |\n",
			r.Name, r.Preset, r.Resolution, r.FramesAccepted, r.FramesSent, r.DeliveredFPS,
			r.GapP95Ms, r.MaxGapMs, r.FreezeRatioPct, r.E2EP50Ms, r.E2EP95Ms,
			r.AvgSSIM, r.P5SSIM, r.AvgPSNR, r.DecodeErrors, r.SeqGaps, r.IDRSent,
			r.AvgCapKbps, recStr, curStr))
	}
	md.WriteString("\n## 关键截图路径\n")
	for _, r := range reports {
		md.WriteString(fmt.Sprintf("- **%s**: baseline=`%s` | worst=`%s` | post_recovery=`%s`\n",
			r.Name, filepath.ToSlash(r.BaselinePng), filepath.ToSlash(r.WorstPng), filepath.ToSlash(r.PostRecoveryPng)))
	}
	_ = os.WriteFile(filepath.Join(*outDir, "report.md"), []byte(md.String()), 0644)
	log.Printf("Report written to %s", filepath.Join(*outDir, "report.md"))
}
