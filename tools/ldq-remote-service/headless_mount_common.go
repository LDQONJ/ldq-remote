package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// MountRule persists a remote filesystem mount configuration on a headless Linux controller.
type MountRule struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	RemotePath string `json:"remotePath,omitempty"` // "" = full device (Windows drives / Unix / / Android storage)
	MountPoint string `json:"mountPoint"`
	ReadOnly   bool   `json:"readOnly,omitempty"`
	AllowOther bool   `json:"allowOther,omitempty"`
	AutoStart  bool   `json:"autoStart,omitempty"`
	Enabled    bool   `json:"enabled"`
}

// HeadlessMountStatus reports a persisted mount rule and its live mount/tunnel state.
type HeadlessMountStatus struct {
	ID                   string  `json:"id"`
	PeerID               string  `json:"peerId"`
	PeerName             string  `json:"peerName"`
	PeerShortFingerprint string  `json:"peerShortFingerprint,omitempty"`
	Name                 string  `json:"name,omitempty"`
	RemotePath           string  `json:"remotePath,omitempty"`
	MountPoint           string  `json:"mountPoint"`
	AutoMountPoint       bool    `json:"autoMountPoint,omitempty"`
	ReadOnly             bool    `json:"readOnly,omitempty"`
	AllowOther           bool    `json:"allowOther,omitempty"`
	AutoStart            bool    `json:"autoStart,omitempty"`
	Enabled              bool    `json:"enabled"`
	Mounted              bool    `json:"mounted"`
	Connected            bool    `json:"connected"`
	Connecting           bool    `json:"connecting"`
	RemoteOS             string  `json:"remoteOs,omitempty"`
	Backend              string  `json:"backend,omitempty"`
	TotalBytes           uint64  `json:"totalBytes,omitempty"`
	FreeBytes            uint64  `json:"freeBytes,omitempty"`
	ModeLabel            string  `json:"modeLabel,omitempty"`
	ActiveRoute          string  `json:"activeRoute,omitempty"`
	RttMs                float64 `json:"rttMs,omitempty"`
	Error                string  `json:"error,omitempty"`
}

// HeadlessMountOpRequest is sent over the control pipe to manage persistent background mounts.
type HeadlessMountOpRequest struct {
	Op            string     `json:"op"` // "add" | "remove" | "enable" | "disable" | "start" | "stop" | "stop_all"
	PeerSelector  string     `json:"peerSelector,omitempty"`
	Selector      string     `json:"selector,omitempty"` // mount ID, mountPoint, name, or index
	Rule          *MountRule `json:"rule,omitempty"`
	StartNow      bool       `json:"startNow,omitempty"`
	ReuseExisting bool       `json:"reuseExisting,omitempty"`
}

// MountStatusFunc reports live tunnel status for an active mount session.
type MountStatusFunc func() (connected, connecting bool, modeLabel, activeRoute string, rttMs float64, errStr string)

// MountSpaceFunc reports cached remote disk capacity (total and free bytes) for an active mount.
type MountSpaceFunc func() (total, free uint64, ok bool)

// ForegroundMountOptions configures a standalone remote mount session (WebDAV / NFSv3 / FUSE).
type ForegroundMountOptions struct {
	Peer              HeadlessPeerProfile
	StateDir          string
	ModeOverride      string
	DisableOverlay    bool
	BindIP            string
	RemotePath        string
	MountPoint        string
	ReadOnly          bool
	AllowOther        bool
	CacheTTL          time.Duration
	DiskCacheMaxMiB   int
	AcquireSession    func(ctx context.Context, peer HeadlessPeerProfile) (*ClientSession, error)
	ReleaseSession    func(peer HeadlessPeerProfile, sess *ClientSession)
	InvalidateSession func(peer HeadlessPeerProfile, sess *ClientSession)
	OnStatusFn        func(fn MountStatusFunc)
	OnSpaceFn         func(fn MountSpaceFunc)
	OnReady           func(info ForegroundMountReadyInfo)
	OnUnmounting      func()
	OnUnmounted       func(lazy bool)
}

