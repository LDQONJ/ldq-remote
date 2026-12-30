package installer

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"com.ldq/ldq-tunnel/winupdate"
	"github.com/klauspost/compress/zstd"
)

const (
	VBCableArchive       = "drivers/VBCABLE_Driver_Pack46.zip"
	TrailerMagic         = "LDQINST1"
	FooterSize           = 64
	MaxManifestSize      = 16 << 20
	PayloadFormatTarZstd = "tar.zst"
	ZstdWindowSize       = 32 << 20
	ZstdDecoderMaxWindow = 64 << 20
)

type ManifestFile struct {
	Path   string `json:"path"` // forward-slash relative path
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type PackageManifest struct {
	SchemaVersion int            `json:"schemaVersion"`
	AppID         string         `json:"appId"`
	AppName       string         `json:"appName"`
	Version       string         `json:"version"`
	VersionTag    string         `json:"versionTag"`
	WinVer        string         `json:"winVer"`
	Arch          string         `json:"arch"`
	PayloadFormat string         `json:"payloadFormat"` // "tar.zst"
	PayloadSize   int64          `json:"payloadSize"`
	PayloadSHA256 string         `json:"payloadSha256"`
	StubSHA256    string         `json:"stubSha256"`
	TotalSize     int64          `json:"totalSize"`
	Files         []ManifestFile `json:"files"`
}

// PackageFooter is encoded as 64 little-endian bytes at EOF of a setup executable.
type PackageFooter struct {
	StubSize       uint64
	PayloadSize    uint64
	ManifestSize   uint64
	ManifestSHA256 [32]byte
}

func EncodeFooter(f PackageFooter) [FooterSize]byte {
	var buf [FooterSize]byte
	copy(buf[0:8], TrailerMagic)
	binary.LittleEndian.PutUint64(buf[8:16], f.StubSize)
	binary.LittleEndian.PutUint64(buf[16:24], f.PayloadSize)
	binary.LittleEndian.PutUint64(buf[24:32], f.ManifestSize)
	copy(buf[32:64], f.ManifestSHA256[:])
	return buf
}

func DecodeFooter(buf []byte) (PackageFooter, error) {
	if len(buf) != FooterSize {
		return PackageFooter{}, errors.New("安装包尾部长度无效")
	}
	if string(buf[0:8]) != TrailerMagic {
		return PackageFooter{}, errors.New("未包含 LDQ 安装载荷标识")
	}
	var f PackageFooter
	f.StubSize = binary.LittleEndian.Uint64(buf[8:16])
	f.PayloadSize = binary.LittleEndian.Uint64(buf[16:24])
	f.ManifestSize = binary.LittleEndian.Uint64(buf[24:32])
	copy(f.ManifestSHA256[:], buf[32:64])
	if f.StubSize == 0 || f.PayloadSize == 0 || f.ManifestSize == 0 || f.ManifestSize > MaxManifestSize {
		return PackageFooter{}, errors.New("安装包载荷索引损坏或越界")
	}
	return f, nil
}

// OpenedPackage provides safe read access to a self-extracting setup executable.
type OpenedPackage struct {
	Path          string
	Footer        PackageFooter
	Manifest      PackageManifest
	payloadOffset int64
}

var ErrNoEmbeddedPayload = errors.New("当前程序不包含内嵌安装载荷")

func OpenPackage(exePath string) (*OpenedPackage, error) {
	f, err := os.Open(exePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	if fileSize < FooterSize {
		return nil, ErrNoEmbeddedPayload
	}

	var footerBuf [FooterSize]byte
	if _, err := f.ReadAt(footerBuf[:], fileSize-FooterSize); err != nil {
		return nil, err
	}
	if string(footerBuf[0:8]) != TrailerMagic {
		return nil, ErrNoEmbeddedPayload
	}
	footer, err := DecodeFooter(footerBuf[:])
	if err != nil {
		return nil, err
	}

	sum := uint64(FooterSize) + footer.StubSize + footer.PayloadSize + footer.ManifestSize
	if sum != uint64(fileSize) {
		return nil, fmt.Errorf("安装包大小校验不一致 (expected=%d, actual=%d)", sum, fileSize)
	}

	manifestOffset := int64(footer.StubSize + footer.PayloadSize)
	manifestBytes := make([]byte, footer.ManifestSize)
	if _, err := f.ReadAt(manifestBytes, manifestOffset); err != nil {
		return nil, fmt.Errorf("读取安装清单失败: %w", err)
	}
	gotManifestSHA := sha256.Sum256(manifestBytes)
	if gotManifestSHA != footer.ManifestSHA256 {
		return nil, errors.New("安装清单 SHA-256 校验失败，安装包可能已损坏")
	}

	var manifest PackageManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, fmt.Errorf("解析安装清单失败: %w", err)
	}
	if manifest.SchemaVersion != 1 || manifest.PayloadFormat != PayloadFormatTarZstd {
		return nil, fmt.Errorf("不支持的安装包格式 (schema=%d, format=%q)", manifest.SchemaVersion, manifest.PayloadFormat)
	}
	if manifest.PayloadSize != int64(footer.PayloadSize) || len(manifest.Files) == 0 {
		return nil, errors.New("安装清单字段不一致")
	}

	return &OpenedPackage{
		Path:          exePath,
		Footer:        footer,
		Manifest:      manifest,
		payloadOffset: int64(footer.StubSize),
	}, nil
}

// ExtractStubExecutable copies the payload-free stub prefix of the setup executable to dstPath
// (used to install ldq-uninstall.exe without bundling an extra copy inside the payload).
func (p *OpenedPackage) ExtractStubExecutable(dstPath string) error {
	src, err := os.Open(p.Path)
	if err != nil {
		return err
	}
	defer src.Close()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(src, int64(p.Footer.StubSize)))
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(dstPath)
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		return closeErr
	}
	if n != int64(p.Footer.StubSize) {
		_ = os.Remove(dstPath)
		return errors.New("写入卸载程序不完整")
	}
	if expected := strings.ToLower(strings.TrimSpace(p.Manifest.StubSHA256)); expected != "" {
		actual := hex.EncodeToString(h.Sum(nil))
		if actual != expected {
			_ = os.Remove(dstPath)
			return fmt.Errorf("卸载程序 SHA-256 校验失败 (expected=%s, actual=%s)", expected, actual)
		}
	}
	return nil
}

