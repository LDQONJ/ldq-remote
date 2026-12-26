package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	defaultUpdateManifestURL = "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/update-manifest.json"
	defaultReleaseRepoURL    = "https://github.com/LDQONJ/ldq-remote/releases"
	updatePrefsFileName      = "update_prefs.json"
	autoUpdateCheckInterval  = 6 * time.Hour
	maxUpdateDownloadBytes   = 512 << 20 // 512 MiB safety cap
)

type UpdateAsset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type WindowsManifestTarget struct {
	Version     string       `json:"version"`
	Tag         string       `json:"tag"`
	PublishedAt string       `json:"publishedAt"`
	Notes       string       `json:"notes"`
	Setup       *UpdateAsset `json:"setup,omitempty"`
	RPM         *UpdateAsset `json:"rpm,omitempty"`
	Portable    *UpdateAsset `json:"portable,omitempty"`
	DMG         *UpdateAsset `json:"dmg,omitempty"`
}

type UpdateManifest struct {
	SchemaVersion int                              `json:"schemaVersion"`
	UpdatedAt     string                           `json:"updatedAt"`
	Repository    string                           `json:"repository"`
	Windows       map[string]WindowsManifestTarget `json:"windows"`
	Darwin        map[string]WindowsManifestTarget `json:"darwin,omitempty"`
	Linux         map[string]WindowsManifestTarget `json:"linux,omitempty"`
}

type AppUpdateStatus struct {
	CurrentVersion  string `json:"currentVersion"`
	Arch            string `json:"arch"`
	InstallMode     string `json:"installMode"` // "installer" | "portable"
	MirrorPrefix    string `json:"mirrorPrefix,omitempty"`
	Checking        bool   `json:"checking"`
	Downloading     bool   `json:"downloading"`
	Installing      bool   `json:"installing"`
	ProgressPct     int    `json:"progressPct"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	HasUpdate       bool   `json:"hasUpdate"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	LatestTag       string `json:"latestTag,omitempty"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	ReleaseNotes    string `json:"releaseNotes,omitempty"`
	PackageName     string `json:"packageName,omitempty"`
	DownloadURL     string `json:"downloadUrl,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	PackageSize     int64  `json:"packageSize,omitempty"`
	ReleasePageURL  string `json:"releasePageUrl,omitempty"`
	LastCheckedAtMs int64  `json:"lastCheckedAtMs,omitempty"`
	Error           string `json:"error,omitempty"`
}

type updatePreferences struct {
	MirrorPrefix    string `json:"mirrorPrefix,omitempty"`
	LastCheckedAtMs int64  `json:"lastCheckedAtMs,omitempty"`
}

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   []string
}

func stripVersionPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"windows-v", "darwin-v", "linux-v", "android-v", "relay-v", "windows-", "darwin-", "linux-", "android-", "relay-", "v", "V"} {
		if strings.HasPrefix(strings.ToLower(s), strings.ToLower(prefix)) {
			s = s[len(prefix):]
			break
		}
	}
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V"))
}

