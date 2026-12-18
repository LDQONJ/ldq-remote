package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const fileSourceBridgeTokenHeader = "X-Ldq-Bridge-Token"

// LocalFileSourceBridge serves authorized local file walks and read-only streams over
// loopback HTTP so a privileged daemon restricted by OS TCC (e.g. macOS LaunchDaemon)
// can read user-selected Desktop/Documents/Downloads files via the foreground desktop app.
type LocalFileSourceBridge struct {
	addr   string
	token  string
	ln     net.Listener
	server *http.Server

	mu           sync.RWMutex
	allowedRoots map[string]struct{}
	closed       bool
}

type fileBridgeWalkRequest struct {
	Paths []string `json:"paths"`
}

// StartLocalFileSourceBridge starts an authenticated loopback bridge bound to 127.0.0.1:0.
func StartLocalFileSourceBridge() (*LocalFileSourceBridge, error) {
	var rawTok [32]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return nil, fmt.Errorf("生成文件桥接令牌失败: %w", err)
	}
	token := hex.EncodeToString(rawTok[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本地文件桥接监听失败: %w", err)
	}

	b := &LocalFileSourceBridge{
		addr:         ln.Addr().String(),
		token:        token,
		ln:           ln,
		allowedRoots: make(map[string]struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/walk", b.handleWalk)
	mux.HandleFunc("/open", b.handleOpen)

	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = b.server.Serve(ln)
	}()
	return b, nil
}

func (b *LocalFileSourceBridge) Addr() string {
	if b == nil {
		return ""
	}
	return b.addr
}

func (b *LocalFileSourceBridge) Token() string {
	if b == nil {
		return ""
	}
	return b.token
}

func (b *LocalFileSourceBridge) AllowPaths(paths []string) {
	if b == nil || len(paths) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if b.allowedRoots == nil {
		b.allowedRoots = make(map[string]struct{})
	}
	for _, raw := range paths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean != "" && clean != "." {
			b.allowedRoots[clean] = struct{}{}
		}
	}
}

func (b *LocalFileSourceBridge) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	srv := b.server
	b.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
	return nil
}

func (b *LocalFileSourceBridge) isAuthorizedToken(got string) bool {
	if b == nil || b.token == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(b.token)) == 1
}

func isPathWithinRoot(root, target string) bool {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	evalRoot, errR := filepath.EvalSymlinks(cleanRoot)
	evalTarget, errT := filepath.EvalSymlinks(cleanTarget)
	if errR == nil && errT == nil {
		evalRel, errRel := filepath.Rel(evalRoot, evalTarget)
		if errRel != nil || evalRel == ".." || strings.HasPrefix(evalRel, ".."+string(filepath.Separator)) || filepath.IsAbs(evalRel) {
			return false
		}
	}
	return true
}

func (b *LocalFileSourceBridge) authorizePath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	clean := filepath.Clean(trimmed)
	if clean == "" || clean == "." {
		return "", false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for root := range b.allowedRoots {
		if isPathWithinRoot(root, clean) {
			return clean, true
		}
	}
	return "", false
}

func (b *LocalFileSourceBridge) handleWalk(w http.ResponseWriter, r *http.Request) {
	if !b.isAuthorizedToken(r.Header.Get(fileSourceBridgeTokenHeader)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req fileBridgeWalkRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(req.Paths) == 0 {
		http.Error(w, "empty paths", http.StatusBadRequest)
		return
	}
	cleaned := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		authPath, ok := b.authorizePath(p)
		if !ok {
			http.Error(w, "path not authorized", http.StatusForbidden)
			return
		}
		cleaned = append(cleaned, authPath)
	}
	walkRes, err := localWalkPaths(cleaned)
	if err != nil {
		status := http.StatusInternalServerError
		if isPermissionError(err) || IsFilePermissionDenied(err) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(walkRes)
}

func (b *LocalFileSourceBridge) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !b.isAuthorizedToken(r.Header.Get(fileSourceBridgeTokenHeader)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	authPath, ok := b.authorizePath(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "path not authorized", http.StatusForbidden)
		return
	}
	f, err := os.Open(authPath)
	if err != nil {
		status := http.StatusInternalServerError
		if os.IsNotExist(err) {
			status = http.StatusNotFound
		} else if isPermissionError(err) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

type localFileSourceBridgeClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

func newLocalFileSourceBridgeClient(addr, token string) *localFileSourceBridgeClient {
	cleanAddr := strings.TrimSpace(addr)
	cleanToken := strings.TrimSpace(token)
	if cleanAddr == "" || cleanToken == "" {
		return nil
	}
	return &localFileSourceBridgeClient{
		baseURL: "http://" + cleanAddr,
		token:   cleanToken,
		httpClient: &http.Client{
			Timeout: 0,
			Transport: &http.Transport{
				Proxy: nil,
			},
		},
	}
}

func (c *localFileSourceBridgeClient) Walk(ctx context.Context, paths []string) (fileWalkResult, error) {
	if c == nil {
		return fileWalkResult{}, errors.New("bridge unavailable")
	}
	body, err := json.Marshal(fileBridgeWalkRequest{Paths: paths})
	if err != nil {
		return fileWalkResult{}, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, fileTransferRPCTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/walk", bytes.NewReader(body))
	if err != nil {
		return fileWalkResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(fileSourceBridgeTokenHeader, c.token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fileWalkResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := strings.TrimSpace(string(rawErr))
		if msg == "" {
			msg = resp.Status
		}
		if resp.StatusCode == http.StatusForbidden {
			return fileWalkResult{}, fmt.Errorf("%w: %s", ErrFilePermissionDenied, msg)
		}
		return fileWalkResult{}, errors.New(msg)
	}
	var out fileWalkResult
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fileWalkResult{}, err
	}
	return out, nil
}

func (c *localFileSourceBridgeClient) Open(ctx context.Context, sourcePath string) (io.ReadCloser, error) {
	if c == nil {
		return nil, errors.New("bridge unavailable")
	}
	endpoint := c.baseURL + "/open?path=" + url.QueryEscape(sourcePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(fileSourceBridgeTokenHeader, c.token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		msg := strings.TrimSpace(string(rawErr))
		if msg == "" {
			msg = resp.Status
		}
		return nil, errors.New(msg)
	}
	return resp.Body, nil
}