// ExtractAndVerifyPayload decompresses the solid tar.zst stream into stagingDir and verifies
// both the compressed stream SHA-256 and every extracted file's exact size and SHA-256.
func (p *OpenedPackage) ExtractAndVerifyPayload(stagingDir string, onProgress func(extractedBytes, totalBytes int64, currentFile string)) ([]string, error) {
	src, err := os.Open(p.Path)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return nil, err
	}

	expectedFiles := make(map[string]ManifestFile, len(p.Manifest.Files))
	for _, mf := range p.Manifest.Files {
		rel, cErr := winupdate.CleanRelInstallPath(mf.Path)
		if cErr != nil {
			return nil, cErr
		}
		key := strings.ToLower(filepath.ToSlash(rel))
		if _, dup := expectedFiles[key]; dup {
			return nil, fmt.Errorf("安装清单包含重复文件: %s", mf.Path)
		}
		expectedFiles[key] = mf
	}

	section := io.NewSectionReader(src, p.payloadOffset, int64(p.Footer.PayloadSize))
	payloadHasher := sha256.New()
	tee := io.TeeReader(section, payloadHasher)

	zstdReader, err := zstd.NewReader(
		tee,
		zstd.WithDecoderMaxWindow(ZstdDecoderMaxWindow),
		zstd.WithDecoderConcurrency(1),
	)
	if err != nil {
		return nil, fmt.Errorf("初始化 ZSTD 解压器失败: %w", err)
	}
	defer zstdReader.Close()

	tarReader := tar.NewReader(zstdReader)
	seen := make(map[string]bool, len(expectedFiles))
	extractedPaths := make([]string, 0, len(expectedFiles))
	var extractedBytes int64

	for {
		hdr, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("解压安装包内容失败: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("安装包包含不支持的条目类型: %s (%d)", hdr.Name, hdr.Typeflag)
		}
		rel, err := winupdate.CleanRelInstallPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(filepath.ToSlash(rel))
		mf, ok := expectedFiles[key]
		if !ok {
			return nil, fmt.Errorf("安装包包含未登记文件: %s", hdr.Name)
		}
		if hdr.Size != mf.Size || hdr.Size < 0 || hdr.Size > winupdate.MaxStagingFileExtractSize {
			return nil, fmt.Errorf("文件大小与清单不符: %s (hdr=%d, manifest=%d)", mf.Path, hdr.Size, mf.Size)
		}

		dstPath := filepath.Join(stagingDir, rel)
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return nil, err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return nil, err
		}
		fh := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, fh), io.LimitReader(tarReader, hdr.Size+1))
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(dstPath)
			if copyErr != nil {
				return nil, fmt.Errorf("写入文件失败 (%s): %w", mf.Path, copyErr)
			}
			return nil, closeErr
		}
		if n != mf.Size {
			_ = os.Remove(dstPath)
			return nil, fmt.Errorf("文件长度不匹配 (%s): got=%d want=%d", mf.Path, n, mf.Size)
		}
		gotSHA := hex.EncodeToString(fh.Sum(nil))
		if !strings.EqualFold(gotSHA, strings.TrimSpace(mf.SHA256)) {
			_ = os.Remove(dstPath)
			return nil, fmt.Errorf("文件校验失败 (%s): got=%s want=%s", mf.Path, gotSHA, mf.SHA256)
		}

		seen[key] = true
		extractedPaths = append(extractedPaths, rel)
		extractedBytes += n
		if onProgress != nil {
			onProgress(extractedBytes, p.Manifest.TotalSize, filepath.ToSlash(rel))
		}
	}

	// Drain any trailing zstd frame/padding bytes so payloadHasher covers the entire payload.
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return nil, fmt.Errorf("读取安装包校验尾失败: %w", err)
	}
	actualPayloadSHA := hex.EncodeToString(payloadHasher.Sum(nil))
	if !strings.EqualFold(actualPayloadSHA, strings.TrimSpace(p.Manifest.PayloadSHA256)) {
		return nil, fmt.Errorf("安装包压缩载荷 SHA-256 校验失败 (got=%s, want=%s)", actualPayloadSHA, p.Manifest.PayloadSHA256)
	}

	if len(seen) != len(expectedFiles) {
		for _, mf := range p.Manifest.Files {
			rel, _ := winupdate.CleanRelInstallPath(mf.Path)
			if !seen[strings.ToLower(filepath.ToSlash(rel))] {
				return nil, fmt.Errorf("安装包缺少文件: %s", mf.Path)
			}
		}
	}
	sort.Strings(extractedPaths)
	return extractedPaths, nil
}