type ForegroundMountReadyInfo struct {
	PeerName   string
	MountPoint string
	RemoteOS   string
	RemoteRoot string
	Backend    string
	ReadOnly   bool
	Drives     []string
}

func computeMountSpaceUsage(roots FileRootsResponse, mapper *remotePathMapper) (total, free uint64, ok bool) {
	seen := make(map[string]bool)
	for _, r := range roots.Roots {
		if r.TotalBytes == 0 || seen[r.Path] {
			continue
		}
		if mapper != nil && mapper.isVirtualDriveRoot && r.IsVirtual {
			continue
		}
		if mapper != nil && !mapper.isVirtualDriveRoot && mapper.remoteOS == "windows" {
			if len(mapper.baseRemotePath) >= 2 && len(r.Path) >= 2 && !strings.EqualFold(mapper.baseRemotePath[:2], r.Path[:2]) {
				continue
			}
		}
		seen[r.Path] = true
		total += r.TotalBytes
		free += r.FreeBytes
	}
	return total, free, total > 0
}

func NewMountRuleID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "mnt-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("mnt-%d", time.Now().UnixNano())
}

func SanitizeMountDirName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "device"
	}
	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range s {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || r <= 0x20 || r == 0x7f {
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
			continue
		}
		b.WriteRune(r)
		lastDash = false
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" || out == "." || out == ".." {
		return "device"
	}
	return out
}

// DefaultMountPointForPeer returns the conventional local mountpoint path for a peer device.
func DefaultMountPointForPeer(peerName string) string {
	safe := SanitizeMountDirName(peerName)
	if os.Geteuid() == 0 {
		return filepath.Join("/mnt/ldq", safe)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, "ldq-mounts", safe)
	}
	return filepath.Join(os.TempDir(), "ldq-mounts", safe)
}

func NormalizeMountRule(r MountRule, peerName string) MountRule {
	return NormalizeMountRuleForOS(r, peerName, runtime.GOOS)
}

func NormalizeMountRuleForOS(r MountRule, peerName, goos string) MountRule {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		r.ID = NewMountRuleID()
	}
	r.Name = strings.TrimSpace(r.Name)
	r.RemotePath = strings.TrimSpace(r.RemotePath)
	r.MountPoint = strings.TrimSpace(r.MountPoint)
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		if r.MountPoint != "" {
			d := strings.TrimRight(r.MountPoint, `\/`)
			if len(d) == 1 && isASCIILetter(d[0]) {
				r.MountPoint = strings.ToUpper(d) + ":"
			} else if len(d) == 2 && isASCIILetter(d[0]) && d[1] == ':' {
				r.MountPoint = strings.ToUpper(d[:1]) + ":"
			}
		}
		return r
	}
	if r.MountPoint == "" {
		r.MountPoint = DefaultMountPointForPeer(peerName)
	}
	if abs, err := filepath.Abs(r.MountPoint); err == nil {
		r.MountPoint = filepath.Clean(abs)
	} else {
		r.MountPoint = filepath.Clean(r.MountPoint)
	}
	return r
}

func ValidateMountRule(r MountRule) error {
	return ValidateMountRuleForOS(r, runtime.GOOS)
}

func ValidateMountRuleForOS(r MountRule, goos string) error {
	mp := strings.TrimSpace(r.MountPoint)
	if strings.ContainsRune(mp, 0) {
		return errors.New("挂载目标不能包含空字符")
	}
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		if mp == "" {
			return nil
		}
		d := strings.TrimRight(mp, `\/`)
		if len(d) == 2 && isASCIILetter(d[0]) && d[1] == ':' {
			return nil
		}
		return fmt.Errorf("Windows 挂载目标请填写盘符（如 Z:），或留空自动选择空闲盘符；当前值: %q", r.MountPoint)
	}
	if mp == "" || mp == "/" || mp == "." {
		return fmt.Errorf("无效的挂载目录: %q", r.MountPoint)
	}
	return nil
}

