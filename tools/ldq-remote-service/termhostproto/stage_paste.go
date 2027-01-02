package termhostproto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	StagePasteMaxBytes    int64 = 20 * 1024 * 1024
	StagePasteMaxDirBytes int64 = 200 * 1024 * 1024
	StagePasteMaxDirFiles       = 200
	StagePasteTTL               = 24 * time.Hour
	StagePasteChunkBytes        = 64 * 1024
)

// SanitizePasteExt normalizes a requested file extension into a strictly safe ASCII
// lowercase ".<alnum>" token (1..10 chars) so client input can never inject path
// traversal or shell metacharacters.
func SanitizePasteExt(rawExt, kind string) string {
	s := strings.ToLower(strings.TrimSpace(rawExt))
	if s != "" {
		hasPathSep := false
		// If a full filename or path was passed, extract only the last extension.
		if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
			s = s[idx+1:]
			hasPathSep = true
		}
		if dot := strings.LastIndexByte(s, '.'); dot >= 0 {
			s = s[dot:]
		} else if !hasPathSep {
			s = "." + s
		} else {
			s = ""
		}
		if len(s) >= 2 && len(s) <= 11 && s[0] == '.' {
			ok := true
			for i := 1; i < len(s); i++ {
				c := s[i]
				if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
					ok = false
					break
				}
			}
			if ok {
				return s
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(kind), "image") {
		return ".png"
	}
	return ".bin"
}

// NormalizePasteSHA256 returns a lowercase 64-char hex digest or "" if invalid.
func NormalizePasteSHA256(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return s
}

// ResolvePasteDir returns the per-user ASCII temp directory used for staged terminal pastes.
func ResolvePasteDir(goos string, uid int) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		return filepath.Join(os.TempDir(), "ldq-paste")
	}
	if uid < 0 {
		uid = os.Geteuid()
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ldq-paste-%d", uid))
}

// EnsurePasteDir creates dir with restrictive permissions (0700) and adjusts ownership
// on Unix when a root daemon stages files for a non-root session user.
func EnsurePasteDir(dir string, uid, gid int) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("empty paste dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o700)
		if uid > 0 && os.Geteuid() == 0 {
			_ = os.Chown(dir, uid, gid)
		}
	}
	return nil
}

// ComputeFileSHA256AndSize computes the size and hex SHA-256 of a local regular file.
func ComputeFileSHA256AndSize(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	if st.IsDir() {
		return 0, "", errors.New("不支持直接粘贴目录")
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// FindExistingStagedPaste checks dir for a regular file whose content matches
// (size, sha256Hex, ext). On match, refreshes mtime so TTL is extended.
func FindExistingStagedPaste(dir, ext, sha256Hex string, size int64) string {
	sha256Hex = NormalizePasteSHA256(sha256Hex)
	if dir == "" || sha256Hex == "" || size <= 0 {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	suffix := "-" + sha256Hex[:12] + ext
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, suffix) || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != size {
			continue
		}
		full := filepath.Join(dir, name)
		actualSize, actualHash, err := ComputeFileSHA256AndSize(full)
		if err == nil && actualSize == size && actualHash == sha256Hex {
			now := time.Now()
			_ = os.Chtimes(full, now, now)
			return full
		}
	}
	return ""
}

// StagePasteFromReader streams expectedSize bytes from r into an atomic file inside dir,
// validates expectedSHA256 if provided, and runs TTL + quota cleanup.
func StagePasteFromReader(dir, ext, kind, expectedSHA256 string, expectedSize int64, uid, gid int, r io.Reader) (string, string, error) {
	if expectedSize <= 0 {
		return "", "", errors.New("粘贴内容为空")
	}
	if expectedSize > StagePasteMaxBytes {
		return "", "", fmt.Errorf("粘贴文件超过大小上限（最大 %d MB）", StagePasteMaxBytes/(1024*1024))
	}
	ext = SanitizePasteExt(ext, kind)
	expectedSHA256 = NormalizePasteSHA256(expectedSHA256)
	if err := EnsurePasteDir(dir, uid, gid); err != nil {
		return "", "", err
	}

	tmp, err := os.CreateTemp(dir, ".stage-*.tmp")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(0o600)
	}

	hasher := sha256.New()
	n, err := io.CopyN(io.MultiWriter(tmp, hasher), r, expectedSize)
	if err != nil {
		return "", "", fmt.Errorf("接收粘贴数据失败: %w", err)
	}
	if n != expectedSize {
		return "", "", fmt.Errorf("接收粘贴数据长度不匹配: got %d want %d", n, expectedSize)
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA256 != "" && actualHash != expectedSHA256 {
		return "", "", errors.New("粘贴文件校验失败")
	}

	if existing := FindExistingStagedPaste(dir, ext, actualHash, expectedSize); existing != "" {
		CleanupPasteDir(dir, StagePasteTTL, StagePasteMaxDirBytes, StagePasteMaxDirFiles, existing)
		return existing, actualHash, nil
	}

	prefix := "file"
	if strings.EqualFold(strings.TrimSpace(kind), "image") {
		prefix = "img"
	}
	stamp := time.Now().Format("20060102-150405")
	finalPath := filepath.Join(dir, fmt.Sprintf("%s-%s-%s%s", prefix, stamp, actualHash[:12], ext))
	if _, statErr := os.Stat(finalPath); statErr == nil {
		finalPath = filepath.Join(dir, fmt.Sprintf("%s-%s-%03d-%s%s", prefix, stamp, time.Now().Nanosecond()/1_000_000, actualHash[:12], ext))
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", "", err
	}
	cleanupTmp = false
	if runtime.GOOS != "windows" {
		_ = os.Chmod(finalPath, 0o600)
		if uid > 0 && os.Geteuid() == 0 {
			_ = os.Chown(finalPath, uid, gid)
		}
	}

	CleanupPasteDir(dir, StagePasteTTL, StagePasteMaxDirBytes, StagePasteMaxDirFiles, finalPath)
	return finalPath, actualHash, nil
}

// StagePasteFromLocalFile stages a local file into dir with deduplication and quota cleanup.
func StagePasteFromLocalFile(dir, localPath, kind string, uid, gid int) (string, error) {
	size, shaHex, err := ComputeFileSHA256AndSize(localPath)
	if err != nil {
		return "", err
	}
	if size <= 0 {
		return "", errors.New("粘贴文件为空")
	}
	if size > StagePasteMaxBytes {
		return "", fmt.Errorf("粘贴文件超过大小上限（最大 %d MB）", StagePasteMaxBytes/(1024*1024))
	}
	ext := SanitizePasteExt(filepath.Ext(localPath), kind)
	if err := EnsurePasteDir(dir, uid, gid); err != nil {
		return "", err
	}
	if existing := FindExistingStagedPaste(dir, ext, shaHex, size); existing != "" {
		CleanupPasteDir(dir, StagePasteTTL, StagePasteMaxDirBytes, StagePasteMaxDirFiles, existing)
		return existing, nil
	}
	f, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	staged, _, err := StagePasteFromReader(dir, ext, kind, shaHex, size, uid, gid, f)
	return staged, err
}

// CleanupPasteDir removes expired paste files (older than ttl) and enforces maxBytes / maxFiles
// LRU eviction while preserving keepPath.
func CleanupPasteDir(dir string, ttl time.Duration, maxBytes int64, maxFiles int, keepPath string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := time.Now()
	keepClean := ""
	if keepPath != "" {
		keepClean = filepath.Clean(keepPath)
	}
	type item struct {
		path    string
		size    int64
		modTime time.Time
	}
	var kept []item
	var totalBytes int64
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		full := filepath.Join(dir, ent.Name())
		if strings.HasPrefix(ent.Name(), ".stage-") && strings.HasSuffix(ent.Name(), ".tmp") {
			if now.Sub(info.ModTime()) > 5*time.Minute {
				_ = os.Remove(full)
			}
			continue
		}
		if keepClean != "" && filepath.Clean(full) == keepClean {
			totalBytes += info.Size()
			continue
		}
		if ttl > 0 && now.Sub(info.ModTime()) > ttl {
			_ = os.Remove(full)
			continue
		}
		kept = append(kept, item{path: full, size: info.Size(), modTime: info.ModTime()})
		totalBytes += info.Size()
	}
	// Count kept files plus keepPath (if present in dir).
	keepBonus := 0
	if keepClean != "" {
		keepBonus = 1
	}
	if (maxBytes <= 0 || totalBytes <= maxBytes) && (maxFiles <= 0 || len(kept)+keepBonus <= maxFiles) {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		return kept[i].modTime.Before(kept[j].modTime)
	})
	remaining := len(kept) + keepBonus
	for _, it := range kept {
		overBytes := maxBytes > 0 && totalBytes > maxBytes
		overFiles := maxFiles > 0 && remaining > maxFiles
		if !overBytes && !overFiles {
			break
		}
		_ = os.Remove(it.path)
		totalBytes -= it.size
		remaining--
	}
}