func parseSemver(raw string) (parsedSemver, bool) {
	clean := stripVersionPrefix(raw)
	if idx := strings.IndexByte(clean, '+'); idx >= 0 {
		clean = clean[:idx]
	}
	if clean == "" {
		return parsedSemver{}, false
	}
	var preParts []string
	core := clean
	if idx := strings.IndexByte(clean, '-'); idx >= 0 {
		preStr := strings.TrimSpace(clean[idx+1:])
		core = clean[:idx]
		if preStr != "" {
			preParts = strings.Split(preStr, ".")
		}
	}
	segs := strings.Split(core, ".")
	if len(segs) < 3 {
		return parsedSemver{}, false
	}
	maj, err1 := strconv.Atoi(segs[0])
	min, err2 := strconv.Atoi(segs[1])
	pat, err3 := strconv.Atoi(segs[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return parsedSemver{}, false
	}
	return parsedSemver{major: maj, minor: min, patch: pat, pre: preParts}, true
}

// CompareSemver returns -1 if current < candidate, 0 if equal, 1 if current > candidate.
func CompareSemver(current, candidate string) int {
	a, okA := parseSemver(current)
	b, okB := parseSemver(candidate)
	if !okA || !okB {
		sa := stripVersionPrefix(current)
		sb := stripVersionPrefix(candidate)
		if sa < sb {
			return -1
		}
		if sa > sb {
			return 1
		}
		return 0
	}
	if a.major != b.major {
		if a.major < b.major {
			return -1
		}
		return 1
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	if len(a.pre) == 0 && len(b.pre) == 0 {
		return 0
	}
	if len(a.pre) == 0 {
		return 1
	}
	if len(b.pre) == 0 {
		return -1
	}
	limit := len(a.pre)
	if len(b.pre) < limit {
		limit = len(b.pre)
	}
	for i := 0; i < limit; i++ {
		ai, bi := a.pre[i], b.pre[i]
		if ai == bi {
			continue
		}
		an, errA := strconv.Atoi(ai)
		bn, errB := strconv.Atoi(bi)
		switch {
		case errA == nil && errB == nil:
			if an < bn {
				return -1
			}
			return 1
		case errA == nil && errB != nil:
			return -1
		case errA != nil && errB == nil:
			return 1
		default:
			if ai < bi {
				return -1
			}
			return 1
		}
	}
	if len(a.pre) < len(b.pre) {
		return -1
	}
	if len(a.pre) > len(b.pre) {
		return 1
	}
	return 0
}

func NormalizeUpdateMirrorPrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("镜像地址格式无效: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return "", errors.New("镜像地址必须为有效的 http/https 地址")
	}
	if !strings.HasSuffix(trimmed, "/") {
		trimmed += "/"
	}
	return trimmed, nil
}

var builtInGitHubMirrors = []string{
	"https://gh-proxy.com/",
	"https://ghfast.top/",
	"https://githubproxy.cc/",
	"https://v6.gh-proxy.com/",
}

type githubFetchCandidate struct {
	URL          string
	MirrorPrefix string
}

func buildGitHubFetchCandidates(rawURL, customMirror, preferredMirror string) []githubFetchCandidate {
	cleanTarget := strings.TrimSpace(rawURL)
	if cleanTarget == "" {
		return nil
	}
	normCustom, err := NormalizeUpdateMirrorPrefix(customMirror)
	if err != nil {
		normCustom = ""
	}
	if !isGitHubHostedURL(cleanTarget) {
		return []githubFetchCandidate{{
			URL:          cleanTarget,
			MirrorPrefix: "",
		}}
	}

	seen := make(map[string]bool, len(builtInGitHubMirrors)+3)
	out := make([]githubFetchCandidate, 0, len(builtInGitHubMirrors)+3)
	addPrefix := func(rawPrefix string) {
		p := strings.TrimSpace(rawPrefix)
		if p != "" {
			norm, nErr := NormalizeUpdateMirrorPrefix(p)
			if nErr != nil || norm == "" {
				return
			}
			p = norm
		}
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, githubFetchCandidate{
			URL:          resolveMirroredURL(cleanTarget, p),
			MirrorPrefix: p,
		})
	}

	if normCustom != "" {
		addPrefix(normCustom)
	}
	if strings.TrimSpace(preferredMirror) != "" {
		addPrefix(preferredMirror)
	}
	for _, m := range builtInGitHubMirrors {
		addPrefix(m)
	}
	addPrefix("")
	return out
}

