//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	swShowNormal            = 1
	seErrNoAssoc            = 31
	errWindowsNoAssociation = syscall.Errno(1155)
	editableTextProbeLimit  = 8192
	editableTextMaxAutoSize = 5 * 1024 * 1024

	remoteEditPollInterval   = 800 * time.Millisecond
	remoteEditSettleDuration = 600 * time.Millisecond
	remoteEditMaxWatched     = 32
	remoteEditMaxIdleAge     = 6 * time.Hour
	remoteCacheMaxStaleAge   = 24 * time.Hour
)

type OpenRemoteFileResult struct {
	LocalPath    string `json:"localPath"`
	RemotePath   string `json:"remotePath"`
	FileName     string `json:"fileName"`
	AutoSyncText bool   `json:"autoSyncText"`
}

type RemoteFileSyncEvent struct {
	PeerID     string `json:"peerId"`
	RemotePath string `json:"remotePath"`
	RemoteDir  string `json:"remoteDir"`
	FileName   string `json:"fileName"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
}

var nonEditableBinaryExts = map[string]struct{}{
	".exe": {}, ".dll": {}, ".sys": {}, ".msi": {}, ".apk": {}, ".aab": {}, ".so": {},
	".lib": {}, ".obj": {}, ".pdb": {}, ".class": {}, ".jar": {}, ".dex": {}, ".zip": {},
	".rar": {}, ".7z": {}, ".tar": {}, ".gz": {}, ".bz2": {}, ".xz": {}, ".zst": {},
	".iso": {}, ".img": {}, ".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".webp": {},
	".bmp": {}, ".ico": {}, ".heic": {}, ".raw": {}, ".tif": {}, ".tiff": {}, ".psd": {},
	".mp3": {}, ".wav": {}, ".flac": {}, ".aac": {}, ".ogg": {}, ".m4a": {}, ".mp4": {},
	".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {}, ".flv": {}, ".webm": {}, ".ts": {},
	".pdf": {}, ".doc": {}, ".docx": {}, ".xls": {}, ".xlsx": {}, ".ppt": {}, ".pptx": {},
	".db": {}, ".sqlite": {}, ".sqlite3": {}, ".bin": {}, ".dat": {}, ".woff": {}, ".woff2": {},
	".ttf": {}, ".otf": {}, ".eot": {}, ".lnk": {}, ".url": {}, ".cur": {}, ".ani": {},
}

var editableTextExts = map[string]struct{}{
	".txt": {}, ".md": {}, ".markdown": {}, ".log": {}, ".json": {}, ".jsonc": {}, ".json5": {},
	".yaml": {}, ".yml": {}, ".toml": {}, ".ini": {}, ".cfg": {}, ".conf": {}, ".cnf": {},
	".env": {}, ".properties": {}, ".xml": {}, ".xaml": {}, ".plist": {}, ".svg": {},
	".html": {}, ".htm": {}, ".css": {}, ".scss": {}, ".less": {}, ".js": {}, ".mjs": {},
	".cjs": {}, ".ts": {}, ".mts": {}, ".tsx": {}, ".jsx": {}, ".vue": {}, ".svelte": {},
	".go": {}, ".mod": {}, ".sum": {}, ".py": {}, ".pyw": {}, ".kt": {}, ".kts": {},
	".java": {}, ".c": {}, ".h": {}, ".cc": {}, ".cpp": {}, ".cxx": {}, ".hpp": {}, ".hxx": {},
	".cs": {}, ".rs": {}, ".rb": {}, ".php": {}, ".lua": {}, ".sh": {}, ".bash": {},
	".zsh": {}, ".fish": {}, ".ps1": {}, ".psm1": {}, ".psd1": {}, ".bat": {}, ".cmd": {},
	".sql": {}, ".csv": {}, ".tsv": {}, ".reg": {}, ".diff": {}, ".patch": {},
	".gitignore": {}, ".gitattributes": {}, ".editorconfig": {}, ".dockerignore": {},
	".gradle": {}, ".cmake": {}, ".mk": {}, ".makefile": {}, ".proto": {}, ".graphql": {},
	".gql": {}, ".srt": {}, ".ass": {}, ".vtt": {},
}

func openPathWithWindowsShell(targetPath string) error {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" {
		return errors.New("文件路径为空")
	}
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(clean)
	if err != nil {
		return err
	}
	dir := filepath.Dir(clean)
	var dirPtr *uint16
	if dir != "" && dir != "." {
		dirPtr, _ = syscall.UTF16PtrFromString(dir)
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		uintptr(unsafe.Pointer(dirPtr)),
		swShowNormal,
	)
	if r1 > 32 {
		return nil
	}
	if r1 == seErrNoAssoc || errors.Is(callErr, errWindowsNoAssociation) {
		cmd := exec.Command("rundll32.exe", "shell32.dll,OpenAs_RunDLL", clean)
		if startErr := cmd.Start(); startErr != nil {
			return fmt.Errorf("打开系统“打开方式”对话框失败: %w", startErr)
		}
		return nil
	}
	if callErr != nil && callErr != syscall.Errno(0) {
		return fmt.Errorf("调用系统打开文件失败: %w", callErr)
	}
	return fmt.Errorf("调用系统打开文件失败 (code=%d)", r1)
}

func isEditableTextFile(localPath, fileName string) bool {
	name := strings.TrimSpace(fileName)
	if name == "" {
		name = filepath.Base(localPath)
	}
	ext := strings.ToLower(filepath.Ext(name))
	if _, isBin := nonEditableBinaryExts[ext]; isBin {
		return false
	}
	if _, isTxt := editableTextExts[ext]; isTxt {
		return true
	}
	lowerName := strings.ToLower(name)
	switch lowerName {
	case "readme", "license", "makefile", "dockerfile", "cmakelists.txt", ".env", ".gitignore", ".editorconfig":
		return true
	}

	st, err := os.Stat(localPath)
	if err != nil || st.IsDir() || st.Size() > editableTextMaxAutoSize {
		return false
	}
	if st.Size() == 0 {
		return true
	}
	f, err := os.Open(localPath)
	if err != nil {
		return false
	}
	defer f.Close()

	var buf [editableTextProbeLimit]byte
	n, rErr := io.ReadFull(f, buf[:])
	if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
		return false
	}
	sample := buf[:n]
	if len(sample) == 0 {
		return true
	}
	if len(sample) >= 2 && ((sample[0] == 0xFF && sample[1] == 0xFE) || (sample[0] == 0xFE && sample[1] == 0xFF)) {
		return true
	}
	for _, b := range sample {
		if b == 0 {
			return false
		}
	}
	if n == len(buf) {
		sample = trimTrailingIncompleteUTF8(sample)
	}
	return utf8.Valid(sample)
}

func trimTrailingIncompleteUTF8(b []byte) []byte {
	n := len(b)
	if n == 0 {
		return b
	}
	limit := 3
	if n < limit {
		limit = n
	}
	for cut := 1; cut <= limit; cut++ {
		if utf8.Valid(b[:n-cut]) {
			return b[:n-cut]
		}
	}
	return b
}

func remoteParentDir(remotePath string) string {
	trimmed := strings.TrimSpace(remotePath)
	if trimmed == "" {
		return ""
	}
	isWin := (len(trimmed) >= 2 && trimmed[1] == ':') || strings.Contains(trimmed, `\`)
	if isWin {
		norm := strings.ReplaceAll(trimmed, "/", `\`)
		for len(norm) > 3 && strings.HasSuffix(norm, `\`) {
			norm = strings.TrimSuffix(norm, `\`)
		}
		idx := strings.LastIndexByte(norm, '\\')
		if idx < 0 {
			return ""
		}
		if idx == 2 && len(norm) >= 2 && norm[1] == ':' {
			return norm[:3]
		}
		return norm[:idx]
	}

	norm := strings.TrimRight(trimmed, "/")
	if norm == "" {
		return "/"
	}
	idx := strings.LastIndexByte(norm, '/')
	if idx < 0 {
		return "/"
	}
	if idx == 0 {
		return "/"
	}
	return norm[:idx]
}

func remoteBaseName(remotePath string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(remotePath), `/\`)
	if trimmed == "" {
		return "file"
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

func remoteFileCacheDir(cacheRoot, peerID, remotePath string) string {
	safePeer := sanitizeCacheSegment(peerID)
	sum := sha256.Sum256([]byte(peerID + "\x00" + remotePath))
	slot := hex.EncodeToString(sum[:8])
	return filepath.Join(cacheRoot, safePeer, slot)
}

func sanitizeCacheSegment(raw string) string {
	if raw == "" {
		return "peer"
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "peer"
	}
	if b.Len() > 32 {
		return b.String()[:32]
	}
	return b.String()
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type remoteFileWatchEntry struct {
	key            string
	peerID         string
	remotePath     string
	remoteDir      string
	fileName       string
	localPath      string
	lastSyncedHash string
	lastFailedHash string
	lastModNano    int64
	lastSize       int64
	pendingModNano int64
	pendingSize    int64
	pendingSince   time.Time
	lastActivity   time.Time
	paused         bool
	syncing        bool
}

type RemoteFileUploadFunc func(ctx context.Context, peerID, localPath, remoteDir string) error

type remoteFileEditManager struct {
	cacheRoot      string
	pollInterval   time.Duration
	settleDuration time.Duration
	uploadFn       RemoteFileUploadFunc
	eventFn        func(RemoteFileSyncEvent)

	mu        sync.Mutex
	watches   map[string]*remoteFileWatchEntry
	started   bool
	quit      chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newRemoteFileEditManager(cacheRoot string, uploadFn RemoteFileUploadFunc, eventFn func(RemoteFileSyncEvent)) *remoteFileEditManager {
	if strings.TrimSpace(cacheRoot) == "" {
		cacheRoot = filepath.Join(os.TempDir(), "ldq-remote-file-cache")
	}
	m := &remoteFileEditManager{
		cacheRoot:      cacheRoot,
		pollInterval:   remoteEditPollInterval,
		settleDuration: remoteEditSettleDuration,
		uploadFn:       uploadFn,
		eventFn:        eventFn,
		watches:        make(map[string]*remoteFileWatchEntry),
		quit:           make(chan struct{}),
	}
	go m.cleanupStaleCacheDirs()
	return m
}

func (m *remoteFileEditManager) ensureLoopLocked() {
	if m.started {
		return
	}
	m.started = true
	m.wg.Add(1)
	go m.loop()
}

func (m *remoteFileEditManager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		close(m.quit)
	})
	m.wg.Wait()
}

func (m *remoteFileEditManager) loop() {
	defer m.wg.Done()
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.quit:
			return
		case <-ticker.C:
			m.pollOnce(time.Now())
		}
	}
}

func watchKey(peerID, remotePath string) string {
	return peerID + "\x00" + remotePath
}

func (m *remoteFileEditManager) SetPaused(peerID, remotePath string, paused bool) {
	if m == nil {
		return
	}
	k := watchKey(peerID, remotePath)
	m.mu.Lock()
	if ent, ok := m.watches[k]; ok {
		ent.paused = paused
		if !paused {
			ent.pendingSince = time.Time{}
		}
	}
	m.mu.Unlock()
}

func (m *remoteFileEditManager) Track(peerID, remotePath, localPath, initialHash string, modNano, size int64) {
	if m == nil {
		return
	}
	now := time.Now()
	k := watchKey(peerID, remotePath)
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.watches) >= remoteEditMaxWatched {
		if _, exists := m.watches[k]; !exists {
			var oldestKey string
			var oldestTime time.Time
			for ek, ev := range m.watches {
				if oldestKey == "" || ev.lastActivity.Before(oldestTime) {
					oldestKey = ek
					oldestTime = ev.lastActivity
				}
			}
			if oldestKey != "" {
				delete(m.watches, oldestKey)
			}
		}
	}

	m.watches[k] = &remoteFileWatchEntry{
		key:            k,
		peerID:         peerID,
		remotePath:     remotePath,
		remoteDir:      remoteParentDir(remotePath),
		fileName:       remoteBaseName(remotePath),
		localPath:      localPath,
		lastSyncedHash: initialHash,
		lastModNano:    modNano,
		lastSize:       size,
		lastActivity:   now,
	}
	m.ensureLoopLocked()
}

func (m *remoteFileEditManager) pollOnce(now time.Time) {
	type uploadJob struct {
		entry   *remoteFileWatchEntry
		modNano int64
		size    int64
	}
	var jobs []uploadJob

	m.mu.Lock()
	for key, ent := range m.watches {
		if now.Sub(ent.lastActivity) > remoteEditMaxIdleAge && !ent.syncing {
			delete(m.watches, key)
			continue
		}
		if ent.paused || ent.syncing {
			continue
		}
		st, err := os.Stat(ent.localPath)
		if err != nil || st.IsDir() {
			// Editors like VS Code/Notepad++ often save via temp rename; hold briefly instead of resetting.
			if !ent.pendingSince.IsZero() && now.Sub(ent.pendingSince) > 5*time.Second {
				ent.pendingSince = time.Time{}
			}
			continue
		}
		modNano := st.ModTime().UnixNano()
		size := st.Size()
		if modNano == ent.lastModNano && size == ent.lastSize {
			ent.pendingSince = time.Time{}
			continue
		}
		if ent.pendingSince.IsZero() || modNano != ent.pendingModNano || size != ent.pendingSize {
			ent.pendingModNano = modNano
			ent.pendingSize = size
			ent.pendingSince = now
			continue
		}
		if now.Sub(ent.pendingSince) >= m.settleDuration {
			ent.syncing = true
			jobs = append(jobs, uploadJob{entry: ent, modNano: modNano, size: size})
		}
	}
	m.mu.Unlock()

	for _, job := range jobs {
		j := job
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.syncEntry(j.entry, j.modNano, j.size)
		}()
	}
}

func (m *remoteFileEditManager) syncEntry(ent *remoteFileWatchEntry, modNano, size int64) {
	hash, err := computeFileSHA256(ent.localPath)
	if err != nil {
		m.mu.Lock()
		ent.syncing = false
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	if hash == ent.lastSyncedHash {
		ent.lastModNano = modNano
		ent.lastSize = size
		ent.pendingSince = time.Time{}
		ent.lastActivity = time.Now()
		ent.syncing = false
		m.mu.Unlock()
		return
	}
	if hash == ent.lastFailedHash {
		ent.lastModNano = modNano
		ent.lastSize = size
		ent.pendingSince = time.Time{}
		ent.syncing = false
		m.mu.Unlock()
		return
	}
	peerID := ent.peerID
	remotePath := ent.remotePath
	remoteDir := ent.remoteDir
	fileName := ent.fileName
	localPath := ent.localPath
	uploadFn := m.uploadFn
	eventFn := m.eventFn
	m.mu.Unlock()

	var syncErr error
	if uploadFn == nil {
		syncErr = errors.New("upload handler not configured")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		syncErr = uploadFn(ctx, peerID, localPath, remoteDir)
	}

	m.mu.Lock()
	ent.lastModNano = modNano
	ent.lastSize = size
	ent.pendingSince = time.Time{}
	ent.lastActivity = time.Now()
	ent.syncing = false
	if syncErr == nil {
		ent.lastSyncedHash = hash
		ent.lastFailedHash = ""
	} else {
		ent.lastFailedHash = hash
	}
	m.mu.Unlock()

	if eventFn != nil {
		ev := RemoteFileSyncEvent{
			PeerID:     peerID,
			RemotePath: remotePath,
			RemoteDir:  remoteDir,
			FileName:   fileName,
			OK:         syncErr == nil,
		}
		if syncErr != nil {
			ev.Error = syncErr.Error()
		}
		eventFn(ev)
	}
}

func (m *remoteFileEditManager) cleanupStaleCacheDirs() {
	if m == nil || strings.TrimSpace(m.cacheRoot) == "" {
		return
	}
	peerDirs, err := os.ReadDir(m.cacheRoot)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-remoteCacheMaxStaleAge)
	for _, peerDir := range peerDirs {
		if !peerDir.IsDir() {
			continue
		}
		peerPath := filepath.Join(m.cacheRoot, peerDir.Name())
		slots, sErr := os.ReadDir(peerPath)
		if sErr != nil {
			continue
		}
		for _, slot := range slots {
			slotPath := filepath.Join(peerPath, slot.Name())
			info, iErr := slot.Info()
			if iErr != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				_ = os.RemoveAll(slotPath)
			}
		}
		if rem, rErr := os.ReadDir(peerPath); rErr == nil && len(rem) == 0 {
			_ = os.Remove(peerPath)
		}
	}
}

func (a *App) ensureRemoteFileEditManager() *remoteFileEditManager {
	if a == nil {
		return nil
	}
	a.fileHelperMu.Lock()
	defer a.fileHelperMu.Unlock()
	if a.remoteFileEdits == nil {
		a.remoteFileEdits = newRemoteFileEditManager(
			"",
			func(ctx context.Context, peerID, localPath, remoteDir string) error {
				task, err := a.StartFileUpload(peerID, []string{localPath}, remoteDir, tunnel.FileConflictOverwrite)
				if err != nil {
					return err
				}
				_, waitErr := a.waitForFileTransferTask(ctx, task.ID)
				return waitErr
			},
			func(ev RemoteFileSyncEvent) {
				if a.ctx != nil {
					runtime.EventsEmit(a.ctx, "file_remote_synced", ev)
				}
			},
		)
	}
	return a.remoteFileEdits
}

func (a *App) waitForFileTransferTask(ctx context.Context, taskID string) (tunnel.FileTransferTask, error) {
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	missingStreak := 0
	for {
		var found *tunnel.FileTransferTask
		for _, item := range a.ListFileTransfers() {
			if item.ID == taskID {
				copyItem := item
				found = &copyItem
				break
			}
		}
		if found != nil {
			missingStreak = 0
			switch found.Status {
			case "done":
				return *found, nil
			case "failed", "canceled":
				msg := strings.TrimSpace(found.Error)
				if msg == "" {
					if found.Status == "canceled" {
						msg = "传输已取消"
					} else {
						msg = "传输失败"
					}
				}
				return *found, errors.New(msg)
			}
		} else {
			missingStreak++
			if missingStreak > 15 {
				return tunnel.FileTransferTask{}, errors.New("传输任务状态不可用")
			}
		}
		select {
		case <-ctx.Done():
			return tunnel.FileTransferTask{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *App) OpenLocalFile(filePath string) error {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return errors.New("无效的本地文件路径")
	}
	st, err := os.Stat(clean)
	if err != nil {
		return fmt.Errorf("无法访问文件: %w", err)
	}
	if st.IsDir() {
		return errors.New("请双击目录进入，无法以文件方式打开文件夹")
	}
	return openPathWithWindowsShell(clean)
}

func (a *App) OpenRemoteFile(peerID, remotePath string) (OpenRemoteFileResult, error) {
	cleanRemote := strings.TrimSpace(remotePath)
	if cleanRemote == "" {
		return OpenRemoteFileResult{}, errors.New("远程文件路径为空")
	}
	mgr := a.ensureRemoteFileEditManager()
	slotDir := remoteFileCacheDir(mgr.cacheRoot, peerID, cleanRemote)
	if mkErr := os.MkdirAll(slotDir, 0755); mkErr != nil {
		return OpenRemoteFileResult{}, fmt.Errorf("创建本地缓存目录失败: %w", mkErr)
	}

	mgr.SetPaused(peerID, cleanRemote, true)
	resumeOnErr := true
	defer func() {
		if resumeOnErr {
			mgr.SetPaused(peerID, cleanRemote, false)
		}
	}()

	task, err := a.StartFileDownload(peerID, []string{cleanRemote}, slotDir, tunnel.FileConflictOverwrite)
	if err != nil {
		return OpenRemoteFileResult{}, err
	}

	dlCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	finished, err := a.waitForFileTransferTask(dlCtx, task.ID)
	if err != nil {
		return OpenRemoteFileResult{}, err
	}

	localPath := ""
	if len(finished.FinishedPaths) > 0 {
		localPath = finished.FinishedPaths[0]
	}
	fileName := remoteBaseName(cleanRemote)
	if localPath == "" {
		localPath = filepath.Join(slotDir, fileName)
	}
	st, statErr := os.Stat(localPath)
	if statErr != nil || st.IsDir() {
		return OpenRemoteFileResult{}, fmt.Errorf("缓存文件不存在或不可读: %s", localPath)
	}

	autoSync := isEditableTextFile(localPath, fileName)
	if autoSync {
		initHash, hErr := computeFileSHA256(localPath)
		if hErr == nil {
			mgr.Track(peerID, cleanRemote, localPath, initHash, st.ModTime().UnixNano(), st.Size())
			resumeOnErr = false
		}
	}

	if openErr := openPathWithWindowsShell(localPath); openErr != nil {
		return OpenRemoteFileResult{}, openErr
	}

	return OpenRemoteFileResult{
		LocalPath:    localPath,
		RemotePath:   cleanRemote,
		FileName:     fileName,
		AutoSyncText: autoSync,
	}, nil
}
