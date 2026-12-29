package tunnel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	FileConflictRename    = "rename"
	FileConflictOverwrite = "overwrite"
	FileConflictSkip      = "skip"

	fileCtrlReqMsg  byte = 1
	fileCtrlRespMsg byte = 2

	fileDataModePush byte = 1
	fileDataModePull byte = 2

	fileDataPushHdrMsg    byte = 1
	fileDataPushAckMsg    byte = 2
	fileDataPushCommitMsg byte = 3
	fileDataPullHdrMsg    byte = 4
	fileDataPullAckMsg    byte = 5

	fileTransferMaxWalkEntries   = 50000
	fileTransferChunkBytes       = 64 * 1024
	fileTransferMaxConcurrent    = 2
	fileTransferMaxHistoryTasks  = 80
	fileTransferRPCTimeout       = 35 * time.Second
	fileTransferDefaultOpenWait  = 8 * time.Second
)

var (
	ErrFileTransferUnsupported = errors.New("对端版本暂不支持文件传输")
	ErrFilePermissionDenied    = errors.New("文件访问权限不足")
)

func IsFileTransferUnsupported(err error) bool {
	return errors.Is(err, ErrFileTransferUnsupported)
}

func IsFilePermissionDenied(err error) bool {
	return errors.Is(err, ErrFilePermissionDenied)
}

type FileRoot struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"` // "shortcut" | "drive"
	TotalBytes uint64 `json:"totalBytes,omitempty"`
	FreeBytes  uint64 `json:"freeBytes,omitempty"`
	IsVirtual  bool   `json:"isVirtual,omitempty"` // network/FUSE/rclone/WebDAV drive excluded from host total
}

type FileEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	IsDrive    bool   `json:"isDrive,omitempty"`
	IsVirtual  bool   `json:"isVirtual,omitempty"`
	Size       int64  `json:"size"`
	ModTimeMs  int64  `json:"modTimeMs,omitempty"`
	Hidden     bool   `json:"hidden,omitempty"`
	ReadOnly   bool   `json:"readOnly,omitempty"`
	TotalBytes uint64 `json:"totalBytes,omitempty"`
	FreeBytes  uint64 `json:"freeBytes,omitempty"`
}

type FileRootsResponse struct {
	OS               string     `json:"os"`
	PathSep          string     `json:"pathSep"`
	HomeDir          string     `json:"homeDir"`
	DefaultDropDir   string     `json:"defaultDropDir"`
	PermissionDenied bool       `json:"permissionDenied,omitempty"`
	PermissionHint   string     `json:"permissionHint,omitempty"`
	Roots            []FileRoot `json:"roots"`
}

type FileListResponse struct {
	CurrentPath      string      `json:"currentPath"`
	ParentPath       string      `json:"parentPath"`
	PathSep          string      `json:"pathSep"`
	PermissionDenied bool        `json:"permissionDenied,omitempty"`
	PermissionHint   string      `json:"permissionHint,omitempty"`
	Entries          []FileEntry `json:"entries"`
}

type FilePeerSummary struct {
	PeerID           string `json:"peerId"`
	Mode             string `json:"mode"` // "controlling" | "controlled"
	Name             string `json:"name"`
	Fingerprint      string `json:"fingerprint,omitempty"`
	ShortFingerprint string `json:"shortFingerprint,omitempty"`
	DeviceType       string `json:"deviceType,omitempty"`
	ConnectedAtMs    int64  `json:"connectedAtMs,omitempty"`
	Unsupported      bool   `json:"unsupported,omitempty"`
}

type FileTransferTask struct {
	ID               string   `json:"id"`
	PeerID           string   `json:"peerId"`
	PeerName         string   `json:"peerName,omitempty"`
	Direction        string   `json:"direction"` // "upload" | "download"
	DisplayName      string   `json:"displayName"`
	SourcePaths      []string `json:"sourcePaths"`
	DestDir          string   `json:"destDir"`
	ConflictPolicy   string   `json:"conflictPolicy"`
	Status           string   `json:"status"` // "queued" | "running" | "done" | "failed" | "canceled"
	TotalFiles       int      `json:"totalFiles"`
	DoneFiles        int      `json:"doneFiles"`
	SkippedFiles     int      `json:"skippedFiles,omitempty"`
	TotalBytes       int64    `json:"totalBytes"`
	TransferredBytes int64    `json:"transferredBytes"`
	SpeedBytesPerSec int64    `json:"speedBytesPerSec"`
	CurrentFile      string   `json:"currentFile,omitempty"`
	FinishedPaths    []string `json:"finishedPaths,omitempty"`
	Error            string   `json:"error,omitempty"`
	PermissionDenied bool     `json:"permissionDenied,omitempty"`
	CreatedAtMs      int64    `json:"createdAtMs"`
	UpdatedAtMs      int64    `json:"updatedAtMs"`
}

type FilePipeRequest struct {
	PeerID            string   `json:"peerId,omitempty"`
	Path              string   `json:"path,omitempty"`
	ParentPath        string   `json:"parentPath,omitempty"`
	Name              string   `json:"name,omitempty"`
	NewName           string   `json:"newName,omitempty"`
	Paths             []string `json:"paths,omitempty"`
	DestDir           string   `json:"destDir,omitempty"`
	ShowHidden        bool     `json:"showHidden,omitempty"`
	ConflictPolicy    string   `json:"conflictPolicy,omitempty"`
	TaskID            string   `json:"taskId,omitempty"`
	SourceBridgeAddr  string   `json:"sourceBridgeAddr,omitempty"`
	SourceBridgeToken string   `json:"sourceBridgeToken,omitempty"`
}

type FilePipeResponse struct {
	Peers            []FilePeerSummary  `json:"peers,omitempty"`
	Roots            *FileRootsResponse `json:"roots,omitempty"`
	List             *FileListResponse  `json:"list,omitempty"`
	Entry            *FileEntry         `json:"entry,omitempty"`
	Deleted          int                `json:"deleted,omitempty"`
	Task             *FileTransferTask  `json:"task,omitempty"`
	Tasks            []FileTransferTask `json:"tasks,omitempty"`
	Unsupported      bool               `json:"unsupported,omitempty"`
	PermissionDenied bool               `json:"permissionDenied,omitempty"`
	PermissionHint   string             `json:"permissionHint,omitempty"`
}

type fileWalkItem struct {
	RelPath    string `json:"relPath"`
	SourcePath string `json:"sourcePath"`
	Size       int64  `json:"size"`
	ModTimeMs  int64  `json:"modTimeMs,omitempty"`
	IsDir      bool   `json:"isDir,omitempty"`
}

type fileWalkResult struct {
	Items      []fileWalkItem `json:"items"`
	TotalFiles int            `json:"totalFiles"`
	TotalBytes int64          `json:"totalBytes"`
}

type fileCtrlRequest struct {
	Op         string   `json:"op"`
	Path       string   `json:"path,omitempty"`
	ParentPath string   `json:"parentPath,omitempty"`
	DestPath   string   `json:"destPath,omitempty"`
	Name       string   `json:"name,omitempty"`
	NewName    string   `json:"newName,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	ShowHidden bool     `json:"showHidden,omitempty"`
	Overwrite  bool     `json:"overwrite,omitempty"`
	Size       int64    `json:"size,omitempty"`
}

type fileCtrlResponse struct {
	OK               bool               `json:"ok"`
	Error            string             `json:"error,omitempty"`
	PermissionDenied bool               `json:"permissionDenied,omitempty"`
	PermissionHint   string             `json:"permissionHint,omitempty"`
	Roots            *FileRootsResponse `json:"roots,omitempty"`
	List             *FileListResponse  `json:"list,omitempty"`
	Entry            *FileEntry         `json:"entry,omitempty"`
	Deleted          int                `json:"deleted,omitempty"`
	Walk             *fileWalkResult    `json:"walk,omitempty"`
}

type filePushHeader struct {
	TransferID     string `json:"transferId"`
	DestDir        string `json:"destDir"`
	RelPath        string `json:"relPath"`
	Size           int64  `json:"size"`
	ModTimeMs      int64  `json:"modTimeMs,omitempty"`
	IsDir          bool   `json:"isDir,omitempty"`
	ConflictPolicy string `json:"conflictPolicy,omitempty"`
}

type filePushAck struct {
	OK               bool   `json:"ok"`
	Skipped          bool   `json:"skipped,omitempty"`
	FinalPath        string `json:"finalPath,omitempty"`
	PermissionDenied bool   `json:"permissionDenied,omitempty"`
	Error            string `json:"error,omitempty"`
}

type filePushCommit struct {
	OK           bool   `json:"ok"`
	FinalPath    string `json:"finalPath,omitempty"`
	BytesWritten int64  `json:"bytesWritten,omitempty"`
	Error        string `json:"error,omitempty"`
}

type filePullHeader struct {
	TransferID string `json:"transferId"`
	SrcPath    string `json:"srcPath"`
	Offset     int64  `json:"offset,omitempty"`
	Length     int64  `json:"length,omitempty"`
}

type filePullAck struct {
	OK               bool   `json:"ok"`
	Size             int64  `json:"size,omitempty"`
	Offset           int64  `json:"offset,omitempty"`
	Length           int64  `json:"length,omitempty"`
	RangeApplied     bool   `json:"rangeApplied,omitempty"`
	ModTimeMs        int64  `json:"modTimeMs,omitempty"`
	PermissionDenied bool   `json:"permissionDenied,omitempty"`
	Error            string `json:"error,omitempty"`
}

func isPermissionError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, os.ErrPermission) || os.IsPermission(err)
}

func normalizeConflictPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case FileConflictOverwrite:
		return FileConflictOverwrite
	case FileConflictSkip:
		return FileConflictSkip
	default:
		return FileConflictRename
	}
}

func sortFileEntries(entries []FileEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
}

func validateSingleEntryName(raw string, windowsRules bool) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || name == "." || name == ".." {
		return "", errors.New("名称不能为空且不能为 . 或 ..")
	}
	if strings.ContainsAny(name, `/\`) || strings.IndexByte(name, 0) >= 0 {
		return "", errors.New("名称不能包含路径分隔符")
	}
	if windowsRules {
		if strings.ContainsAny(name, `:*?"<>|`) {
			return "", errors.New(`名称不能包含 : * ? " < > |`)
		}
		trimmedDots := strings.TrimRight(name, ". ")
		if trimmedDots == "" {
			return "", errors.New("名称不能仅由点或空格组成")
		}
	}
	return name, nil
}