// VerifyZstdStream validates that zstPath is readable by the exact pure-Go reader embedded in ldq-setup.
func VerifyZstdStream(zstPath string) error {
	f, err := os.Open(zstPath)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := zstd.NewReader(
		f,
		zstd.WithDecoderMaxWindow(ZstdDecoderMaxWindow),
		zstd.WithDecoderConcurrency(1),
	)
	if err != nil {
		return fmt.Errorf("生成的 ZSTD 流不兼容内置解压器: %w", err)
	}
	defer r.Close()
	tr := tar.NewReader(r)
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("校验 ZSTD/TAR 流失败: %w", err)
		}
	}
	return nil
}

// BuildDeterministicTar writes all listed source files (with normalized forward-slash paths)
// into tarPath and returns manifest entries plus total uncompressed size.
type PackFileInput struct {
	RelPath string // forward-slash relative path inside install dir
	SrcPath string
}

func BuildDeterministicTar(tarPath string, inputs []PackFileInput) ([]ManifestFile, int64, error) {
	sorted := append([]PackFileInput(nil), inputs...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].RelPath < sorted[j].RelPath
	})

	out, err := os.Create(tarPath)
	if err != nil {
		return nil, 0, err
	}
	defer out.Close()

	tw := tar.NewWriter(out)
	entries := make([]ManifestFile, 0, len(sorted))
	var total int64

	for _, item := range sorted {
		cleanRel, err := winupdate.CleanRelInstallPath(item.RelPath)
		if err != nil {
			_ = tw.Close()
			return nil, 0, err
		}
		slashRel := filepath.ToSlash(cleanRel)
		st, err := os.Stat(item.SrcPath)
		if err != nil || st.IsDir() {
			_ = tw.Close()
			return nil, 0, fmt.Errorf("缺少待打包文件: %s", item.SrcPath)
		}
		f, err := os.Open(item.SrcPath)
		if err != nil {
			_ = tw.Close()
			return nil, 0, err
		}
		hdr := &tar.Header{
			Name:     slashRel,
			Mode:     0o755,
			Size:     st.Size(),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = f.Close()
			_ = tw.Close()
			return nil, 0, err
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(tw, h), f)
		_ = f.Close()
		if copyErr != nil {
			_ = tw.Close()
			return nil, 0, copyErr
		}
		entries = append(entries, ManifestFile{
			Path:   slashRel,
			Size:   n,
			SHA256: hex.EncodeToString(h.Sum(nil)),
		})
		total += n
	}

	if err := tw.Close(); err != nil {
		return nil, 0, err
	}
	if err := out.Sync(); err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}