// remotePathMapper translates between POSIX FUSE relative paths (e.g. "C/Users/foo")
// and native remote host paths (e.g. "C:\\Users\\foo" on Windows or "/home/foo" on Linux).
type remotePathMapper struct {
	remoteOS           string
	pathSep            string
	baseRemotePath     string
	isVirtualDriveRoot bool
}

func newRemotePathMapper(roots FileRootsResponse, explicitRemotePath string) *remotePathMapper {
	osName := strings.ToLower(strings.TrimSpace(roots.OS))
	sep := strings.TrimSpace(roots.PathSep)
	if sep == "" {
		if osName == "windows" {
			sep = `\`
		} else {
			sep = "/"
		}
	}
	m := &remotePathMapper{
		remoteOS: osName,
		pathSep:  sep,
	}

	raw := strings.TrimSpace(explicitRemotePath)
	if osName == "windows" {
		if raw == "" || raw == "/" || raw == `\` {
			m.isVirtualDriveRoot = true
			m.baseRemotePath = ""
			return m
		}
		m.baseRemotePath = normalizeRemoteWindowsPath(raw)
		if m.baseRemotePath == "" {
			m.isVirtualDriveRoot = true
		}
		return m
	}

	if raw == "" {
		if osName == "android" && strings.TrimSpace(roots.HomeDir) != "" {
			m.baseRemotePath = normalizeRemoteUnixPath(roots.HomeDir)
		} else {
			m.baseRemotePath = "/"
		}
		return m
	}
	m.baseRemotePath = normalizeRemoteUnixPath(raw)
	if m.baseRemotePath == "" {
		m.baseRemotePath = "/"
	}
	return m
}

func normalizeRemoteWindowsPath(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "/", `\`))
	if s == "" || s == `\` {
		return ""
	}
	// Strip leading slashes before a drive letter like "/C:/Users" -> "C:\Users"
	if len(s) >= 3 && s[0] == '\\' && isASCIILetter(s[1]) && s[2] == ':' {
		s = s[1:]
	}
	// Single drive letter like "C" or "c"
	if len(s) == 1 && isASCIILetter(s[0]) {
		return strings.ToUpper(s) + `:\`
	}
	if len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':' {
		drive := strings.ToUpper(s[:1])
		rest := strings.TrimLeft(s[2:], `\`)
		if rest == "" {
			return drive + `:\`
		}
		// Clean forward-slash normalized remainder then restore backslashes.
		cleaned := path.Clean("/" + strings.ReplaceAll(rest, `\`, "/"))
		cleaned = strings.TrimPrefix(cleaned, "/")
		if cleaned == "" || cleaned == "." {
			return drive + `:\`
		}
		return drive + `:\` + strings.ReplaceAll(cleaned, "/", `\`)
	}
	// Fallback clean preserving leading separator
	cleaned := path.Clean(strings.ReplaceAll(s, `\`, "/"))
	return strings.ReplaceAll(cleaned, "/", `\`)
}

func normalizeRemoteUnixPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return path.Clean(s)
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func splitRelPath(rel string) []string {
	trimmed := strings.Trim(strings.TrimSpace(rel), "/")
	if trimmed == "" || trimmed == "." {
		return nil
	}
	raw := strings.Split(trimmed, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "" || seg == "." {
			continue
		}
		out = append(out, seg)
	}
	return out
}

// MountRelToRemote converts a FUSE relative path (e.g. "", "C", "C/Users/foo") to a native remote path.
// Returns (remotePath, isVirtualRoot, valid).
func (m *remotePathMapper) MountRelToRemote(rel string) (string, bool, bool) {
	parts := splitRelPath(rel)
	for _, seg := range parts {
		if seg == ".." || strings.IndexByte(seg, 0) >= 0 {
			return "", false, false
		}
	}

	if m.remoteOS == "windows" {
		if m.isVirtualDriveRoot {
			if len(parts) == 0 {
				return "", true, true
			}
			drv := strings.TrimSuffix(parts[0], ":")
			if len(drv) != 1 || !isASCIILetter(drv[0]) {
				return "", false, false
			}
			driveRoot := strings.ToUpper(drv) + `:\`
			if len(parts) == 1 {
				return driveRoot, false, true
			}
			return driveRoot + strings.Join(parts[1:], `\`), false, true
		}
		if len(parts) == 0 {
			return m.baseRemotePath, false, true
		}
		base := strings.TrimRight(m.baseRemotePath, `\`)
		return base + `\` + strings.Join(parts, `\`), false, true
	}

	// Unix / macOS / Android
	if len(parts) == 0 {
		return m.baseRemotePath, false, true
	}
	if m.baseRemotePath == "/" {
		return "/" + strings.Join(parts, "/"), false, true
	}
	return strings.TrimRight(m.baseRemotePath, "/") + "/" + strings.Join(parts, "/"), false, true
}

// RemoteParentAndName splits a remote native path into (parentDir, baseName) suitable for file push/mkdir.
func (m *remotePathMapper) RemoteParentAndName(remotePath string) (string, string, bool) {
	p := strings.TrimSpace(remotePath)
	if p == "" {
		return "", "", false
	}
	if m.remoteOS == "windows" {
		norm := normalizeRemoteWindowsPath(p)
		if norm == "" || (len(norm) == 3 && norm[1] == ':' && norm[2] == '\\') {
			return "", "", false
		}
		idx := strings.LastIndexByte(norm, '\\')
		if idx < 0 || idx >= len(norm)-1 {
			return "", "", false
		}
		parent := norm[:idx]
		if len(parent) == 2 && parent[1] == ':' {
			parent += `\`
		}
		name := norm[idx+1:]
		if name == "" {
			return "", "", false
		}
		return parent, name, true
	}

	norm := normalizeRemoteUnixPath(p)
	if norm == "" || norm == "/" {
		return "", "", false
	}
	dir := path.Dir(norm)
	name := path.Base(norm)
	if name == "" || name == "." || name == "/" {
		return "", "", false
	}
	return dir, name, true
}

func (m *remotePathMapper) IsWindowsDriveRoot(remotePath string) bool {
	if m.remoteOS != "windows" {
		return false
	}
	norm := normalizeRemoteWindowsPath(remotePath)
	return len(norm) == 3 && isASCIILetter(norm[0]) && norm[1] == ':' && norm[2] == '\\'
}

func (m *remotePathMapper) DriveEntriesFromRoots(roots FileRootsResponse) []FileEntry {
	if !m.isVirtualDriveRoot {
		return nil
	}
	var out []FileEntry
	seen := make(map[string]bool)
	for _, r := range roots.Roots {
		if r.Kind != "drive" {
			continue
		}
		norm := normalizeRemoteWindowsPath(r.Path)
		if len(norm) < 2 || !isASCIILetter(norm[0]) || norm[1] != ':' {
			continue
		}
		letter := strings.ToUpper(norm[:1])
		if seen[letter] {
			continue
		}
		seen[letter] = true
		out = append(out, FileEntry{
			Name:       letter,
			Path:       letter + `:\`,
			IsDir:      true,
			IsDrive:    true,
			TotalBytes: r.TotalBytes,
			FreeBytes:  r.FreeBytes,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *remotePathMapper) DisplayRoot() string {
	if m.isVirtualDriveRoot {
		return "此电脑 (全部磁盘)"
	}
	return m.baseRemotePath
}

func hashMountRelToIno(rel string) uint64 {
	clean := strings.Trim(strings.TrimSpace(rel), "/")
	if clean == "" {
		return 1
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(clean))
	ino := h.Sum64()
	if ino < 2 {
		ino += 2
	}
	return ino
}

// mountDiskCache caches downloaded remote files on local disk with an LRU size budget
// and per-key singleflight deduplication so concurrent reads never download twice.
type mountDiskCache struct {
	dir      string
	maxBytes int64

	mu       sync.Mutex
	closed   bool
	entries  map[string]*mountDiskCacheEntry
	inflight map[string]*mountDiskCacheFlight
	curBytes int64
	accessSq uint64
}

type mountDiskCacheEntry struct {
	key        string
	remotePath string
	localPath  string
	size       int64
	modTimeMs  int64
	lastAccess uint64
	pins       int
}

type mountDiskCacheFlight struct {
	done  chan struct{}
	entry *mountDiskCacheEntry
	err   error
}

func newMountDiskCache(maxMiB int) (*mountDiskCache, error) {
	if maxMiB <= 0 {
		maxMiB = 256
	}
	dir, err := os.MkdirTemp("", "ldq-mount-cache-*")
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	return &mountDiskCache{
		dir:      dir,
		maxBytes: int64(maxMiB) * 1024 * 1024,
		entries:  make(map[string]*mountDiskCacheEntry),
		inflight: make(map[string]*mountDiskCacheFlight),
	}, nil
}

func (c *mountDiskCache) TempDir() string {
	if c == nil {
		return os.TempDir()
	}
	return c.dir
}

func (c *mountDiskCache) cacheKey(remotePath string, size, modTimeMs int64) string {
	return fmt.Sprintf("%s|%d|%d", remotePath, size, modTimeMs)
}

// Acquire returns a pinned local file path for remotePath, downloading via fetchFn on cache miss.
// Caller must invoke the returned release function when done reading.
func (c *mountDiskCache) Acquire(
	remotePath string,
	size, modTimeMs int64,
	fetchFn func(dst *os.File) (actualSize int64, actualModMs int64, err error),
) (localPath string, release func(), err error) {
	key := c.cacheKey(remotePath, size, modTimeMs)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return "", nil, errors.New("缓存已关闭")
	}
	if ent, ok := c.entries[key]; ok {
		if _, stErr := os.Stat(ent.localPath); stErr == nil {
			c.accessSq++
			ent.lastAccess = c.accessSq
			ent.pins++
			p := ent.localPath
			c.mu.Unlock()
			return p, func() { c.unpin(key) }, nil
		}
		c.curBytes -= ent.size
		if c.curBytes < 0 {
			c.curBytes = 0
		}
		delete(c.entries, key)
	}
	if fl, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		<-fl.done
		if fl.err != nil {
			return "", nil, fl.err
		}
		c.mu.Lock()
		if ent, ok := c.entries[key]; ok && !c.closed {
			c.accessSq++
			ent.lastAccess = c.accessSq
			ent.pins++
			p := ent.localPath
			c.mu.Unlock()
			return p, func() { c.unpin(key) }, nil
		}
		c.mu.Unlock()
		return "", nil, errors.New("缓存条目已被回收")
	}
	fl := &mountDiskCacheFlight{done: make(chan struct{})}
	c.inflight[key] = fl
	c.mu.Unlock()

	tmpFile, fErr := os.CreateTemp(c.dir, "blob-*")
	if fErr != nil {
		c.finishFlight(key, fl, nil, fErr)
		return "", nil, fErr
	}
	tmpPath := tmpFile.Name()
	actualSize, actualModMs, fetchErr := fetchFn(tmpFile)
	closeErr := tmpFile.Close()
	if fetchErr != nil {
		_ = os.Remove(tmpPath)
		c.finishFlight(key, fl, nil, fetchErr)
		return "", nil, fetchErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		c.finishFlight(key, fl, nil, closeErr)
		return "", nil, closeErr
	}

	c.mu.Lock()
	if c.closed {
		delete(c.inflight, key)
		fl.err = errors.New("缓存已关闭")
		close(fl.done)
		c.mu.Unlock()
		_ = os.Remove(tmpPath)
		return "", nil, fl.err
	}
	c.accessSq++
	ent := &mountDiskCacheEntry{
		key:        key,
		remotePath: remotePath,
		localPath:  tmpPath,
		size:       actualSize,
		modTimeMs:  actualModMs,
		lastAccess: c.accessSq,
		pins:       1,
	}
	c.entries[key] = ent
	c.curBytes += actualSize
	delete(c.inflight, key)
	fl.entry = ent
	close(fl.done)
	c.evictLocked()
	c.mu.Unlock()

	return tmpPath, func() { c.unpin(key) }, nil
}

func (c *mountDiskCache) finishFlight(key string, fl *mountDiskCacheFlight, ent *mountDiskCacheEntry, err error) {
	c.mu.Lock()
	delete(c.inflight, key)
	fl.entry = ent
	fl.err = err
	close(fl.done)
	c.mu.Unlock()
}

func (c *mountDiskCache) unpin(key string) {
	c.mu.Lock()
	if ent, ok := c.entries[key]; ok {
		if ent.pins > 0 {
			ent.pins--
		}
		if c.curBytes > c.maxBytes {
			c.evictLocked()
		}
	}
	c.mu.Unlock()
}

func (c *mountDiskCache) InvalidatePath(remotePath string) {
	if c == nil {
		return
	}
	var toRemove []string
	c.mu.Lock()
	for k, ent := range c.entries {
		if ent.remotePath == remotePath {
			if ent.pins == 0 {
				toRemove = append(toRemove, ent.localPath)
				c.curBytes -= ent.size
				delete(c.entries, k)
			} else {
				// Detach from lookup map so future readers fetch fresh data; temp file stays alive for pinned reader.
				c.curBytes -= ent.size
				delete(c.entries, k)
			}
		}
	}
	if c.curBytes < 0 {
		c.curBytes = 0
	}
	c.mu.Unlock()
	for _, p := range toRemove {
		_ = os.Remove(p)
	}
}

func (c *mountDiskCache) evictLocked() {
	if c.curBytes <= c.maxBytes {
		return
	}
	cands := make([]*mountDiskCacheEntry, 0, len(c.entries))
	for _, ent := range c.entries {
		if ent.pins == 0 {
			cands = append(cands, ent)
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].lastAccess < cands[j].lastAccess
	})
	for _, ent := range cands {
		if c.curBytes <= c.maxBytes {
			break
		}
		delete(c.entries, ent.key)
		c.curBytes -= ent.size
		_ = os.Remove(ent.localPath)
	}
	if c.curBytes < 0 {
		c.curBytes = 0
	}
}

func (c *mountDiskCache) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	dir := c.dir
	c.entries = nil
	c.curBytes = 0
	c.mu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

const DesktopMountsFileName = "desktop_mounts.json"

var desktopMountsFileMu sync.Mutex

func DesktopMountsFilePath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir()
	}
	return filepath.Join(dir, DesktopMountsFileName)
}

func loadDesktopMountsUnlocked(stateDir string) (map[string][]MountRule, error) {
	path := DesktopMountsFilePath(stateDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string][]MountRule{}, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string][]MountRule{}, nil
	}
	var out map[string][]MountRule
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析 desktop_mounts.json 失败: %w", err)
	}
	if out == nil {
		out = map[string][]MountRule{}
	}
	return out, nil
}

func saveDesktopMountsUnlocked(stateDir string, byPeer map[string][]MountRule) error {
	path := DesktopMountsFilePath(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	cleaned := make(map[string][]MountRule, len(byPeer))
	for peerID, rules := range byPeer {
		id := strings.TrimSpace(peerID)
		if id == "" || len(rules) == 0 {
			continue
		}
		cleaned[id] = append([]MountRule(nil), rules...)
	}
	blob, err := json.MarshalIndent(cleaned, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadDesktopMounts returns persisted mount rules for desktop profiles, keyed by profile ID.
func LoadDesktopMounts(stateDir string) (map[string][]MountRule, error) {
	desktopMountsFileMu.Lock()
	defer desktopMountsFileMu.Unlock()
	return loadDesktopMountsUnlocked(stateDir)
}

// SaveDesktopMountRules replaces persisted mount rules for a single desktop profile ID.
func SaveDesktopMountRules(stateDir, peerID string, rules []MountRule) error {
	id := strings.TrimSpace(peerID)
	if id == "" {
		return errors.New("设备 ID 不能为空")
	}
	desktopMountsFileMu.Lock()
	defer desktopMountsFileMu.Unlock()
	byPeer, err := loadDesktopMountsUnlocked(stateDir)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		delete(byPeer, id)
	} else {
		byPeer[id] = append([]MountRule(nil), rules...)
	}
	return saveDesktopMountsUnlocked(stateDir, byPeer)
}

// RemoveDesktopMountsForPeer deletes all persisted mount rules for a removed desktop profile.
func RemoveDesktopMountsForPeer(stateDir, peerID string) error {
	return SaveDesktopMountRules(stateDir, peerID, nil)
}

// LoadMountPeersForMode loads peers together with their saved mount rules for either
// headless mode (headless_peers.json) or desktop mode (client_profiles.json + desktop_mounts.json).
func LoadMountPeersForMode(stateDir string, headless bool) ([]HeadlessPeerProfile, error) {
	if headless {
		return LoadHeadlessPeers(stateDir)
	}
	peers, err := LoadDesktopClientPeers(stateDir)
	if err != nil {
		return nil, err
	}
	byPeer, err := LoadDesktopMounts(stateDir)
	if err != nil {
		return nil, err
	}
	for i := range peers {
		if rules, ok := byPeer[peers[i].ID]; ok {
			peers[i].Mounts = append([]MountRule(nil), rules...)
		}
	}
	return peers, nil
}

// MutateMountPeersForMode mutates persisted mount rules for headless mode (headless_peers.json)
// or desktop mode (desktop_mounts.json, never modifying client_profiles.json).
func MutateMountPeersForMode(
	stateDir string,
	headless bool,
	fn func([]HeadlessPeerProfile) ([]HeadlessPeerProfile, bool, error),
) ([]HeadlessPeerProfile, error) {
	if headless {
		return MutateHeadlessPeers(stateDir, fn)
	}
	desktopMountsFileMu.Lock()
	defer desktopMountsFileMu.Unlock()

	peers, err := LoadDesktopClientPeers(stateDir)
	if err != nil {
		return nil, err
	}
	byPeer, err := loadDesktopMountsUnlocked(stateDir)
	if err != nil {
		return nil, err
	}
	for i := range peers {
		if rules, ok := byPeer[peers[i].ID]; ok {
			peers[i].Mounts = append([]MountRule(nil), rules...)
		}
	}
	nextPeers, changed, fErr := fn(peers)
	if fErr != nil {
		return nil, fErr
	}
	if !changed {
		return nextPeers, nil
	}
	nextByPeer := make(map[string][]MountRule, len(nextPeers))
	for _, p := range nextPeers {
		if len(p.Mounts) > 0 {
			nextByPeer[p.ID] = append([]MountRule(nil), p.Mounts...)
		}
	}
	if err := saveDesktopMountsUnlocked(stateDir, nextByPeer); err != nil {
		return nil, err
	}
	return nextPeers, nil
}

func ResolveSavedMountRule(peers []HeadlessPeerProfile, peerSel, sel string) (peerIdx int, ruleIdx int, err error) {
	return resolveSavedMountRule(peers, peerSel, sel)
}

func resolveSavedMountRule(peers []HeadlessPeerProfile, peerSel, sel string) (peerIdx int, ruleIdx int, err error) {
	cleanSel := strings.TrimSpace(sel)
	cleanPeer := strings.TrimSpace(peerSel)

	candPeers := make([]int, 0, len(peers))
	if cleanPeer != "" {
		_, idx, pErr := ResolveHeadlessPeer(peers, cleanPeer)
		if pErr != nil {
			return -1, -1, pErr
		}
		candPeers = append(candPeers, idx)
	} else {
		for i := range peers {
			candPeers = append(candPeers, i)
		}
	}

	type flatRef struct{ pi, ri int }
	var flat []flatRef
	for _, pi := range candPeers {
		for ri := range peers[pi].Mounts {
			flat = append(flat, flatRef{pi: pi, ri: ri})
		}
	}
	if len(flat) == 0 {
		return -1, -1, errors.New("当前没有已保存的远程挂载规则")
	}
	// Match HeadlessMountManager.Statuses() display order so 1-based index always aligns with `mount list`.
	sort.Slice(flat, func(i, j int) bool {
		pi, pj := peers[flat[i].pi], peers[flat[j].pi]
		if pi.Name != pj.Name {
			return pi.Name < pj.Name
		}
		return pi.Mounts[flat[i].ri].MountPoint < pj.Mounts[flat[j].ri].MountPoint
	})

	if cleanSel == "" {
		if len(flat) == 1 {
			return flat[0].pi, flat[0].ri, nil
		}
		return -1, -1, errors.New("匹配到多条挂载规则，请指定挂载 ID、挂载目录或序号")
	}

	// 1-based numeric index across candidate mount rules.
	var num int
	if _, sErr := fmt.Sscanf(cleanSel, "%d", &num); sErr == nil && fmt.Sprintf("%d", num) == cleanSel {
		if num >= 1 && num <= len(flat) {
			return flat[num-1].pi, flat[num-1].ri, nil
		}
	}

	cleanMP := filepath.Clean(cleanSel)
	// Tier 1: exact match on rule ID, full mountpoint, or custom rule name.
	for _, ref := range flat {
		r := peers[ref.pi].Mounts[ref.ri]
		if strings.EqualFold(r.ID, cleanSel) || r.MountPoint == cleanSel || r.MountPoint == cleanMP ||
			(r.Name != "" && strings.EqualFold(r.Name, cleanSel)) {
			return ref.pi, ref.ri, nil
		}
	}

	// Tier 2: exact match on peer name, peer ID, or mountpoint directory basename.
	var tier2 []flatRef
	for _, ref := range flat {
		p := peers[ref.pi]
		r := p.Mounts[ref.ri]
		if strings.EqualFold(strings.TrimSpace(p.Name), cleanSel) ||
			strings.EqualFold(strings.TrimSpace(p.ID), cleanSel) ||
			strings.EqualFold(filepath.Base(r.MountPoint), cleanSel) {
			tier2 = append(tier2, ref)
		}
	}
	if len(tier2) == 1 {
		return tier2[0].pi, tier2[0].ri, nil
	}
	if len(tier2) > 1 {
		return -1, -1, fmt.Errorf("选择条件 %q 匹配到 %d 条挂载规则，请指定精确的挂载 ID 或挂载目录", cleanSel, len(tier2))
	}

	// Tier 3: prefix match on rule ID, peer name, mountpoint basename, or 6+ hex peer fingerprint.
	lower := strings.ToLower(cleanSel)
	normHex := NormalizeFingerprint(cleanSel)
	var tier3 []flatRef
	for _, ref := range flat {
		p := peers[ref.pi]
		r := p.Mounts[ref.ri]
		if strings.HasPrefix(strings.ToLower(r.ID), lower) ||
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.Name)), lower) ||
			strings.HasPrefix(strings.ToLower(filepath.Base(r.MountPoint)), lower) ||
			(len(normHex) >= 6 && strings.HasPrefix(NormalizeFingerprint(p.PeerCertFingerprint), normHex)) {
			tier3 = append(tier3, ref)
		}
	}
	if len(tier3) == 1 {
		return tier3[0].pi, tier3[0].ri, nil
	}
	if len(tier3) > 1 {
		return -1, -1, fmt.Errorf("选择条件 %q 匹配到 %d 条挂载规则，请指定精确的挂载 ID 或挂载目录", cleanSel, len(tier3))
	}
	return -1, -1, fmt.Errorf("未找到匹配的远程挂载规则: %q", cleanSel)
}