func fetchWithGitHubMirrorFallback(
	candidates []githubFetchCandidate,
	client *http.Client,
	fallbackTimeout time.Duration,
	userAgent string,
	maxBytes int64,
	validate func([]byte) error,
) ([]byte, githubFetchCandidate, error) {
	if len(candidates) == 0 {
		return nil, githubFetchCandidate{}, errors.New("未提供可用的请求地址")
	}
	perAttemptTimeout := fallbackTimeout
	if len(candidates) > 1 {
		perAttemptTimeout = 6 * time.Second
	}
	if client == nil {
		client = &http.Client{Timeout: perAttemptTimeout}
	}

	var lastErr error
	for _, cand := range candidates {
		reqCtx, cancel := context.WithTimeout(context.Background(), perAttemptTimeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cand.URL, nil)
		if err != nil {
			cancel()
			lastErr = fmt.Errorf("构建请求失败: %w", err)
			continue
		}
		req.Header.Set("Accept", "application/json")
		if userAgent != "" {
			req.Header.Set("User-Agent", userAgent)
		}

		resp, doErr := client.Do(req)
		if doErr != nil {
			cancel()
			lastErr = fmt.Errorf("网络请求失败: %w", doErr)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		_ = resp.Body.Close()
		cancel()

		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		if readErr != nil {
			lastErr = fmt.Errorf("读取响应失败: %w", readErr)
			continue
		}
		if validate != nil {
			if vErr := validate(body); vErr != nil {
				lastErr = vErr
				continue
			}
		}
		return body, cand, nil
	}
	if lastErr == nil {
		lastErr = errors.New("所有候选线路均不可用")
	}
	return nil, githubFetchCandidate{}, lastErr
}

func resolveMirroredURL(rawURL, mirrorPrefix string) string {
	cleanTarget := strings.TrimSpace(rawURL)
	cleanMirror := strings.TrimSpace(mirrorPrefix)
	if cleanTarget == "" || cleanMirror == "" {
		return cleanTarget
	}
	if strings.HasPrefix(cleanTarget, cleanMirror) {
		return cleanTarget
	}
	if !strings.HasSuffix(cleanMirror, "/") {
		cleanMirror += "/"
	}
	return cleanMirror + cleanTarget
}

func sanitizeProcessTempDir() string {
	if stdruntime.GOOS == "windows" {
		return os.TempDir()
	}
	cur := strings.TrimSpace(os.Getenv("TMPDIR"))
	needReset := cur == "" || strings.Contains(cur, "PKInstallSandbox")
	if !needReset {
		if st, err := os.Stat(cur); err != nil || !st.IsDir() {
			needReset = true
		}
	}
	if needReset {
		_ = os.Unsetenv("TMPDIR")
		fallback := "/tmp"
		if st, err := os.Stat(fallback); err == nil && st.IsDir() {
			_ = os.Setenv("TMPDIR", fallback)
			return fallback
		}
		return os.TempDir()
	}
	return cur
}

func detectInstallModeFromExePath(exePath string) string {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "portable"
	}
	dir := filepath.Dir(trimmed)
	for _, marker := range []string{"ldq-uninstall.exe", "unins000.exe"} {
		if st, err := os.Stat(filepath.Join(dir, marker)); err == nil && !st.IsDir() {
			return "installer"
		}
	}
	if stdruntime.GOOS == "darwin" {
		clean := filepath.Clean(trimmed)
		if strings.HasPrefix(clean, "/Applications/") {
			return "installer"
		}
	}
	if stdruntime.GOOS == "linux" {
		if detectLinuxPackageFormat(trimmed) != "portable" {
			return "installer"
		}
	}
	return "portable"
}

func selectManifestTargetForOS(manifest UpdateManifest, goos, arch string) (WindowsManifestTarget, bool) {
	cleanOS := strings.ToLower(strings.TrimSpace(goos))
	if cleanOS == "darwin" {
		tgt, ok := manifest.Darwin[arch]
		return tgt, ok && strings.TrimSpace(tgt.Version) != ""
	}
	if cleanOS == "linux" {
		tgt, ok := manifest.Linux[arch]
		return tgt, ok && strings.TrimSpace(tgt.Version) != ""
	}
	tgt, ok := manifest.Windows[arch]
	return tgt, ok && strings.TrimSpace(tgt.Version) != ""
}

func selectPlatformUpdateAsset(target WindowsManifestTarget, goos, installMode string) *UpdateAsset {
	return selectPlatformUpdateAssetWithFormat(target, goos, installMode, "")
}