// AssembleInstallerExe writes stub + zstPayload + manifest.json + 64-byte footer atomically.
func AssembleInstallerExe(outPath, stubPath, zstPath string, manifest PackageManifest) error {
	stubSHA, stubSize, err := winupdate.FileSHA256Hex(stubPath)
	if err != nil {
		return fmt.Errorf("读取 stub 失败: %w", err)
	}
	payloadSHA, payloadSize, err := winupdate.FileSHA256Hex(zstPath)
	if err != nil {
		return fmt.Errorf("读取 payload 失败: %w", err)
	}

	manifest.SchemaVersion = 1
	manifest.PayloadFormat = PayloadFormatTarZstd
	manifest.PayloadSize = payloadSize
	manifest.PayloadSHA256 = payloadSHA
	manifest.StubSHA256 = stubSHA

	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	manifestSHA := sha256.Sum256(manifestBytes)

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	tmpPath := outPath + ".tmp"
	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}

	copyFile := func(src string) error {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(out, f)
		return err
	}

	if err := copyFile(stubPath); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := copyFile(zstPath); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := out.Write(manifestBytes); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	footer := EncodeFooter(PackageFooter{
		StubSize:       uint64(stubSize),
		PayloadSize:    uint64(payloadSize),
		ManifestSize:   uint64(len(manifestBytes)),
		ManifestSHA256: manifestSHA,
	})
	if _, err := out.Write(footer[:]); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return winupdate.AtomicMoveFile(tmpPath, outPath)
}

// CompressTarZstd compresses tarPath into zstPath using pure-Go ZSTD with a large sliding window
// so shared Go runtime/stdlib code across bundled executables deduplicates cleanly while keeping
// decompression well under a second.
func CompressTarZstd(tarPath, zstPath string, windowSize int) error {
	if windowSize <= 0 {
		windowSize = ZstdWindowSize
	}
	in, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(zstPath)
	if err != nil {
		return err
	}
	zw, err := zstd.NewWriter(
		out,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithWindowSize(windowSize),
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(true),
	)
	if err != nil {
		_ = out.Close()
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		_ = out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