func sanitizeTransferRootName(cleanSrc string) string {
	base := filepath.Base(cleanSrc)
	if base == "" || base == "." || base == "/" || base == `\` || strings.HasSuffix(base, ":") {
		vol := strings.TrimSuffix(filepath.VolumeName(cleanSrc), ":")
		if vol != "" {
			return "Drive_" + vol
		}
		return "root"
	}
	base = strings.ReplaceAll(base, "/", "_")
	base = strings.ReplaceAll(base, `\`, "_")
	if base == ".." {
		return "item"
	}
	return base
}

func walkSingleSourcePath(cleanSrc string, res *fileWalkResult, seenCount *int) error {
	info, err := os.Stat(cleanSrc)
	if err != nil {
		return fmt.Errorf("访问 %s 失败: %w", cleanSrc, err)
	}
	rootName := sanitizeTransferRootName(cleanSrc)
	if !info.IsDir() {
		*seenCount++
		if *seenCount > fileTransferMaxWalkEntries {
			return fmt.Errorf("单次传输条目数量超过上限 (%d)", fileTransferMaxWalkEntries)
		}
		res.Items = append(res.Items, fileWalkItem{
			RelPath:    rootName,
			SourcePath: cleanSrc,
			Size:       info.Size(),
			ModTimeMs:  info.ModTime().UnixMilli(),
		})
		res.TotalFiles++
		res.TotalBytes += info.Size()
		return nil
	}

	return filepath.WalkDir(cleanSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if isPermissionError(walkErr) {
				return fmt.Errorf("%w: %s", ErrFilePermissionDenied, walkErr.Error())
			}
			return walkErr
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		*seenCount++
		if *seenCount > fileTransferMaxWalkEntries {
			return fmt.Errorf("单次传输条目数量超过上限 (%d)", fileTransferMaxWalkEntries)
		}
		rel, err := filepath.Rel(cleanSrc, p)
		if err != nil {
			return err
		}
		var wireRel string
		if rel == "." {
			wireRel = rootName
		} else {
			wireRel = path.Join(rootName, filepath.ToSlash(rel))
		}
		if d.IsDir() {
			res.Items = append(res.Items, fileWalkItem{
				RelPath:    wireRel,
				SourcePath: p,
				IsDir:      true,
			})
			return nil
		}
		fInfo, iErr := d.Info()
		if iErr != nil {
			return iErr
		}
		res.Items = append(res.Items, fileWalkItem{
			RelPath:    wireRel,
			SourcePath: p,
			Size:       fInfo.Size(),
			ModTimeMs:  fInfo.ModTime().UnixMilli(),
		})
		res.TotalFiles++
		res.TotalBytes += fInfo.Size()
		return nil
	})
}

func resolveSafeTargetInDir(destDir, relPath string) (string, error) {
	cleanDest := filepath.Clean(strings.TrimSpace(destDir))
	if cleanDest == "" || cleanDest == "." {
		return "", errors.New("目标目录不能为空")
	}
	normSlash := strings.TrimSpace(strings.ReplaceAll(relPath, `\`, "/"))
	normSlash = strings.TrimLeft(normSlash, "/")
	if normSlash == "" || strings.IndexByte(normSlash, 0) >= 0 {
		return "", errors.New("无效的相对路径")
	}
	parts := strings.Split(normSlash, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || strings.Contains(seg, ":") || strings.ContainsAny(seg, `*?"<>|`) {
			return "", fmt.Errorf("非法路径片段: %q", seg)
		}
		cleanParts = append(cleanParts, seg)
	}
	if len(cleanParts) == 0 {
		return "", errors.New("无效的相对路径")
	}
	joined := filepath.Join(append([]string{cleanDest}, cleanParts...)...)
	cleanTarget := filepath.Clean(joined)
	relCheck, err := filepath.Rel(cleanDest, cleanTarget)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		return "", fmt.Errorf("路径越界: %s", relPath)
	}
	return cleanTarget, nil
}

func resolveConflictPath(candidatePath, policy string) (finalPath string, skip bool, overwrite bool, err error) {
	pol := normalizeConflictPolicy(policy)
	_, sErr := os.Lstat(candidatePath)
	if os.IsNotExist(sErr) {
		return candidatePath, false, false, nil
	}
	if sErr != nil {
		return "", false, false, sErr
	}
	switch pol {
	case FileConflictSkip:
		return "", true, false, nil
	case FileConflictOverwrite:
		return candidatePath, false, true, nil
	default:
		dir := filepath.Dir(candidatePath)
		base := filepath.Base(candidatePath)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		if stem == "" {
			// Preserve hidden dotfiles such as ".env" -> ".env (1)".
			stem = base
			ext = ""
		}
		for i := 1; i <= 10000; i++ {
			cand := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
			if _, err := os.Lstat(cand); os.IsNotExist(err) {
				return cand, false, false, nil
			}
		}
		return "", false, false, errors.New("同名文件副本数量过多")
	}
}

func newRandomHexSuffix(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func resolveTransferDisplayName(paths []string) string {
	if len(paths) == 0 {
		return "未命名传输"
	}
	first := sanitizeTransferRootName(paths[0])
	if len(paths) == 1 {
		return first
	}
	return fmt.Sprintf("%s 等 %d 项", first, len(paths))
}

func SummarizeFinishedTask(t FileTransferTask) string {
	switch t.Status {
	case "done":
		action := "上传完成"
		if t.Direction == "download" {
			action = "下载完成"
		}
		if t.SkippedFiles > 0 && t.DoneFiles == 0 {
			return fmt.Sprintf("%s（已跳过 %d 个同名文件）", t.DisplayName, t.SkippedFiles)
		}
		return fmt.Sprintf("%s：%s", action, t.DisplayName)
	case "canceled":
		return fmt.Sprintf("已取消：%s", t.DisplayName)
	case "failed":
		if t.Error != "" {
			return fmt.Sprintf("%s 传输失败：%s", t.DisplayName, t.Error)
		}
		return fmt.Sprintf("%s 传输失败", t.DisplayName)
	default:
		return t.DisplayName
	}
}

// LocalFileRoots exposes full-disk roots & shortcuts on the local host/device.
func LocalFileRoots() FileRootsResponse {
	return localFileSystemRoots()
}

// LocalListDir lists a local path (empty path returns drive/root overview).
func LocalListDir(path string, showHidden bool) (FileListResponse, error) {
	return localListDir(path, showHidden)
}

// LocalMkdir creates a subfolder under parentPath (or creates dirPath when name is empty).
func LocalMkdir(parentPath, name string) (FileEntry, error) {
	return localMkdir(parentPath, name)
}

// LocalRename renames a local file or folder in place.
func LocalRename(oldPath, newName string) (FileEntry, error) {
	return localRename(oldPath, newName)
}

// LocalDelete deletes one or more local files or folders recursively.
func LocalDelete(paths []string) (int, error) {
	return localDeletePaths(paths)
}

type fileTaskRuntime struct {
	mu               sync.Mutex
	task             FileTransferTask
	conn             *quic.Conn
	bytesAtomic      atomic.Int64
	cancel           context.CancelFunc
	onSpeedUpdatedFn func()
	sourceBridge     *localFileSourceBridgeClient
}

func (r *fileTaskRuntime) snapshot() FileTransferTask {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := r.task
	cp.TransferredBytes = r.bytesAtomic.Load()
	if len(r.task.SourcePaths) > 0 {
		cp.SourcePaths = append([]string(nil), r.task.SourcePaths...)
	}
	if len(r.task.FinishedPaths) > 0 {
		cp.FinishedPaths = append([]string(nil), r.task.FinishedPaths...)
	}
	return cp
}

// FileHub manages remote filesystem RPCs and queued bidirectional file transfers over a QUIC connection.
type FileHub struct {
	mu          sync.Mutex
	closed      bool
	conn        *quic.Conn
	peerID      string
	peerName    string
	unsupported bool
	onTaskEvent func(FileTransferTask)

	tasksMu   sync.Mutex
	tasks     []*fileTaskRuntime
	taskByID  map[string]*fileTaskRuntime
	sem       chan struct{}
}

func NewFileHub() *FileHub {
	return &FileHub{
		taskByID: make(map[string]*fileTaskRuntime),
		sem:      make(chan struct{}, fileTransferMaxConcurrent),
	}
}

func (h *FileHub) SetOnTaskEvent(fn func(FileTransferTask)) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.onTaskEvent = fn
	h.mu.Unlock()
}

func (h *FileHub) emitTaskEvent(t FileTransferTask) {
	h.mu.Lock()
	fn := h.onTaskEvent
	h.mu.Unlock()
	if fn != nil {
		fn(t)
	}
}

func (h *FileHub) AttachConn(conn *quic.Conn, peerID, peerName string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.conn = conn
	if peerID != "" {
		h.peerID = peerID
	}
	if peerName != "" {
		h.peerName = peerName
	}
	h.unsupported = false
	h.mu.Unlock()
}

func (h *FileHub) DetachConn(conn *quic.Conn) {
	if h == nil || conn == nil {
		return
	}
	h.mu.Lock()
	if h.conn == conn {
		h.conn = nil
	}
	h.mu.Unlock()
}

func (h *FileHub) currentConn() (*quic.Conn, string, string, error) {
	if h == nil {
		return nil, "", "", errors.New("文件传输模块未初始化")
	}
	h.mu.Lock()
	conn := h.conn
	peerID := h.peerID
	peerName := h.peerName
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return nil, "", "", errors.New("文件传输通道已关闭")
	}
	if conn == nil || conn.Context().Err() != nil {
		return nil, peerID, peerName, errors.New("等待安全隧道连接")
	}
	return conn, peerID, peerName, nil
}

func (h *FileHub) IsUnsupported() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.unsupported
}

func (h *FileHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.conn = nil
	h.mu.Unlock()

	h.tasksMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(h.tasks))
	for _, rt := range h.tasks {
		rt.mu.Lock()
		if rt.cancel != nil && (rt.task.Status == "queued" || rt.task.Status == "running") {
			cancels = append(cancels, rt.cancel)
		}
		rt.mu.Unlock()
	}
	h.tasksMu.Unlock()

	for _, c := range cancels {
		c()
	}
}

func (h *FileHub) HandleControlStream(st *quic.Stream) {
	h.HandleControlStreamForPeer(st, "")
}