func selectPlatformUpdateAssetWithFormat(target WindowsManifestTarget, goos, installMode, linuxPkgFmt string) *UpdateAsset {
	cleanOS := strings.ToLower(strings.TrimSpace(goos))
	if cleanOS == "linux" {
		fmtKind := strings.ToLower(strings.TrimSpace(linuxPkgFmt))
		if fmtKind == "rpm" && target.RPM != nil && strings.TrimSpace(target.RPM.URL) != "" {
			return target.RPM
		}
		if (fmtKind == "deb" || strings.EqualFold(strings.TrimSpace(installMode), "installer")) &&
			target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
			return target.Setup
		}
		if target.Portable != nil && strings.TrimSpace(target.Portable.URL) != "" {
			return target.Portable
		}
		if target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
			return target.Setup
		}
		if target.RPM != nil && strings.TrimSpace(target.RPM.URL) != "" {
			return target.RPM
		}
		return nil
	}
	if cleanOS == "darwin" {
		if strings.EqualFold(strings.TrimSpace(installMode), "installer") &&
			target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
			return target.Setup
		}
		if target.DMG != nil && strings.TrimSpace(target.DMG.URL) != "" {
			return target.DMG
		}
		if target.Portable != nil && strings.TrimSpace(target.Portable.URL) != "" {
			return target.Portable
		}
		if target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
			return target.Setup
		}
		return nil
	}
	return selectWindowsAsset(target, installMode)
}

func selectWindowsAsset(target WindowsManifestTarget, installMode string) *UpdateAsset {
	if installMode == "installer" {
		if target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
			return target.Setup
		}
		if target.Portable != nil && strings.TrimSpace(target.Portable.URL) != "" {
			return target.Portable
		}
		return nil
	}
	if target.Portable != nil && strings.TrimSpace(target.Portable.URL) != "" {
		return target.Portable
	}
	if target.Setup != nil && strings.TrimSpace(target.Setup.URL) != "" {
		return target.Setup
	}
	return nil
}

func buildReleasePageURL(repo, tag string) string {
	cleanRepo := strings.TrimSpace(repo)
	if cleanRepo == "" {
		cleanRepo = "LDQONJ/ldq-remote"
	}
	cleanTag := strings.TrimSpace(tag)
	if cleanTag == "" {
		return fmt.Sprintf("https://github.com/%s/releases", cleanRepo)
	}
	return fmt.Sprintf("https://github.com/%s/releases/tag/%s", cleanRepo, url.PathEscape(cleanTag))
}

func (a *App) updatePrefsFilePath() string {
	return filepath.Join(a.resolveClientStateDir(), updatePrefsFileName)
}

func (a *App) loadUpdatePrefsLocked() updatePreferences {
	if a.updatePrefsLoaded {
		return a.updatePrefs
	}
	a.updatePrefsLoaded = true
	raw, err := os.ReadFile(a.updatePrefsFilePath())
	if err != nil {
		return a.updatePrefs
	}
	var prefs updatePreferences
	if err := json.Unmarshal(raw, &prefs); err == nil {
		if norm, nErr := NormalizeUpdateMirrorPrefix(prefs.MirrorPrefix); nErr == nil {
			prefs.MirrorPrefix = norm
		} else {
			prefs.MirrorPrefix = ""
		}
		a.updatePrefs = prefs
	}
	return a.updatePrefs
}

func (a *App) saveUpdatePrefsLocked(prefs updatePreferences) error {
	a.updatePrefs = prefs
	a.updatePrefsLoaded = true
	stateDir := a.resolveClientStateDir()
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	path := a.updatePrefsFilePath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *App) initBaseUpdateStatusLocked() {
	prefs := a.loadUpdatePrefsLocked()
	exePath, _ := os.Executable()
	mode := detectInstallModeFromExePath(exePath)
	a.updateState.CurrentVersion = stripVersionPrefix(appVersion)
	if a.updateState.CurrentVersion == "" {
		a.updateState.CurrentVersion = "0.1.0"
	}
	a.updateState.Arch = stdruntime.GOARCH
	a.updateState.InstallMode = mode
	a.updateState.MirrorPrefix = prefs.MirrorPrefix
	a.updateState.LastCheckedAtMs = prefs.LastCheckedAtMs
	if a.updateState.ReleasePageURL == "" {
		a.updateState.ReleasePageURL = defaultReleaseRepoURL
	}
}

func (a *App) emitUpdateStateEvent(st AppUpdateStatus) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "ldq:update-state", st)
	}
}

func (a *App) getUpdateHTTPClient(timeout time.Duration) *http.Client {
	if a.updateHTTPClient != nil {
		return a.updateHTTPClient
	}
	return &http.Client{Timeout: timeout}
}