// FormatStagedPathsForShell formats one or more paths for safe single-line terminal pasting.
// Pure safe paths stay bare (no redundant quotes) so AI TUIs recognize attachments directly;
// paths with spaces or shell metacharacters are quoted appropriately for hostOS.
func FormatStagedPathsForShell(paths []string, hostOS string) string {
	isWin := strings.EqualFold(strings.TrimSpace(hostOS), "windows")
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if isSafeBarePath(p, isWin) {
			parts = append(parts, p)
		} else if isWin {
			escaped := strings.ReplaceAll(p, `"`, `\"`)
			parts = append(parts, `"`+escaped+`"`)
		} else {
			escaped := strings.ReplaceAll(p, `'`, `'\''`)
			parts = append(parts, `'`+escaped+`'`)
		}
	}
	return strings.Join(parts, " ")
}

func isSafeBarePath(p string, isWin bool) bool {
	if p == "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '.', '_', '-', '/', '+', '@', ':':
			continue
		case '\\':
			if isWin {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

// DataFrameReader adapts a stream of binary MsgData frames into an io.Reader
// capped at remaining bytes, avoiding buffering full uploads in memory.
type DataFrameReader struct {
	r         io.Reader
	wantType  byte
	remaining int64
	buf       []byte
}

func NewDataFrameReader(r io.Reader, wantType byte, totalBytes int64) *DataFrameReader {
	return &DataFrameReader{
		r:         r,
		wantType:  wantType,
		remaining: totalBytes,
	}
}

func (d *DataFrameReader) Read(p []byte) (int, error) {
	if d.remaining <= 0 {
		return 0, io.EOF
	}
	for len(d.buf) == 0 {
		mt, payload, err := ReadFrame(d.r)
		if err != nil {
			return 0, err
		}
		if mt != d.wantType {
			return 0, fmt.Errorf("unexpected paste frame type 0x%02x (want 0x%02x)", mt, d.wantType)
		}
		if len(payload) == 0 {
			return 0, io.ErrUnexpectedEOF
		}
		d.buf = payload
	}
	n := len(p)
	if int64(n) > d.remaining {
		n = int(d.remaining)
	}
	if n > len(d.buf) {
		n = len(d.buf)
	}
	copy(p[:n], d.buf[:n])
	d.buf = d.buf[n:]
	d.remaining -= int64(n)
	return n, nil
}