func (h *FileHub) HandleControlStreamForPeer(st *quic.Stream, peerName string) {
	defer closeQUICStreamBothHalves(st)
	if tryHandleDarwinDelegatedFileControlStream(st, peerName) {
		return
	}
	msgType, payload, err := readFramedPacket(st)
	if err != nil || msgType != fileCtrlReqMsg {
		return
	}
	var req fileCtrlRequest
	var resp fileCtrlResponse
	if err := json.Unmarshal(payload, &req); err != nil {
		resp = fileCtrlResponse{OK: false, Error: "文件控制请求格式错误: " + err.Error()}
	} else {
		resp = executeLocalFileCtrlRequestForPeer(req, peerName)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		raw, _ = json.Marshal(fileCtrlResponse{OK: false, Error: err.Error()})
	}
	_ = st.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	_ = writeFramedPacket(st, fileCtrlRespMsg, raw)
	_ = st.SetWriteDeadline(time.Time{})
}

func (h *FileHub) RejectPermissionDeniedControlStream(st *quic.Stream, errMsg string) {
	defer closeQUICStreamBothHalves(st)
	_ = st.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, _ = readFramedPacket(st)
	_ = st.SetReadDeadline(time.Time{})
	raw, err := json.Marshal(fileCtrlResponse{
		OK:               false,
		PermissionDenied: true,
		Error:            errMsg,
	})
	if err != nil {
		return
	}
	_ = st.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	_ = writeFramedPacket(st, fileCtrlRespMsg, raw)
	_ = st.SetWriteDeadline(time.Time{})
}

func (h *FileHub) RejectPermissionDeniedDataStream(st *quic.Stream, errMsg string) {
	defer closeQUICStreamBothHalves(st)
	_ = st.SetReadDeadline(time.Now().Add(2 * time.Second))
	var mode [1]byte
	if _, err := io.ReadFull(st, mode[:]); err != nil {
		return
	}
	_, _, _ = readFramedPacket(st)
	_ = st.SetReadDeadline(time.Time{})
	_ = st.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	switch mode[0] {
	case fileDataModePush:
		_ = writeFramedJSON(st, fileDataPushAckMsg, filePushAck{
			OK:               false,
			PermissionDenied: true,
			Error:            errMsg,
		})
	case fileDataModePull:
		_ = writeFramedJSON(st, fileDataPullAckMsg, filePullAck{
			OK:               false,
			PermissionDenied: true,
			Error:            errMsg,
		})
	}
	_ = st.SetWriteDeadline(time.Time{})
}

func executeLocalFileCtrlRequest(req fileCtrlRequest) fileCtrlResponse {
	return executeLocalFileCtrlRequestForPeer(req, "")
}

func enrichPermErrResp(resp fileCtrlResponse, peerName, targetPath string) fileCtrlResponse {
	if !resp.PermissionDenied {
		return resp
	}
	notifyDarwinFilePermissionDenied(peerName, targetPath)
	if hint := darwinFilePermissionHint(targetPath); hint != "" {
		if resp.PermissionHint == "" {
			resp.PermissionHint = hint
		}
		if !resp.OK {
			resp.Error = hint
		}
	}
	return resp
}

func executeLocalFileCtrlRequestForPeer(req fileCtrlRequest, peerName string) fileCtrlResponse {
	switch req.Op {
	case "roots":
		roots := localFileSystemRoots()
		return enrichPermErrResp(fileCtrlResponse{
			OK:               true,
			PermissionDenied: roots.PermissionDenied,
			PermissionHint:   roots.PermissionHint,
			Roots:            &roots,
		}, peerName, roots.HomeDir)
	case "list":
		lst, err := localListDir(req.Path, req.ShowHidden)
		if err != nil {
			return enrichPermErrResp(fileCtrlResponse{
				OK:               false,
				Error:            err.Error(),
				PermissionDenied: isPermissionError(err),
			}, peerName, req.Path)
		}
		return enrichPermErrResp(fileCtrlResponse{
			OK:               true,
			PermissionDenied: lst.PermissionDenied,
			PermissionHint:   lst.PermissionHint,
			List:             &lst,
		}, peerName, req.Path)
	case "stat":
		ent, err := localStatPath(req.Path)
		if err != nil {
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, req.Path)
		}
		return fileCtrlResponse{OK: true, Entry: &ent}
	case "mkdir":
		base := req.ParentPath
		if base == "" {
			base = req.Path
		}
		ent, err := localMkdir(base, req.Name)
		if err != nil {
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, base)
		}
		return fileCtrlResponse{OK: true, Entry: &ent}
	case "rename":
		ent, err := localRename(req.Path, req.NewName)
		if err != nil {
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, req.Path)
		}
		return fileCtrlResponse{OK: true, Entry: &ent}
	case "move":
		ent, err := localMovePath(req.Path, req.DestPath, req.Overwrite)
		if err != nil {
			target := req.DestPath
			if target == "" {
				target = req.Path
			}
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, target)
		}
		return fileCtrlResponse{OK: true, Entry: &ent}
	case "truncate":
		if err := localTruncatePath(req.Path, req.Size); err != nil {
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, req.Path)
		}
		ent, _ := localStatPath(req.Path)
		return fileCtrlResponse{OK: true, Entry: &ent}
	case "delete":
		deleted, err := localDeletePaths(req.Paths)
		if err != nil {
			firstPath := ""
			if len(req.Paths) > 0 {
				firstPath = req.Paths[0]
			}
			return enrichPermErrResp(fileCtrlResponse{OK: false, Deleted: deleted, Error: err.Error(), PermissionDenied: isPermissionError(err)}, peerName, firstPath)
		}
		return fileCtrlResponse{OK: true, Deleted: deleted}
	case "walk":
		w, err := localWalkPaths(req.Paths)
		if err != nil {
			firstPath := ""
			if len(req.Paths) > 0 {
				firstPath = req.Paths[0]
			}
			return enrichPermErrResp(fileCtrlResponse{OK: false, Error: err.Error(), PermissionDenied: IsFilePermissionDenied(err) || isPermissionError(err)}, peerName, firstPath)
		}
		return fileCtrlResponse{OK: true, Walk: &w}
	default:
		return fileCtrlResponse{OK: false, Error: fmt.Sprintf("未知文件操作: %s", req.Op)}
	}
}

func (h *FileHub) HandleDataStream(st *quic.Stream) {
	h.HandleDataStreamForPeer(st, "")
}

func (h *FileHub) HandleDataStreamForPeer(st *quic.Stream, peerName string) {
	defer closeQUICStreamBothHalves(st)
	if tryHandleDarwinDelegatedFileDataStream(st, peerName) {
		return
	}
	var mode [1]byte
	if _, err := io.ReadFull(st, mode[:]); err != nil {
		return
	}
	switch mode[0] {
	case fileDataModePush:
		handleIncomingPushStreamRW(st, peerName)
	case fileDataModePull:
		handleIncomingPullStreamRW(st, peerName)
	}
}

func formatDataStreamPermError(fallback string, err error, peerName, targetPath string) (bool, string) {
	if !isPermissionError(err) {
		return false, fallback
	}
	notifyDarwinFilePermissionDenied(peerName, targetPath)
	if hint := darwinFilePermissionHint(targetPath); hint != "" {
		return true, hint
	}
	return true, fallback
}

func handleIncomingPushStreamRW(st io.ReadWriter, peerName string) {
	msgType, payload, err := readFramedPacket(st)
	if err != nil || msgType != fileDataPushHdrMsg {
		return
	}
	var hdr filePushHeader
	if err := json.Unmarshal(payload, &hdr); err != nil {
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: false, Error: "上传文件头无效"})
		return
	}
	if hdr.Size < 0 {
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: false, Error: "无效文件大小"})
		return
	}
	destDir := strings.TrimSpace(hdr.DestDir)
	if destDir == "" {
		destDir = localFileSystemRoots().DefaultDropDir
	}
	targetPath, err := resolveSafeTargetInDir(destDir, hdr.RelPath)
	if err != nil {
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: false, Error: err.Error()})
		return
	}

	if hdr.IsDir {
		if mErr := mkdirAllForLocalWrite(targetPath, 0755); mErr != nil {
			denied, msg := formatDataStreamPermError(fmt.Sprintf("创建目录失败: %v", mErr), mErr, peerName, targetPath)
			writeFramedJSON(st, fileDataPushAckMsg, filePushAck{
				OK:               false,
				PermissionDenied: denied,
				Error:            msg,
			})
			return
		}
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: true, FinalPath: targetPath})
		return
	}

	finalPath, skip, overwrite, cErr := resolveConflictPath(targetPath, hdr.ConflictPolicy)
	if cErr != nil {
		denied, msg := formatDataStreamPermError(fmt.Sprintf("检查目标文件失败: %v", cErr), cErr, peerName, targetPath)
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{
			OK:               false,
			PermissionDenied: denied,
			Error:            msg,
		})
		return
	}
	if skip {
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: true, Skipped: true, FinalPath: targetPath})
		return
	}

	parentDir := filepath.Dir(finalPath)
	if mErr := mkdirAllForLocalWrite(parentDir, 0755); mErr != nil {
		denied, msg := formatDataStreamPermError(fmt.Sprintf("创建父目录失败: %v", mErr), mErr, peerName, parentDir)
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{
			OK:               false,
			PermissionDenied: denied,
			Error:            msg,
		})
		return
	}

	tmpPath := finalPath + ".ldqpart." + newRandomHexSuffix(4)
	tmpFile, fErr := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if fErr != nil {
		denied, msg := formatDataStreamPermError(fmt.Sprintf("创建临时文件失败: %v", fErr), fErr, peerName, parentDir)
		writeFramedJSON(st, fileDataPushAckMsg, filePushAck{
			OK:               false,
			PermissionDenied: denied,
			Error:            msg,
		})
		return
	}
	chownFileFromParent(tmpFile, parentDir)
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if !writeFramedJSON(st, fileDataPushAckMsg, filePushAck{OK: true, FinalPath: finalPath}) {
		_ = tmpFile.Close()
		return
	}

	buf := make([]byte, fileTransferChunkBytes)
	var written int64
	if hdr.Size > 0 {
		written, err = io.CopyBuffer(tmpFile, io.LimitReader(st, hdr.Size), buf)
	}
	closeErr := tmpFile.Close()
	if err != nil {
		writeFramedJSON(st, fileDataPushCommitMsg, filePushCommit{OK: false, Error: fmt.Sprintf("接收文件数据失败: %v", err)})
		return
	}
	if written != hdr.Size {
		writeFramedJSON(st, fileDataPushCommitMsg, filePushCommit{OK: false, Error: fmt.Sprintf("文件大小不完整 (%d/%d)", written, hdr.Size)})
		return
	}
	if closeErr != nil {
		writeFramedJSON(st, fileDataPushCommitMsg, filePushCommit{OK: false, Error: fmt.Sprintf("写入磁盘失败: %v", closeErr)})
		return
	}
	if hdr.ModTimeMs > 0 {
		mt := time.UnixMilli(hdr.ModTimeMs)
		_ = os.Chtimes(tmpPath, mt, mt)
	}

	// If overwrite == false and another file raced into finalPath during stream upload, honor policy cleanly.
	if err := replaceFileAtomic(tmpPath, finalPath, overwrite); err != nil {
		if !overwrite && errors.Is(err, os.ErrExist) && normalizeConflictPolicy(hdr.ConflictPolicy) == FileConflictRename {
			if altPath, _, _, altErr := resolveConflictPath(finalPath, FileConflictRename); altErr == nil && altPath != "" {
				if rErr := replaceFileAtomic(tmpPath, altPath, false); rErr == nil {
					finalPath = altPath
					err = nil
				} else {
					err = rErr
				}
			}
		}
		if err != nil {
			writeFramedJSON(st, fileDataPushCommitMsg, filePushCommit{OK: false, Error: fmt.Sprintf("保存目标文件失败: %v", err)})
			return
		}
	}
	cleanupTmp = false
	writeFramedJSON(st, fileDataPushCommitMsg, filePushCommit{
		OK:           true,
		FinalPath:    finalPath,
		BytesWritten: written,
	})
}