func (a *App) effectiveManifestURL() string {
	if strings.TrimSpace(a.updateManifestURL) != "" {
		return strings.TrimSpace(a.updateManifestURL)
	}
	if envURL := strings.TrimSpace(os.Getenv("LDQ_UPDATE_MANIFEST_URL")); envURL != "" {
		return envURL
	}
	return defaultUpdateManifestURL
}

func (a *App) GetAppUpdateStatus() AppUpdateStatus {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	a.initBaseUpdateStatusLocked()
	return a.updateState
}

func (a *App) SetUpdateMirrorPrefix(prefix string) (AppUpdateStatus, error) {
	norm, err := NormalizeUpdateMirrorPrefix(prefix)
	if err != nil {
		return AppUpdateStatus{}, err
	}
	a.updateMu.Lock()
	a.initBaseUpdateStatusLocked()
	prefs := a.loadUpdatePrefsLocked()
	prefs.MirrorPrefix = norm
	saveErr := a.saveUpdatePrefsLocked(prefs)
	a.updateState.MirrorPrefix = norm
	a.lastGoodMirror = ""
	st := a.updateState
	a.updateMu.Unlock()
	if saveErr != nil {
		return st, saveErr
	}
	a.emitUpdateStateEvent(st)
	return st, nil
}

func (a *App) CheckAppUpdate(manual bool) (AppUpdateStatus, error) {
	a.updateMu.Lock()
	a.initBaseUpdateStatusLocked()
	if a.updateState.Downloading || a.updateState.Installing || a.updateState.Checking {
		st := a.updateState
		a.updateMu.Unlock()
		return st, nil
	}
	a.updateState.Checking = true
	a.updateState.Error = ""
	mirrorPrefix := a.updateState.MirrorPrefix
	preferredMirror := a.lastGoodMirror
	installMode := a.updateState.InstallMode
	arch := a.updateState.Arch
	currentVer := a.updateState.CurrentVersion
	stProgress := a.updateState
	a.updateMu.Unlock()
	a.emitUpdateStateEvent(stProgress)

	candidates := buildGitHubFetchCandidates(a.effectiveManifestURL(), mirrorPrefix, preferredMirror)
	var manifest UpdateManifest
	var target WindowsManifestTarget
	_, usedCand, fetchErr := fetchWithGitHubMirrorFallback(
		candidates,
		a.updateHTTPClient,
		15*time.Second,
		"ldq-remote/"+currentVer,
		2<<20,
		func(body []byte) error {
			var parsed UpdateManifest
			if err := json.Unmarshal(body, &parsed); err != nil {
				return fmt.Errorf("解析更新清单失败: %w", err)
			}
			tgt, ok := selectManifestTargetForOS(parsed, stdruntime.GOOS, arch)
			if !ok {
				return fmt.Errorf("更新清单未包含当前平台/架构 (%s/%s) 的发布信息", stdruntime.GOOS, arch)
			}
			manifest = parsed
			target = tgt
			return nil
		},
	)
	if fetchErr != nil {
		return a.finishCheckWithErr(fmt.Sprintf("检查更新失败: %v", fetchErr), manual)
	}

	exePath, _ := os.Executable()
	linuxPkgFmt := ""
	if stdruntime.GOOS == "linux" {
		linuxPkgFmt = detectLinuxPackageFormat(exePath)
	}
	asset := selectPlatformUpdateAssetWithFormat(target, stdruntime.GOOS, installMode, linuxPkgFmt)
	nowMs := time.Now().UnixMilli()
	latestClean := stripVersionPrefix(target.Version)
	hasUpdate := CompareSemver(currentVer, latestClean) < 0

	a.updateMu.Lock()
	if usedCand.MirrorPrefix != "" {
		a.lastGoodMirror = usedCand.MirrorPrefix
	}
	a.updateState.Checking = false
	a.updateState.Error = ""
	a.updateState.HasUpdate = hasUpdate
	a.updateState.LatestVersion = latestClean
	a.updateState.LatestTag = strings.TrimSpace(target.Tag)
	a.updateState.PublishedAt = strings.TrimSpace(target.PublishedAt)
	a.updateState.ReleaseNotes = strings.TrimSpace(target.Notes)
	a.updateState.ReleasePageURL = buildReleasePageURL(manifest.Repository, target.Tag)
	a.updateState.LastCheckedAtMs = nowMs
	if asset != nil {
		a.updateState.PackageName = asset.Name
		a.updateState.DownloadURL = asset.URL
		a.updateState.SHA256 = strings.ToLower(strings.TrimSpace(asset.SHA256))
		a.updateState.PackageSize = asset.Size
	} else {
		a.updateState.PackageName = ""
		a.updateState.DownloadURL = ""
		a.updateState.SHA256 = ""
		a.updateState.PackageSize = 0
	}
	prefs := a.loadUpdatePrefsLocked()
	prefs.LastCheckedAtMs = nowMs
	_ = a.saveUpdatePrefsLocked(prefs)
	out := a.updateState
	a.updateMu.Unlock()

	a.emitUpdateStateEvent(out)
	return out, nil
}