func handleIncomingPullStreamRW(st io.ReadWriter, peerName string) {
	msgType, payload, err := readFramedPacket(st)
	if err != nil || msgType != fileDataPullHdrMsg {
		return
	}
	var hdr filePullHeader
	if err := json.Unmarshal(payload, &hdr); err != nil {
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{OK: false, Error: "下载文件头无效"})
		return
	}
	srcPath := strings.TrimSpace(hdr.SrcPath)
	if srcPath == "" {
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{OK: false, Error: "文件路径不能为空"})
		return
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		denied, msg := formatDataStreamPermError(fmt.Sprintf("读取文件失败: %v", err), err, peerName, srcPath)
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{
			OK:               false,
			PermissionDenied: denied,
			Error:            msg,
		})
		return
	}
	if info.IsDir() {
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{OK: false, Error: "不能直接以单文件流下载目录"})
		return
	}
	f, err := os.Open(srcPath)
	if err != nil {
		denied, msg := formatDataStreamPermError(fmt.Sprintf("打开文件失败: %v", err), err, peerName, srcPath)
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{
			OK:               false,
			PermissionDenied: denied,
			Error:            msg,
		})
		return
	}
	defer f.Close()

	size := info.Size()
	if hdr.Offset < 0 || hdr.Length < 0 {
		writeFramedJSON(st, fileDataPullAckMsg, filePullAck{OK: false, Error: "无效的读取偏移或长度"})
		return
	}
	isRange := hdr.Offset > 0 || hdr.Length > 0
	var sendOff, sendLen int64
	if isRange {
		sendOff = hdr.Offset
		if sendOff >= size {
			sendLen = 0
		} else {
			rem := size - sendOff
			if hdr.Length > 0 && hdr.Length < rem {
				sendLen = hdr.Length
			} else {
				sendLen = rem
			}
		}
		if sendLen > 0 && sendOff > 0 {
			if _, sErr := f.Seek(sendOff, io.SeekStart); sErr != nil {
				writeFramedJSON(st, fileDataPullAckMsg, filePullAck{OK: false, Error: fmt.Sprintf("定位文件偏移失败: %v", sErr)})
				return
			}
		}
	} else {
		sendOff = 0
		sendLen = size
	}

	if !writeFramedJSON(st, fileDataPullAckMsg, filePullAck{
		OK:           true,
		Size:         size,
		Offset:       sendOff,
		Length:       sendLen,
		RangeApplied: isRange,
		ModTimeMs:    info.ModTime().UnixMilli(),
	}) {
		return
	}

	if sendLen > 0 {
		buf := make([]byte, fileTransferChunkBytes)
		_, _ = io.CopyBuffer(st, io.LimitReader(f, sendLen), buf)
	}
}

func writeFramedJSON(w io.Writer, msgType byte, v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return writeFramedPacket(w, msgType, raw) == nil
}

func CallFileControlRPCOnConn(ctx context.Context, conn *quic.Conn, req fileCtrlRequest) (fileCtrlResponse, error) {
	if conn == nil || conn.Context().Err() != nil {
		return fileCtrlResponse{}, errors.New("安全隧道未连接")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rpcCtx, cancel := context.WithTimeout(ctx, fileTransferRPCTimeout)
	defer cancel()

	openCtx, openCancel := context.WithTimeout(rpcCtx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return fileCtrlResponse{}, fmt.Errorf("打开文件控制流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-rpcCtx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return fileCtrlResponse{}, err
	}
	_ = st.SetWriteDeadline(time.Now().Add(fileTransferRPCTimeout))
	if err := writeAll(st, []byte{streamTypeFileCtrl}); err != nil {
		return fileCtrlResponse{}, err
	}
	if err := writeFramedPacket(st, fileCtrlReqMsg, reqBytes); err != nil {
		return fileCtrlResponse{}, err
	}
	_ = st.SetWriteDeadline(time.Time{})

	_ = st.SetReadDeadline(time.Now().Add(fileTransferRPCTimeout))
	msgType, respBytes, err := readFramedPacket(st)
	_ = st.SetReadDeadline(time.Time{})
	if err != nil {
		if rpcCtx.Err() != nil {
			return fileCtrlResponse{}, rpcCtx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return fileCtrlResponse{}, ErrFileTransferUnsupported
		}
		return fileCtrlResponse{}, fmt.Errorf("读取文件控制响应失败: %w", err)
	}
	if msgType != fileCtrlRespMsg {
		return fileCtrlResponse{}, fmt.Errorf("无效文件控制响应包 (%d)", msgType)
	}
	var resp fileCtrlResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return fileCtrlResponse{}, fmt.Errorf("解析文件控制响应失败: %w", err)
	}
	if !resp.OK {
		if resp.PermissionDenied {
			return resp, fmt.Errorf("%w: %s", ErrFilePermissionDenied, resp.Error)
		}
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func RemoteFileRootsOnConn(ctx context.Context, conn *quic.Conn) (FileRootsResponse, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{Op: "roots"})
	if err != nil {
		return FileRootsResponse{}, err
	}
	if resp.Roots == nil {
		return FileRootsResponse{}, errors.New("对端未返回磁盘根目录信息")
	}
	return *resp.Roots, nil
}

func RemoteListDirOnConn(ctx context.Context, conn *quic.Conn, dirPath string, showHidden bool) (FileListResponse, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:         "list",
		Path:       dirPath,
		ShowHidden: showHidden,
	})
	if err != nil {
		return FileListResponse{}, err
	}
	if resp.List == nil {
		return FileListResponse{}, errors.New("对端未返回目录列表")
	}
	return *resp.List, nil
}

func RemoteMkdirOnConn(ctx context.Context, conn *quic.Conn, parentPath, name string) (FileEntry, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:         "mkdir",
		ParentPath: parentPath,
		Name:       name,
	})
	if err != nil {
		return FileEntry{}, err
	}
	if resp.Entry == nil {
		return FileEntry{}, nil
	}
	return *resp.Entry, nil
}

func RemoteRenameOnConn(ctx context.Context, conn *quic.Conn, oldPath, newName string) (FileEntry, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:      "rename",
		Path:    oldPath,
		NewName: newName,
	})
	if err != nil {
		return FileEntry{}, err
	}
	if resp.Entry == nil {
		return FileEntry{}, nil
	}
	return *resp.Entry, nil
}

func RemoteDeleteOnConn(ctx context.Context, conn *quic.Conn, paths []string) (int, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:    "delete",
		Paths: paths,
	})
	return resp.Deleted, err
}

func RemoteStatPathOnConn(ctx context.Context, conn *quic.Conn, remotePath string) (FileEntry, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:   "stat",
		Path: remotePath,
	})
	if err != nil {
		return FileEntry{}, err
	}
	if resp.Entry == nil {
		return FileEntry{}, errors.New("对端未返回文件属性")
	}
	return *resp.Entry, nil
}

func RemoteMovePathOnConn(ctx context.Context, conn *quic.Conn, srcPath, dstPath string, overwrite bool) (FileEntry, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:        "move",
		Path:      srcPath,
		DestPath:  dstPath,
		Overwrite: overwrite,
	})
	if err != nil {
		return FileEntry{}, err
	}
	if resp.Entry == nil {
		return FileEntry{}, nil
	}
	return *resp.Entry, nil
}

func RemoteTruncatePathOnConn(ctx context.Context, conn *quic.Conn, remotePath string, size int64) (FileEntry, error) {
	resp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:   "truncate",
		Path: remotePath,
		Size: size,
	})
	if err != nil {
		return FileEntry{}, err
	}
	if resp.Entry == nil {
		return FileEntry{}, nil
	}
	return *resp.Entry, nil
}

// RemotePullFileRangeOnConn requests a byte range from a remote file.
// If the remote host supports range reads, rangeApplied=true and data holds only the requested slice.
// Older hosts that ignore offset/length return rangeApplied=false without consuming the stream body
// when offset>0 (canceling the stream cleanly so the caller can fall back to full-file caching).
func RemotePullFileRangeOnConn(
	ctx context.Context,
	conn *quic.Conn,
	remotePath string,
	offset, length int64,
) (data []byte, totalSize int64, modTimeMs int64, rangeApplied bool, err error) {
	if conn == nil || conn.Context().Err() != nil {
		return nil, 0, 0, false, errors.New("安全隧道未连接")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, openCancel := context.WithTimeout(ctx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return nil, 0, 0, false, fmt.Errorf("打开文件读取流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	if err := writeAll(st, []byte{streamTypeFileData, fileDataModePull}); err != nil {
		return nil, 0, 0, false, err
	}
	if !writeFramedJSON(st, fileDataPullHdrMsg, filePullHeader{
		TransferID: "mnt-" + newRandomHexSuffix(4),
		SrcPath:    remotePath,
		Offset:     offset,
		Length:     length,
	}) {
		return nil, 0, 0, false, errors.New("发送文件读取请求失败")
	}

	msgType, ackPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, 0, false, ctx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return nil, 0, 0, false, ErrFileTransferUnsupported
		}
		return nil, 0, 0, false, fmt.Errorf("等待读取确认失败: %w", err)
	}
	if msgType != fileDataPullAckMsg {
		return nil, 0, 0, false, fmt.Errorf("无效读取确认包 (%d)", msgType)
	}
	var ack filePullAck
	if err := json.Unmarshal(ackPayload, &ack); err != nil {
		return nil, 0, 0, false, err
	}
	if !ack.OK {
		if ack.PermissionDenied {
			return nil, 0, 0, false, fmt.Errorf("%w: %s", ErrFilePermissionDenied, ack.Error)
		}
		return nil, 0, 0, false, errors.New(ack.Error)
	}
	if ack.Size < 0 {
		return nil, 0, 0, false, errors.New("无效的远端文件大小")
	}
	if !ack.RangeApplied {
		// Older host streaming from offset 0: if caller requested a bounded prefix at offset 0 and file fits, read it;
		// otherwise signal rangeApplied=false so caller falls back to full-file disk cache.
		if offset == 0 && (length <= 0 || ack.Size <= length) {
			buf := make([]byte, ack.Size)
			if ack.Size > 0 {
				if _, rErr := io.ReadFull(st, buf); rErr != nil {
					return nil, ack.Size, ack.ModTimeMs, false, rErr
				}
			}
			return buf, ack.Size, ack.ModTimeMs, false, nil
		}
		st.CancelRead(0)
		return nil, ack.Size, ack.ModTimeMs, false, nil
	}

	want := ack.Length
	if want < 0 {
		want = 0
	}
	buf := make([]byte, want)
	if want > 0 {
		if _, rErr := io.ReadFull(st, buf); rErr != nil {
			return nil, ack.Size, ack.ModTimeMs, true, rErr
		}
	}
	return buf, ack.Size, ack.ModTimeMs, true, nil
}

// RemotePullFileToWriterOnConn streams an entire remote file directly into dst.
func RemotePullFileToWriterOnConn(
	ctx context.Context,
	conn *quic.Conn,
	remotePath string,
	dst io.Writer,
) (size int64, modTimeMs int64, err error) {
	if conn == nil || conn.Context().Err() != nil {
		return 0, 0, errors.New("安全隧道未连接")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, openCancel := context.WithTimeout(ctx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return 0, 0, fmt.Errorf("打开文件下载流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	if err := writeAll(st, []byte{streamTypeFileData, fileDataModePull}); err != nil {
		return 0, 0, err
	}
	if !writeFramedJSON(st, fileDataPullHdrMsg, filePullHeader{
		TransferID: "mnt-" + newRandomHexSuffix(4),
		SrcPath:    remotePath,
	}) {
		return 0, 0, errors.New("发送下载请求失败")
	}

	msgType, ackPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return 0, 0, ctx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return 0, 0, ErrFileTransferUnsupported
		}
		return 0, 0, fmt.Errorf("等待下载确认失败: %w", err)
	}
	if msgType != fileDataPullAckMsg {
		return 0, 0, fmt.Errorf("无效下载确认包 (%d)", msgType)
	}
	var ack filePullAck
	if err := json.Unmarshal(ackPayload, &ack); err != nil {
		return 0, 0, err
	}
	if !ack.OK {
		if ack.PermissionDenied {
			return 0, 0, fmt.Errorf("%w: %s", ErrFilePermissionDenied, ack.Error)
		}
		return 0, 0, errors.New(ack.Error)
	}
	if ack.Size < 0 {
		return 0, 0, errors.New("无效的远端文件大小")
	}
	if ack.Size > 0 {
		buf := make([]byte, fileTransferChunkBytes)
		n, cErr := io.CopyBuffer(dst, io.LimitReader(st, ack.Size), buf)
		if cErr != nil {
			return n, ack.ModTimeMs, cErr
		}
		if n != ack.Size {
			return n, ack.ModTimeMs, fmt.Errorf("远端文件下载不完整 (%d/%d)", n, ack.Size)
		}
	}
	return ack.Size, ack.ModTimeMs, nil
}

// RemotePushFileFromReaderOnConn streams file contents from r directly to destDir/relPath on the remote host.
func RemotePushFileFromReaderOnConn(
	ctx context.Context,
	conn *quic.Conn,
	destDir, relPath string,
	size, modTimeMs int64,
	r io.Reader,
	conflictPolicy string,
) (string, error) {
	if conn == nil || conn.Context().Err() != nil {
		return "", errors.New("安全隧道未连接")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	openCtx, openCancel := context.WithTimeout(ctx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return "", fmt.Errorf("打开文件上传流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	if err := writeAll(st, []byte{streamTypeFileData, fileDataModePush}); err != nil {
		return "", err
	}
	hdr := filePushHeader{
		TransferID:     "mnt-" + newRandomHexSuffix(4),
		DestDir:        destDir,
		RelPath:        relPath,
		Size:           size,
		ModTimeMs:      modTimeMs,
		IsDir:          false,
		ConflictPolicy: normalizeConflictPolicy(conflictPolicy),
	}
	if !writeFramedJSON(st, fileDataPushHdrMsg, hdr) {
		return "", errors.New("发送上传元数据失败")
	}

	msgType, ackPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return "", ErrFileTransferUnsupported
		}
		return "", fmt.Errorf("等待上传确认失败: %w", err)
	}
	if msgType != fileDataPushAckMsg {
		return "", fmt.Errorf("无效上传确认包 (%d)", msgType)
	}
	var ack filePushAck
	if err := json.Unmarshal(ackPayload, &ack); err != nil {
		return "", err
	}
	if !ack.OK {
		if ack.PermissionDenied {
			return "", fmt.Errorf("%w: %s", ErrFilePermissionDenied, ack.Error)
		}
		return "", errors.New(ack.Error)
	}
	if ack.Skipped {
		return ack.FinalPath, nil
	}

	if size > 0 {
		buf := make([]byte, fileTransferChunkBytes)
		written, cErr := io.CopyBuffer(st, io.LimitReader(r, size), buf)
		if cErr != nil {
			return "", fmt.Errorf("发送文件数据失败: %w", cErr)
		}
		if written != size {
			return "", fmt.Errorf("本地写入长度不匹配 (%d/%d)", written, size)
		}
	}

	cMsgType, commitPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("等待对端保存确认失败: %w", err)
	}
	if cMsgType != fileDataPushCommitMsg {
		return "", fmt.Errorf("无效保存确认包 (%d)", cMsgType)
	}
	var commit filePushCommit
	if err := json.Unmarshal(commitPayload, &commit); err != nil {
		return "", err
	}
	if !commit.OK {
		return "", errors.New(commit.Error)
	}
	return commit.FinalPath, nil
}

func (h *FileHub) markUnsupportedIfNeeded(err error) {
	if IsFileTransferUnsupported(err) && h != nil {
		h.mu.Lock()
		h.unsupported = true
		h.mu.Unlock()
	}
}

func (h *FileHub) RemoteRoots(ctx context.Context) (FileRootsResponse, error) {
	conn, _, _, err := h.currentConn()
	if err != nil {
		return FileRootsResponse{}, err
	}
	out, rErr := RemoteFileRootsOnConn(ctx, conn)
	h.markUnsupportedIfNeeded(rErr)
	return out, rErr
}

func (h *FileHub) RemoteListDir(ctx context.Context, dirPath string, showHidden bool) (FileListResponse, error) {
	conn, _, _, err := h.currentConn()
	if err != nil {
		return FileListResponse{}, err
	}
	out, rErr := RemoteListDirOnConn(ctx, conn, dirPath, showHidden)
	h.markUnsupportedIfNeeded(rErr)
	return out, rErr
}

func (h *FileHub) RemoteMkdir(ctx context.Context, parentPath, name string) (FileEntry, error) {
	conn, _, _, err := h.currentConn()
	if err != nil {
		return FileEntry{}, err
	}
	out, rErr := RemoteMkdirOnConn(ctx, conn, parentPath, name)
	h.markUnsupportedIfNeeded(rErr)
	return out, rErr
}

func (h *FileHub) RemoteRename(ctx context.Context, oldPath, newName string) (FileEntry, error) {
	conn, _, _, err := h.currentConn()
	if err != nil {
		return FileEntry{}, err
	}
	out, rErr := RemoteRenameOnConn(ctx, conn, oldPath, newName)
	h.markUnsupportedIfNeeded(rErr)
	return out, rErr
}

func (h *FileHub) RemoteDelete(ctx context.Context, paths []string) (int, error) {
	conn, _, _, err := h.currentConn()
	if err != nil {
		return 0, err
	}
	cnt, rErr := RemoteDeleteOnConn(ctx, conn, paths)
	h.markUnsupportedIfNeeded(rErr)
	return cnt, rErr
}

func (h *FileHub) StartUpload(peerID, peerName string, localPaths []string, remoteDestDir, conflictPolicy string) (FileTransferTask, error) {
	conn, attachedID, attachedName, err := h.currentConn()
	if err != nil {
		return FileTransferTask{}, err
	}
	if peerID == "" {
		peerID = attachedID
	}
	if peerName == "" {
		peerName = attachedName
	}
	return h.StartUploadOnConn(conn, peerID, peerName, localPaths, remoteDestDir, conflictPolicy)
}

func (h *FileHub) StartUploadOnConn(conn *quic.Conn, peerID, peerName string, localPaths []string, remoteDestDir, conflictPolicy string) (FileTransferTask, error) {
	return h.enqueueTransferWithBridge(conn, peerID, peerName, "upload", localPaths, remoteDestDir, conflictPolicy, nil)
}

func (h *FileHub) StartUploadOnConnWithSourceBridge(conn *quic.Conn, peerID, peerName string, localPaths []string, remoteDestDir, conflictPolicy, bridgeAddr, bridgeToken string) (FileTransferTask, error) {
	bridge := newLocalFileSourceBridgeClient(bridgeAddr, bridgeToken)
	return h.enqueueTransferWithBridge(conn, peerID, peerName, "upload", localPaths, remoteDestDir, conflictPolicy, bridge)
}

func (h *FileHub) StartDownload(peerID, peerName string, remotePaths []string, localDestDir, conflictPolicy string) (FileTransferTask, error) {
	conn, attachedID, attachedName, err := h.currentConn()
	if err != nil {
		return FileTransferTask{}, err
	}
	if peerID == "" {
		peerID = attachedID
	}
	if peerName == "" {
		peerName = attachedName
	}
	return h.StartDownloadOnConn(conn, peerID, peerName, remotePaths, localDestDir, conflictPolicy)
}

func (h *FileHub) StartDownloadOnConn(conn *quic.Conn, peerID, peerName string, remotePaths []string, localDestDir, conflictPolicy string) (FileTransferTask, error) {
	if strings.TrimSpace(localDestDir) == "" {
		localDestDir = localFileSystemRoots().DefaultDropDir
	}
	return h.enqueueTransfer(conn, peerID, peerName, "download", remotePaths, localDestDir, conflictPolicy)
}