func (a *App) finishCheckWithErr(errMsg string, manual bool) (AppUpdateStatus, error) {
	a.updateMu.Lock()
	a.updateState.Checking = false
	a.updateState.Error = errMsg
	out := a.updateState
	a.updateMu.Unlock()
	a.emitUpdateStateEvent(out)
	if manual {
		return out, errors.New(errMsg)
	}
	return out, nil
}

func (a *App) InstallAppUpdate() (AppUpdateStatus, error) {
	a.updateMu.Lock()
	a.initBaseUpdateStatusLocked()
	if a.updateState.Downloading || a.updateState.Installing {
		st := a.updateState
		a.updateMu.Unlock()
		return st, errors.New("当前正在下载或安装更新，请稍候")
	}
	needCheck := !a.updateState.HasUpdate || strings.TrimSpace(a.updateState.DownloadURL) == ""
	a.updateMu.Unlock()

	if needCheck {
		st, err := a.CheckAppUpdate(true)
		if err != nil {
			return st, err
		}
		if !st.HasUpdate {
			return st, nil
		}
	}

	a.updateMu.Lock()
	stSnapshot := a.updateState
	if strings.TrimSpace(stSnapshot.DownloadURL) == "" {
		a.updateMu.Unlock()
		return stSnapshot, errors.New("未找到当前架构的可用安装包下载链接")
	}
	if len(strings.TrimSpace(stSnapshot.SHA256)) != 64 {
		a.updateMu.Unlock()
		return stSnapshot, errors.New("更新清单缺少有效的 SHA-256 校验值，出于安全考虑已禁止下载")
	}
	a.updateState.Downloading = true
	a.updateState.Installing = false
	a.updateState.Error = ""
	a.updateState.ProgressPct = 0
	a.updateState.DownloadedBytes = 0
	a.updateState.TotalBytes = stSnapshot.PackageSize
	preferredMirror := a.lastGoodMirror
	dlStartState := a.updateState
	a.updateMu.Unlock()
	a.emitUpdateStateEvent(dlStartState)

	downloadCandidates := buildGitHubFetchCandidates(stSnapshot.DownloadURL, stSnapshot.MirrorPrefix, preferredMirror)
	sanitizeProcessTempDir()
	tempDir, err := os.MkdirTemp("", "ldq-remote-update-*")
	if err != nil {
		return a.finishInstallWithErr(fmt.Sprintf("创建临时更新目录失败: %v", err))
	}
	safeName := filepath.Base(stSnapshot.PackageName)
	if safeName == "." || safeName == "" {
		safeName = "ldq-remote-update.bin"
	}
	destPath := filepath.Join(tempDir, safeName)

	var dlErr error
	var succeededCand githubFetchCandidate
	for idx, cand := range downloadCandidates {
		if idx > 0 {
			_ = os.Remove(destPath)
			a.updateMu.Lock()
			a.updateState.ProgressPct = 0
			a.updateState.DownloadedBytes = 0
			resetState := a.updateState
			a.updateMu.Unlock()
			a.emitUpdateStateEvent(resetState)
		}
		dlErr = a.downloadAndVerifyFile(cand.URL, destPath, stSnapshot.SHA256, stSnapshot.PackageSize)
		if dlErr == nil {
			succeededCand = cand
			break
		}
	}
	if dlErr != nil {
		_ = os.RemoveAll(tempDir)
		return a.finishInstallWithErr(dlErr.Error())
	}
	if succeededCand.MirrorPrefix != "" {
		a.updateMu.Lock()
		a.lastGoodMirror = succeededCand.MirrorPrefix
		a.updateMu.Unlock()
	}

	a.updateMu.Lock()
	a.updateState.Downloading = false
	a.updateState.Installing = true
	a.updateState.ProgressPct = 100
	instState := a.updateState
	a.updateMu.Unlock()
	a.emitUpdateStateEvent(instState)

	lowerName := strings.ToLower(safeName)
	if strings.HasSuffix(lowerName, ".zip") {
		stagingDir := filepath.Join(tempDir, "extracted")
		if exErr := extractPortableZip(destPath, stagingDir); exErr != nil {
			_ = os.RemoveAll(tempDir)
			return a.finishInstallWithErr(fmt.Sprintf("解压便携更新包失败: %v", exErr))
		}
		exePath, _ := os.Executable()
		appDir := filepath.Dir(exePath)
		updateRelaunchMinimized.Store(!a.windowVisible.Load())
		applyFn := a.updateExecPortable
		if applyFn == nil {
			applyFn = launchPortableSelfUpdater
		}
		if err := applyFn(stagingDir, appDir); err != nil {
			_ = os.RemoveAll(tempDir)
			return a.finishInstallWithErr(fmt.Sprintf("启动便携更新程序失败: %v", err))
		}
		a.notifyServiceUpdatingBestEffort()
		if a.updateExecPortable == nil {
			go func() {
				time.Sleep(350 * time.Millisecond)
				a.QuitApp()
			}()
		}
		return a.GetAppUpdateStatus(), nil
	}

	updateRelaunchMinimized.Store(!a.windowVisible.Load())
	execFn := a.updateExecInstaller
	if execFn == nil {
		execFn = launchSilentSetupInstaller
	}
	if err := execFn(destPath); err != nil {
		return a.finishInstallWithErr(fmt.Sprintf("启动安装程序失败: %v", err))
	}
	// Native Windows setup performs stage-first extraction & SHA-256 verification before
	// calling `service notify-updating` and closing running processes, so keep the service
	// and desktop alive until cutover begins.
	if !installerHandlesGracefulCutover() {
		a.notifyServiceUpdatingBestEffort()
		if a.updateExecInstaller == nil {
			go func() {
				time.Sleep(350 * time.Millisecond)
				a.QuitApp()
			}()
		}
	}
	return a.GetAppUpdateStatus(), nil
}