func (h *FileHub) enqueueTransfer(
	conn *quic.Conn,
	peerID, peerName, direction string,
	sourcePaths []string,
	destDir, conflictPolicy string,
) (FileTransferTask, error) {
	return h.enqueueTransferWithBridge(conn, peerID, peerName, direction, sourcePaths, destDir, conflictPolicy, nil)
}

func (h *FileHub) enqueueTransferWithBridge(
	conn *quic.Conn,
	peerID, peerName, direction string,
	sourcePaths []string,
	destDir, conflictPolicy string,
	sourceBridge *localFileSourceBridgeClient,
) (FileTransferTask, error) {
	if h == nil {
		return FileTransferTask{}, errors.New("文件传输模块未初始化")
	}
	if conn == nil || conn.Context().Err() != nil {
		return FileTransferTask{}, errors.New("当前没有活跃的安全连接")
	}
	cleaned := make([]string, 0, len(sourcePaths))
	for _, p := range sourcePaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return FileTransferTask{}, errors.New("请先选择要传输的文件或文件夹")
	}

	nowMs := time.Now().UnixMilli()
	taskCtx, cancel := context.WithCancel(context.Background())
	rt := &fileTaskRuntime{
		conn:         conn,
		cancel:       cancel,
		sourceBridge: sourceBridge,
		task: FileTransferTask{
			ID:             "ft-" + newRandomHexSuffix(6),
			PeerID:         peerID,
			PeerName:       peerName,
			Direction:      direction,
			DisplayName:    resolveTransferDisplayName(cleaned),
			SourcePaths:    cleaned,
			DestDir:        strings.TrimSpace(destDir),
			ConflictPolicy: normalizeConflictPolicy(conflictPolicy),
			Status:         "queued",
			CreatedAtMs:    nowMs,
			UpdatedAtMs:    nowMs,
		},
	}

	h.tasksMu.Lock()
	if h.taskByID == nil {
		h.taskByID = make(map[string]*fileTaskRuntime)
	}
	h.tasks = append([]*fileTaskRuntime{rt}, h.tasks...)
	h.taskByID[rt.task.ID] = rt
	h.pruneOldFinishedTasksLocked()
	h.tasksMu.Unlock()

	go h.runTransferTask(taskCtx, rt)
	return rt.snapshot(), nil
}

func (h *FileHub) pruneOldFinishedTasksLocked() {
	if len(h.tasks) <= fileTransferMaxHistoryTasks {
		return
	}
	kept := make([]*fileTaskRuntime, 0, fileTransferMaxHistoryTasks)
	for i, rt := range h.tasks {
		if i < fileTransferMaxHistoryTasks {
			kept = append(kept, rt)
			continue
		}
		rt.mu.Lock()
		active := rt.task.Status == "queued" || rt.task.Status == "running"
		id := rt.task.ID
		rt.mu.Unlock()
		if active {
			kept = append(kept, rt)
		} else {
			delete(h.taskByID, id)
		}
	}
	h.tasks = kept
}

func (h *FileHub) CancelTransfer(id string) bool {
	if h == nil || strings.TrimSpace(id) == "" {
		return false
	}
	h.tasksMu.Lock()
	rt := h.taskByID[strings.TrimSpace(id)]
	h.tasksMu.Unlock()
	if rt == nil {
		return false
	}
	rt.mu.Lock()
	cancel := rt.cancel
	status := rt.task.Status
	if status == "queued" || status == "running" {
		rt.task.Status = "canceled"
		rt.task.SpeedBytesPerSec = 0
		rt.task.Error = "已取消"
		rt.task.UpdatedAtMs = time.Now().UnixMilli()
	}
	rt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true
}

func (h *FileHub) RetryTransfer(id string, fallbackConn *quic.Conn) (FileTransferTask, error) {
	if h == nil {
		return FileTransferTask{}, errors.New("文件传输模块未初始化")
	}
	h.tasksMu.Lock()
	rt := h.taskByID[strings.TrimSpace(id)]
	h.tasksMu.Unlock()
	if rt == nil {
		return FileTransferTask{}, errors.New("未找到对应传输任务")
	}
	snap := rt.snapshot()
	conn := fallbackConn
	if conn == nil {
		c, _, _, err := h.currentConn()
		if err == nil {
			conn = c
		}
	}
	if conn == nil {
		conn = rt.conn
	}
	return h.enqueueTransferWithBridge(conn, snap.PeerID, snap.PeerName, snap.Direction, snap.SourcePaths, snap.DestDir, snap.ConflictPolicy, rt.sourceBridge)
}

func (h *FileHub) ClearFinishedTransfers() {
	if h == nil {
		return
	}
	h.tasksMu.Lock()
	kept := make([]*fileTaskRuntime, 0, len(h.tasks))
	for _, rt := range h.tasks {
		rt.mu.Lock()
		st := rt.task.Status
		id := rt.task.ID
		rt.mu.Unlock()
		if st == "queued" || st == "running" {
			kept = append(kept, rt)
		} else {
			delete(h.taskByID, id)
		}
	}
	h.tasks = kept
	h.tasksMu.Unlock()
}

func (h *FileHub) ListTransfers() []FileTransferTask {
	if h == nil {
		return nil
	}
	h.tasksMu.Lock()
	rts := append([]*fileTaskRuntime(nil), h.tasks...)
	h.tasksMu.Unlock()

	out := make([]FileTransferTask, 0, len(rts))
	for _, rt := range rts {
		out = append(out, rt.snapshot())
	}
	return out
}

func (h *FileHub) runTransferTask(ctx context.Context, rt *fileTaskRuntime) {
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		h.finishTask(rt, "canceled", "已取消", false)
		return
	}

	rt.mu.Lock()
	if rt.task.Status == "canceled" || ctx.Err() != nil {
		rt.mu.Unlock()
		h.finishTask(rt, "canceled", "已取消", false)
		return
	}
	rt.task.Status = "running"
	rt.task.UpdatedAtMs = time.Now().UnixMilli()
	direction := rt.task.Direction
	conn := rt.conn
	rt.mu.Unlock()

	if conn == nil || conn.Context().Err() != nil {
		h.finishTask(rt, "failed", "安全隧道已断开", false)
		return
	}

	// Watch connection context so disconnect cancels active copy streams cleanly.
	taskCtx, stopConnWatch := context.WithCancel(ctx)
	connWatchStop := make(chan struct{})
	go func() {
		select {
		case <-conn.Context().Done():
			stopConnWatch()
		case <-taskCtx.Done():
		case <-connWatchStop:
		}
	}()
	defer func() {
		close(connWatchStop)
		stopConnWatch()
	}()

	// Smooth speed sampler goroutine
	speedDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		lastBytes := rt.bytesAtomic.Load()
		lastAt := time.Now()
		var emaSpeed float64
		for {
			select {
			case <-speedDone:
				return
			case <-ticker.C:
				now := time.Now()
				curBytes := rt.bytesAtomic.Load()
				dt := now.Sub(lastAt).Seconds()
				if dt <= 0 {
					continue
				}
				delta := curBytes - lastBytes
				if delta < 0 {
					delta = 0
				}
				inst := float64(delta) / dt
				if emaSpeed == 0 {
					emaSpeed = inst
				} else {
					emaSpeed = 0.55*inst + 0.45*emaSpeed
				}
				rt.mu.Lock()
				rt.task.SpeedBytesPerSec = int64(emaSpeed)
				rt.task.UpdatedAtMs = now.UnixMilli()
				rt.mu.Unlock()
				lastBytes = curBytes
				lastAt = now
			}
		}
	}()

	var err error
	if direction == "download" {
		err = h.executeDownloadTask(taskCtx, conn, rt)
	} else {
		err = h.executeUploadTask(taskCtx, conn, rt)
	}
	close(speedDone)

	if ctx.Err() != nil {
		h.finishTask(rt, "canceled", "已取消", false)
		return
	}
	if err != nil {
		h.markUnsupportedIfNeeded(err)
		h.finishTask(rt, "failed", err.Error(), IsFilePermissionDenied(err) || isPermissionError(err))
		return
	}
	h.finishTask(rt, "done", "", false)
}

func (h *FileHub) finishTask(rt *fileTaskRuntime, status, errMsg string, permDenied bool) {
	rt.mu.Lock()
	rt.task.Status = status
	rt.task.Error = errMsg
	if permDenied {
		rt.task.PermissionDenied = true
	}
	rt.task.SpeedBytesPerSec = 0
	rt.task.CurrentFile = ""
	rt.task.UpdatedAtMs = time.Now().UnixMilli()
	snap := rt.task
	snap.TransferredBytes = rt.bytesAtomic.Load()
	rt.mu.Unlock()
	h.emitTaskEvent(snap)
}

func (h *FileHub) executeUploadTask(ctx context.Context, conn *quic.Conn, rt *fileTaskRuntime) error {
	snap := rt.snapshot()
	walkRes, err := localWalkPaths(snap.SourcePaths)
	if err != nil && rt.sourceBridge != nil && (IsFilePermissionDenied(err) || isPermissionError(err)) {
		if bRes, bErr := rt.sourceBridge.Walk(ctx, snap.SourcePaths); bErr == nil {
			walkRes, err = bRes, nil
		}
	}
	if err != nil {
		return err
	}
	destDir := strings.TrimSpace(snap.DestDir)
	if destDir == "" {
		roots, rErr := RemoteFileRootsOnConn(ctx, conn)
		if rErr != nil {
			return rErr
		}
		destDir = roots.DefaultDropDir
	}

	totalCount := walkRes.TotalFiles
	hasFiles := totalCount > 0
	if totalCount == 0 {
		totalCount = len(walkRes.Items)
	}

	rt.mu.Lock()
	rt.task.DestDir = destDir
	rt.task.TotalFiles = totalCount
	rt.task.TotalBytes = walkRes.TotalBytes
	rt.task.UpdatedAtMs = time.Now().UnixMilli()
	rt.mu.Unlock()

	for _, item := range walkRes.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rt.mu.Lock()
		rt.task.CurrentFile = item.RelPath
		rt.task.UpdatedAtMs = time.Now().UnixMilli()
		rt.mu.Unlock()

		finalPath, skipped, err := pushSingleItemToPeer(ctx, conn, snap.ID, destDir, snap.ConflictPolicy, item, rt.sourceBridge, func(n int64) {
			rt.bytesAtomic.Add(n)
		})
		if err != nil {
			return err
		}

		rt.mu.Lock()
		if item.IsDir {
			if !hasFiles {
				rt.task.DoneFiles++
			}
		} else if skipped {
			rt.task.SkippedFiles++
			rt.bytesAtomic.Add(item.Size)
		} else {
			rt.task.DoneFiles++
			if finalPath != "" {
				rt.task.FinishedPaths = append(rt.task.FinishedPaths, finalPath)
			}
		}
		rt.task.UpdatedAtMs = time.Now().UnixMilli()
		rt.mu.Unlock()
	}
	return nil
}

func pushSingleItemToPeer(
	ctx context.Context,
	conn *quic.Conn,
	transferID, destDir, conflictPolicy string,
	item fileWalkItem,
	bridge *localFileSourceBridgeClient,
	onProgress func(int64),
) (finalPath string, skipped bool, err error) {
	openCtx, openCancel := context.WithTimeout(ctx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return "", false, fmt.Errorf("打开文件数据流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	if err := writeAll(st, []byte{streamTypeFileData, fileDataModePush}); err != nil {
		return "", false, err
	}
	hdr := filePushHeader{
		TransferID:     transferID,
		DestDir:        destDir,
		RelPath:        item.RelPath,
		Size:           item.Size,
		ModTimeMs:      item.ModTimeMs,
		IsDir:          item.IsDir,
		ConflictPolicy: conflictPolicy,
	}
	if !writeFramedJSON(st, fileDataPushHdrMsg, hdr) {
		return "", false, errors.New("发送上传元数据失败")
	}

	msgType, ackPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return "", false, ErrFileTransferUnsupported
		}
		return "", false, fmt.Errorf("等待对端上传确认失败: %w", err)
	}
	if msgType != fileDataPushAckMsg {
		return "", false, fmt.Errorf("无效上传确认消息 (%d)", msgType)
	}
	var ack filePushAck
	if err := json.Unmarshal(ackPayload, &ack); err != nil {
		return "", false, err
	}
	if !ack.OK {
		if ack.PermissionDenied {
			return "", false, fmt.Errorf("%w: %s", ErrFilePermissionDenied, ack.Error)
		}
		return "", false, errors.New(ack.Error)
	}
	if item.IsDir {
		return ack.FinalPath, false, nil
	}
	if ack.Skipped {
		return ack.FinalPath, true, nil
	}

	if item.Size > 0 {
		var f io.ReadCloser
		rawFile, fErr := os.Open(item.SourcePath)
		if fErr != nil {
			if bridge != nil && isPermissionError(fErr) {
				bf, bErr := bridge.Open(ctx, item.SourcePath)
				if bErr != nil {
					return "", false, fmt.Errorf("打开本地文件失败: %w（桥接读取失败: %v）", fErr, bErr)
				}
				f = bf
			} else {
				return "", false, fmt.Errorf("打开本地文件失败: %w", fErr)
			}
		} else {
			f = rawFile
		}
		buf := make([]byte, fileTransferChunkBytes)
		var sentTotal int64
		for sentTotal < item.Size {
			if ctx.Err() != nil {
				_ = f.Close()
				return "", false, ctx.Err()
			}
			toRead := len(buf)
			if rem := item.Size - sentTotal; rem < int64(toRead) {
				toRead = int(rem)
			}
			n, rErr := f.Read(buf[:toRead])
			if n > 0 {
				if wErr := writeAll(st, buf[:n]); wErr != nil {
					_ = f.Close()
					return "", false, fmt.Errorf("发送文件数据失败: %w", wErr)
				}
				sentTotal += int64(n)
				if onProgress != nil {
					onProgress(int64(n))
				}
			}
			if rErr != nil {
				_ = f.Close()
				if rErr == io.EOF && sentTotal == item.Size {
					break
				}
				return "", false, fmt.Errorf("读取本地文件中断: %w", rErr)
			}
		}
		_ = f.Close()
	}

	cMsgType, commitPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return "", false, fmt.Errorf("等待对端保存确认失败: %w", err)
	}
	if cMsgType != fileDataPushCommitMsg {
		return "", false, fmt.Errorf("无效保存确认包 (%d)", cMsgType)
	}
	var commit filePushCommit
	if err := json.Unmarshal(commitPayload, &commit); err != nil {
		return "", false, err
	}
	if !commit.OK {
		return "", false, errors.New(commit.Error)
	}
	return commit.FinalPath, false, nil
}

func (h *FileHub) executeDownloadTask(ctx context.Context, conn *quic.Conn, rt *fileTaskRuntime) error {
	snap := rt.snapshot()
	ctrlResp, err := CallFileControlRPCOnConn(ctx, conn, fileCtrlRequest{
		Op:    "walk",
		Paths: snap.SourcePaths,
	})
	if err != nil {
		return err
	}
	if ctrlResp.Walk == nil {
		return errors.New("对端未返回待下载文件清单")
	}
	walkRes := *ctrlResp.Walk

	destDir := strings.TrimSpace(snap.DestDir)
	if destDir == "" {
		destDir = localFileSystemRoots().DefaultDropDir
	}

	totalCount := walkRes.TotalFiles
	hasFiles := totalCount > 0
	if totalCount == 0 {
		totalCount = len(walkRes.Items)
	}

	rt.mu.Lock()
	rt.task.DestDir = destDir
	rt.task.TotalFiles = totalCount
	rt.task.TotalBytes = walkRes.TotalBytes
	rt.task.UpdatedAtMs = time.Now().UnixMilli()
	rt.mu.Unlock()

	for _, item := range walkRes.Items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rt.mu.Lock()
		rt.task.CurrentFile = item.RelPath
		rt.task.UpdatedAtMs = time.Now().UnixMilli()
		rt.mu.Unlock()

		targetPath, tErr := resolveSafeTargetInDir(destDir, item.RelPath)
		if tErr != nil {
			return tErr
		}
		if item.IsDir {
			if mErr := mkdirAllForLocalWrite(targetPath, 0755); mErr != nil {
				return fmt.Errorf("创建本地目录失败: %w", mErr)
			}
			rt.mu.Lock()
			if !hasFiles {
				rt.task.DoneFiles++
			}
			rt.task.UpdatedAtMs = time.Now().UnixMilli()
			rt.mu.Unlock()
			continue
		}

		finalPath, skip, overwrite, cErr := resolveConflictPath(targetPath, snap.ConflictPolicy)
		if cErr != nil {
			return cErr
		}
		if skip {
			rt.mu.Lock()
			rt.task.SkippedFiles++
			rt.bytesAtomic.Add(item.Size)
			rt.task.UpdatedAtMs = time.Now().UnixMilli()
			rt.mu.Unlock()
			continue
		}

		savedPath, err := pullSingleFileFromPeer(ctx, conn, snap.ID, item.SourcePath, finalPath, overwrite, snap.ConflictPolicy, func(n int64) {
			rt.bytesAtomic.Add(n)
		})
		if err != nil {
			return err
		}

		rt.mu.Lock()
		rt.task.DoneFiles++
		if savedPath != "" {
			rt.task.FinishedPaths = append(rt.task.FinishedPaths, savedPath)
		}
		rt.task.UpdatedAtMs = time.Now().UnixMilli()
		rt.mu.Unlock()
	}
	return nil
}

func pullSingleFileFromPeer(
	ctx context.Context,
	conn *quic.Conn,
	transferID, remoteSrcPath, finalPath string,
	overwrite bool,
	conflictPolicy string,
	onProgress func(int64),
) (string, error) {
	if err := mkdirAllForLocalWrite(filepath.Dir(finalPath), 0755); err != nil {
		return "", fmt.Errorf("创建下载目录失败: %w", err)
	}

	openCtx, openCancel := context.WithTimeout(ctx, fileTransferDefaultOpenWait)
	st, err := conn.OpenStreamSync(openCtx)
	openCancel()
	if err != nil {
		return "", fmt.Errorf("打开文件下载流失败: %w", err)
	}
	defer closeQUICStreamBothHalves(st)

	doneWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			st.CancelRead(1)
			st.CancelWrite(1)
		case <-doneWatch:
		}
	}()
	defer close(doneWatch)

	if err := writeAll(st, []byte{streamTypeFileData, fileDataModePull}); err != nil {
		return "", err
	}
	if !writeFramedJSON(st, fileDataPullHdrMsg, filePullHeader{
		TransferID: transferID,
		SrcPath:    remoteSrcPath,
	}) {
		return "", errors.New("发送下载请求失败")
	}

	msgType, ackPayload, err := readFramedPacket(st)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var streamErr *quic.StreamError
		if conn.Context().Err() == nil && (errors.Is(err, io.EOF) || errors.As(err, &streamErr)) {
			return "", ErrFileTransferUnsupported
		}
		return "", fmt.Errorf("等待对端响应下载失败: %w", err)
	}
	if msgType != fileDataPullAckMsg {
		return "", fmt.Errorf("无效下载确认包 (%d)", msgType)
	}
	var ack filePullAck
	if err := json.Unmarshal(ackPayload, &ack); err != nil {
		return "", err
	}
	if !ack.OK {
		if ack.PermissionDenied {
			return "", fmt.Errorf("%w: %s", ErrFilePermissionDenied, ack.Error)
		}
		return "", errors.New(ack.Error)
	}
	if ack.Size < 0 {
		return "", errors.New("无效的远端文件大小")
	}

	tmpPath := finalPath + ".ldqpart." + newRandomHexSuffix(4)
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return "", fmt.Errorf("创建本地临时文件失败: %w", err)
	}
	chownFileFromParent(tmpFile, filepath.Dir(finalPath))
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := make([]byte, fileTransferChunkBytes)
	var received int64
	for received < ack.Size {
		if ctx.Err() != nil {
			_ = tmpFile.Close()
			return "", ctx.Err()
		}
		toRead := len(buf)
		if rem := ack.Size - received; rem < int64(toRead) {
			toRead = int(rem)
		}
		n, rErr := st.Read(buf[:toRead])
		if n > 0 {
			if wErr := writeAll(tmpFile, buf[:n]); wErr != nil {
				_ = tmpFile.Close()
				return "", fmt.Errorf("写入本地文件失败: %w", wErr)
			}
			received += int64(n)
			if onProgress != nil {
				onProgress(int64(n))
			}
		}
		if rErr != nil {
			if rErr == io.EOF && received == ack.Size {
				break
			}
			_ = tmpFile.Close()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("下载文件数据中断 (%d/%d): %w", received, ack.Size, rErr)
		}
	}

	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("保存本地临时文件失败: %w", err)
	}
	if ack.ModTimeMs > 0 {
		mt := time.UnixMilli(ack.ModTimeMs)
		_ = os.Chtimes(tmpPath, mt, mt)
	}

	if err := replaceFileAtomic(tmpPath, finalPath, overwrite); err != nil {
		if !overwrite && errors.Is(err, os.ErrExist) && normalizeConflictPolicy(conflictPolicy) == FileConflictRename {
			if altPath, _, _, altErr := resolveConflictPath(finalPath, FileConflictRename); altErr == nil && altPath != "" {
				if rErr := replaceFileAtomic(tmpPath, altPath, false); rErr == nil {
					finalPath = altPath
					err = nil
				} else {
					err = rErr
				}
			}
		}
		if err != nil {
			return "", fmt.Errorf("提交本地文件失败: %w", err)
		}
	}
	cleanupTmp = false
	return finalPath, nil
}