func (a *App) finishInstallWithErr(errMsg string) (AppUpdateStatus, error) {
	a.updateMu.Lock()
	a.updateState.Downloading = false
	a.updateState.Installing = false
	a.updateState.Error = errMsg
	out := a.updateState
	a.updateMu.Unlock()
	a.emitUpdateStateEvent(out)
	return out, errors.New(errMsg)
}

func (a *App) downloadAndVerifyFile(fileURL, destPath, expectedSHA256 string, expectedSize int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return fmt.Errorf("构建下载请求失败: %w", err)
	}
	req.Header.Set("User-Agent", "ldq-remote/"+stripVersionPrefix(appVersion))

	resp, err := a.getUpdateHTTPClient(10 * time.Minute).Do(req)
	if err != nil {
		return fmt.Errorf("下载更新包失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新包失败 (HTTP %d)", resp.StatusCode)
	}

	totalBytes := expectedSize
	if resp.ContentLength > 0 {
		totalBytes = resp.ContentLength
	}

	outFile, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("创建更新缓存文件失败: %w", err)
	}
	defer outFile.Close()

	hasher := sha256.New()
	var downloaded int64
	lastEmit := time.Now()
	buf := make([]byte, 64*1024)
	limitedReader := io.LimitReader(resp.Body, maxUpdateDownloadBytes+1)

	for {
		n, rErr := limitedReader.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxUpdateDownloadBytes {
				return errors.New("更新包大小超出安全限制")
			}
			if _, wErr := outFile.Write(buf[:n]); wErr != nil {
				return fmt.Errorf("写入更新文件失败: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])

			if time.Since(lastEmit) >= 150*time.Millisecond || rErr == io.EOF {
				lastEmit = time.Now()
				pct := 0
				if totalBytes > 0 {
					pct = int(downloaded * 100 / totalBytes)
					if pct > 100 {
						pct = 100
					}
				}
				a.updateMu.Lock()
				a.updateState.DownloadedBytes = downloaded
				a.updateState.TotalBytes = totalBytes
				a.updateState.ProgressPct = pct
				snap := a.updateState
				a.updateMu.Unlock()
				a.emitUpdateStateEvent(snap)
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return fmt.Errorf("下载更新中断: %w", rErr)
		}
	}

	if err := outFile.Sync(); err != nil {
		return fmt.Errorf("刷新更新文件失败: %w", err)
	}

	actualHex := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if !strings.EqualFold(actualHex, strings.TrimSpace(expectedSHA256)) {
		return fmt.Errorf("安装包 SHA-256 校验失败（期望 %s，实际 %s），已取消更新", expectedSHA256, actualHex)
	}
	return nil
}

func (a *App) notifyServiceUpdatingBestEffort() {
	if strings.TrimSpace(a.pipeName) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	_, _ = tunnel.CallControlPipe(ctx, a.pipeName, tunnel.PipeRequest{Action: tunnel.PipeActionHostUpdating})
}

func extractPortableZip(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return err
	}

	prefix := absDest + string(os.PathSeparator)
	for _, f := range r.File {
		cleanRel := filepath.Clean(strings.ReplaceAll(f.Name, "/", string(os.PathSeparator)))
		if cleanRel == "." || cleanRel == "" {
			continue
		}
		if filepath.IsAbs(cleanRel) || strings.HasPrefix(cleanRel, "..") {
			return fmt.Errorf("非法压缩包路径: %s", f.Name)
		}
		targetPath := filepath.Join(absDest, cleanRel)
		if !strings.HasPrefix(targetPath, prefix) && targetPath != absDest {
			return fmt.Errorf("压缩包路径越界: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, readErr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if readErr != nil {
				return readErr
			}
			linkRaw := string(linkBytes)
			linkTarget := strings.ReplaceAll(linkRaw, "/", string(os.PathSeparator))
			if strings.TrimSpace(linkRaw) == "" || filepath.IsAbs(linkTarget) {
				return fmt.Errorf("非法压缩包符号链接: %s -> %s", f.Name, linkRaw)
			}
			resolvedTarget := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
			if !strings.HasPrefix(resolvedTarget, prefix) && resolvedTarget != absDest {
				return fmt.Errorf("压缩包符号链接越界: %s -> %s", f.Name, linkRaw)
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(linkRaw, targetPath); err != nil {
				return err
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxUpdateDownloadBytes))
		closeOutErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
	}
	return nil
}

func hasPortableExecutableInDir(dir string) bool {
	for _, name := range []string{"ldq-remote.exe", "ldq-remote"} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func locatePortablePayloadDir(stagingDir string) string {
	if hasPortableExecutableInDir(stagingDir) {
		return stagingDir
	}
	entries, err := os.ReadDir(stagingDir)
	if err != nil {
		return stagingDir
	}
	for _, ent := range entries {
		if ent.IsDir() {
			sub := filepath.Join(stagingDir, ent.Name())
			if hasPortableExecutableInDir(sub) {
				return sub
			}
		}
	}
	return stagingDir
}

func (a *App) OpenUpdateReleasePage() error {
	a.updateMu.Lock()
	a.initBaseUpdateStatusLocked()
	targetURL := a.updateState.ReleasePageURL
	a.updateMu.Unlock()
	if strings.TrimSpace(targetURL) == "" {
		targetURL = defaultReleaseRepoURL
	}
	parsed, err := url.Parse(targetURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return errors.New("无效的发布页链接")
	}
	if a.ctx != nil {
		runtime.BrowserOpenURL(a.ctx, targetURL)
		return nil
	}
	return openUpdateURLFallback(targetURL)
}

func (a *App) triggerStartupUpdateCheck() {
	a.updateMu.Lock()
	a.initBaseUpdateStatusLocked()
	lastAt := a.updateState.LastCheckedAtMs
	a.updateMu.Unlock()

	if lastAt > 0 && time.Since(time.UnixMilli(lastAt)) < autoUpdateCheckInterval {
		return
	}
	time.Sleep(4 * time.Second)
	_, _ = a.CheckAppUpdate(false)
}