// Unused import net guard (keeps package imports aligned cleanly if unused in future tweaks).
var _ = net.ErrClosed


type hostFilePeer struct {
	peerID        string
	conn          *quic.Conn
	peerFP        string
	connectedAtMs int64
	remoteControl atomic.Bool
}

func (h *HostService) newHostFilePeer(conn *quic.Conn, normFP string) *hostFilePeer {
	if h == nil || conn == nil {
		return nil
	}
	return &hostFilePeer{
		peerID:        "host:" + normFP,
		conn:          conn,
		peerFP:        normFP,
		connectedAtMs: time.Now().UnixMilli(),
	}
}

// isBetterHostFilePeer ranks connections for the same hostFilePeer slot, preferring
// the connection actively carrying remote control so auxiliary/idle tunnels never hijack it.
func isBetterHostFilePeer(cand, cur *hostFilePeer) bool {
	if cand == nil {
		return false
	}
	if cur == nil {
		return true
	}
	candRC := cand.remoteControl.Load()
	curRC := cur.remoteControl.Load()
	if candRC != curRC {
		return candRC
	}
	return cand.connectedAtMs > cur.connectedAtMs
}

func (h *HostService) registerHostFilePeer(p *hostFilePeer) {
	if h == nil || p == nil || p.conn == nil || p.peerFP == "" {
		return
	}
	h.filePeersMu.Lock()
	if h.filePeers == nil {
		h.filePeers = make(map[*quic.Conn]*hostFilePeer)
	}
	h.filePeers[p.conn] = p
	h.filePeersMu.Unlock()
}

func (h *HostService) unregisterHostFilePeer(p *hostFilePeer) {
	if h == nil || p == nil || p.conn == nil {
		return
	}
	h.filePeersMu.Lock()
	if cur, ok := h.filePeers[p.conn]; ok && cur == p {
		delete(h.filePeers, p.conn)
	}
	h.filePeersMu.Unlock()
}

func (h *HostService) resolveFilePeerDisplayInfo(fp string) (name, deviceType string) {
	short := ShortFingerprint(fp)
	name = "控制端 (" + short + ")"
	if h == nil || h.trusted == nil {
		return name, ""
	}
	recs := h.trusted.DynamicRecords()
	if rec, ok := recs[fp]; ok {
		if n := strings.TrimSpace(rec.Name); n != "" {
			name = n
		}
		deviceType = ResolveClientDeviceType(name, rec.DeviceType)
		return name, deviceType
	}
	return name, ""
}

// ActiveFilePeers returns live authenticated peers currently remote-controlling this host.
func (h *HostService) ActiveFilePeers() []FilePeerSummary {
	if h == nil || !h.IsRemoteControlled() {
		return nil
	}
	h.filePeersMu.Lock()
	bestRCByID := make(map[string]*hostFilePeer)
	bestAnyByID := make(map[string]*hostFilePeer)
	for conn, p := range h.filePeers {
		if p == nil || conn == nil || conn.Context().Err() != nil {
			continue
		}
		if isBetterHostFilePeer(p, bestAnyByID[p.peerID]) {
			bestAnyByID[p.peerID] = p
		}
		if p.remoteControl.Load() && isBetterHostFilePeer(p, bestRCByID[p.peerID]) {
			bestRCByID[p.peerID] = p
		}
	}
	selected := bestRCByID
	if len(selected) == 0 {
		selected = bestAnyByID
	}
	peers := make([]*hostFilePeer, 0, len(selected))
	for _, p := range selected {
		peers = append(peers, p)
	}
	h.filePeersMu.Unlock()

	out := make([]FilePeerSummary, 0, len(peers))
	for _, p := range peers {
		name, devType := h.resolveFilePeerDisplayInfo(p.peerFP)
		out = append(out, FilePeerSummary{
			PeerID:           p.peerID,
			Mode:             "controlled",
			Name:             name,
			Fingerprint:      p.peerFP,
			ShortFingerprint: ShortFingerprint(p.peerFP),
			DeviceType:       devType,
			ConnectedAtMs:    p.connectedAtMs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ConnectedAtMs > out[j].ConnectedAtMs
	})
	return out
}

func (h *HostService) lookupActiveFilePeer(peerID string) (*hostFilePeer, string, error) {
	if h == nil || !h.IsRemoteControlled() {
		return nil, "", errors.New("当前未处于被远控状态，暂不可访问控制端文件")
	}
	wanted := strings.TrimSpace(peerID)
	h.filePeersMu.Lock()
	var matched *hostFilePeer
	for conn, p := range h.filePeers {
		if p == nil || conn == nil || conn.Context().Err() != nil {
			continue
		}
		if wanted != "" && p.peerID != wanted && p.peerID != "host:"+wanted {
			continue
		}
		if isBetterHostFilePeer(p, matched) {
			matched = p
		}
	}
	h.filePeersMu.Unlock()

	if matched == nil {
		return nil, "", errors.New("当前没有在线的远控连接")
	}
	name, _ := h.resolveFilePeerDisplayInfo(matched.peerFP)
	return matched, name, nil
}

func makeFilePipeErrorResponse(err error) PipeResponse {
	return PipeResponse{
		OK:    false,
		Error: err.Error(),
		FileResp: &FilePipeResponse{
			Unsupported:      IsFileTransferUnsupported(err),
			PermissionDenied: IsFilePermissionDenied(err) || isPermissionError(err),
		},
	}
}

func (h *HostService) handleFilePipeRequest(req PipeRequest) PipeResponse {
	if h == nil || h.hostFileHub == nil {
		return PipeResponse{OK: false, Error: "被控端文件传输模块未初始化"}
	}
	fReq := FilePipeRequest{}
	if req.FileReq != nil {
		fReq = *req.FileReq
	}

	switch req.Action {
	case PipeActionFilePeers:
		return PipeResponse{
			OK:       true,
			FileResp: &FilePipeResponse{Peers: h.ActiveFilePeers()},
		}
	case PipeActionFileTransfers:
		return PipeResponse{
			OK:       true,
			FileResp: &FilePipeResponse{Tasks: h.hostFileHub.ListTransfers()},
		}
	case PipeActionFileCancelTransfer:
		ok := h.hostFileHub.CancelTransfer(fReq.TaskID)
		if !ok {
			return PipeResponse{OK: false, Error: "未找到对应传输任务"}
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{}}
	case PipeActionFileClearTransfers:
		h.hostFileHub.ClearFinishedTransfers()
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Tasks: h.hostFileHub.ListTransfers()}}
	case PipeActionFileRetryTransfer:
		var fallbackConn *quic.Conn
		if p, _, err := h.lookupActiveFilePeer(fReq.PeerID); err == nil {
			fallbackConn = p.conn
		}
		task, err := h.hostFileHub.RetryTransfer(fReq.TaskID, fallbackConn)
		if err != nil {
			return makeFilePipeErrorResponse(err)
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Task: &task}}
	}

	peer, peerName, err := h.lookupActiveFilePeer(fReq.PeerID)
	if err != nil {
		return PipeResponse{OK: false, Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileTransferRPCTimeout)
	defer cancel()

	switch req.Action {
	case PipeActionFileRoots:
		roots, rErr := RemoteFileRootsOnConn(ctx, peer.conn)
		if rErr != nil {
			return makeFilePipeErrorResponse(rErr)
		}
		return PipeResponse{
			OK: true,
			FileResp: &FilePipeResponse{
				Roots:            &roots,
				PermissionDenied: roots.PermissionDenied,
				PermissionHint:   roots.PermissionHint,
			},
		}
	case PipeActionFileList:
		lst, lErr := RemoteListDirOnConn(ctx, peer.conn, fReq.Path, fReq.ShowHidden)
		if lErr != nil {
			return makeFilePipeErrorResponse(lErr)
		}
		return PipeResponse{
			OK: true,
			FileResp: &FilePipeResponse{
				List:             &lst,
				PermissionDenied: lst.PermissionDenied,
				PermissionHint:   lst.PermissionHint,
			},
		}
	case PipeActionFileMkdir:
		base := fReq.ParentPath
		if base == "" {
			base = fReq.Path
		}
		ent, mErr := RemoteMkdirOnConn(ctx, peer.conn, base, fReq.Name)
		if mErr != nil {
			return makeFilePipeErrorResponse(mErr)
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Entry: &ent}}
	case PipeActionFileRename:
		ent, rErr := RemoteRenameOnConn(ctx, peer.conn, fReq.Path, fReq.NewName)
		if rErr != nil {
			return makeFilePipeErrorResponse(rErr)
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Entry: &ent}}
	case PipeActionFileDelete:
		cnt, dErr := RemoteDeleteOnConn(ctx, peer.conn, fReq.Paths)
		if dErr != nil {
			resp := makeFilePipeErrorResponse(dErr)
			resp.FileResp.Deleted = cnt
			return resp
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Deleted: cnt}}
	case PipeActionFileStartTransfer:
		var task FileTransferTask
		var tErr error
		if strings.EqualFold(strings.TrimSpace(req.FileDirection), "download") {
			task, tErr = h.hostFileHub.StartDownloadOnConn(peer.conn, peer.peerID, peerName, fReq.Paths, fReq.DestDir, fReq.ConflictPolicy)
		} else {
			task, tErr = h.hostFileHub.StartUploadOnConnWithSourceBridge(
				peer.conn,
				peer.peerID,
				peerName,
				fReq.Paths,
				fReq.DestDir,
				fReq.ConflictPolicy,
				fReq.SourceBridgeAddr,
				fReq.SourceBridgeToken,
			)
		}
		if tErr != nil {
			return makeFilePipeErrorResponse(tErr)
		}
		return PipeResponse{OK: true, FileResp: &FilePipeResponse{Task: &task}}
	default:
		return PipeResponse{OK: false, Error: fmt.Sprintf("host unsupported file pipe action: %s", req.Action)}
	}
}
