package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func TestCompareSemverAndMirrorNormalization(t *testing.T) {
	if CompareSemver("0.1.0", "0.1.1") >= 0 {
		t.Fatalf("expected 0.1.0 < 0.1.1")
	}
	if CompareSemver("v0.2.0-beta.1", "0.2.0-beta.2") >= 0 {
		t.Fatalf("expected 0.2.0-beta.1 < 0.2.0-beta.2")
	}
	if CompareSemver("0.2.0-rc.1", "0.2.0") >= 0 {
		t.Fatalf("expected prerelease < stable")
	}
	if CompareSemver("windows-v0.2.0", "0.2.0") != 0 {
		t.Fatalf("expected windows-v0.2.0 == 0.2.0")
	}
	if CompareSemver("0.3.0", "0.2.9") <= 0 {
		t.Fatalf("expected 0.3.0 > 0.2.9")
	}

	norm, err := NormalizeUpdateMirrorPrefix("ghfast.top")
	if err != nil || norm != "https://ghfast.top/" {
		t.Fatalf("NormalizeUpdateMirrorPrefix failed: norm=%q err=%v", norm, err)
	}
	if wrapped := resolveMirroredURL("https://github.com/a/b", norm); wrapped != "https://ghfast.top/https://github.com/a/b" {
		t.Fatalf("unexpected mirrored url: %q", wrapped)
	}
	if _, err := NormalizeUpdateMirrorPrefix("ftp://invalid.example"); err == nil {
		t.Fatalf("expected non-http scheme error")
	}

	tmpDir := t.TempDir()
	portableExe := filepath.Join(tmpDir, "portable", "ldq-remote.exe")
	if err := os.MkdirAll(filepath.Dir(portableExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if mode := detectInstallModeFromExePath(portableExe); mode != "portable" {
		t.Fatalf("expected portable mode, got %q", mode)
	}
	instDir := filepath.Join(tmpDir, "installed")
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instDir, "unins000.exe"), []byte("unins"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mode := detectInstallModeFromExePath(filepath.Join(instDir, "ldq-remote.exe")); mode != "installer" {
		t.Fatalf("expected legacy unins000.exe installer mode, got %q", mode)
	}

	newInstDir := filepath.Join(tmpDir, "installed-native")
	if err := os.MkdirAll(newInstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newInstDir, "ldq-uninstall.exe"), []byte("unins"), 0o644); err != nil {
		t.Fatal(err)
	}
	if mode := detectInstallModeFromExePath(filepath.Join(newInstDir, "ldq-remote.exe")); mode != "installer" {
		t.Fatalf("expected native ldq-uninstall.exe installer mode, got %q", mode)
	}
}

func TestSanitizeProcessTempDirResetsMissingOrSandboxPath(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		return
	}
	origTMP := os.Getenv("TMPDIR")
	defer func() {
		if origTMP != "" {
			_ = os.Setenv("TMPDIR", origTMP)
		} else {
			_ = os.Unsetenv("TMPDIR")
		}
	}()

	_ = os.Setenv("TMPDIR", "/private/tmp/PKInstallSandbox.missing/tmp")
	got := sanitizeProcessTempDir()
	if got == "" || strings.Contains(got, "PKInstallSandbox") {
		t.Fatalf("expected stale PKInstallSandbox TMPDIR reset, got %q", got)
	}
	dir, err := os.MkdirTemp("", "ldq-sanitize-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed after sanitizeProcessTempDir: %v", err)
	}
	_ = os.RemoveAll(dir)
}

func TestCheckAndInstallWindowsUpdateOverLocalHTTP(t *testing.T) {
	origVer := appVersion
	appVersion = "v0.1.0"
	defer func() { appVersion = origVer }()

	setupPayload := []byte("fake-setup-installer-binary-v0.2.0")
	setupSum := sha256.Sum256(setupPayload)
	setupSHA := hex.EncodeToString(setupSum[:])

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zf, err := zw.Create("ldq-remote-v0.2.0-windows-" + stdruntime.GOARCH + "/ldq-remote.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zf.Write([]byte("new-portable-exe"))
	_ = zw.Close()
	portableBytes := zipBuf.Bytes()
	portSum := sha256.Sum256(portableBytes)
	portSHA := hex.EncodeToString(portSum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			tgtMap := map[string]WindowsManifestTarget{
				stdruntime.GOARCH: {
					Version:     "0.2.0",
					Tag:         "windows-v0.2.0",
					PublishedAt: "2026-12-01T10:00:00Z",
					Notes:       "Windows 单独更新说明",
					Setup: &UpdateAsset{
						Name:   "ldq-remote-v0.2.0-windows-" + stdruntime.GOARCH + "-setup.exe",
						URL:    srvURL + "/setup.exe",
						SHA256: setupSHA,
						Size:   int64(len(setupPayload)),
					},
					Portable: &UpdateAsset{
						Name:   "ldq-remote-v0.2.0-windows-" + stdruntime.GOARCH + "-portable.zip",
						URL:    srvURL + "/portable.zip",
						SHA256: portSHA,
						Size:   int64(len(portableBytes)),
					},
				},
			}
			m := UpdateManifest{
				SchemaVersion: 1,
				Repository:    "LDQONJ/ldq-remote",
				Windows:       tgtMap,
				Darwin:        tgtMap,
				Linux:         tgtMap,
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/setup.exe":
			_, _ = w.Write(setupPayload)
		case "/portable.zip":
			_, _ = w.Write(portableBytes)
		case "/bad-sha.json":
			badMap := map[string]WindowsManifestTarget{
				stdruntime.GOARCH: {
					Version: "0.2.0",
					Tag:     "windows-v0.2.0",
					Portable: &UpdateAsset{
						Name:   "ldq-remote-v0.2.0-windows-" + stdruntime.GOARCH + "-portable.zip",
						URL:    srvURL + "/portable.zip",
						SHA256: strings.Repeat("0", 64),
						Size:   int64(len(portableBytes)),
					},
				},
			}
			m := UpdateManifest{
				SchemaVersion: 1,
				Repository:    "LDQONJ/ldq-remote",
				Windows:       badMap,
				Darwin:        badMap,
				Linux:         badMap,
			}
			_ = json.NewEncoder(w).Encode(m)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	// 1. Check & apply portable update (using injected portable executor hook).
	var executedStaging string
	app := &App{
		pipeName:          `\\.\pipe\ldq-update-test-nonexistent`,
		stateDirOverride:  t.TempDir(),
		updateManifestURL: srvURL + "/manifest.json",
		updateHTTPClient:  srv.Client(),
		updateExecPortable: func(stagingDir, appDir string) error {
			executedStaging = locatePortablePayloadDir(stagingDir)
			if _, statErr := os.Stat(filepath.Join(executedStaging, "ldq-remote.exe")); statErr != nil {
				return statErr
			}
			return nil
		},
	}

	st, err := app.CheckAppUpdate(true)
	if err != nil {
		t.Fatalf("CheckAppUpdate: %v", err)
	}
	if !st.HasUpdate || st.LatestVersion != "0.2.0" || st.ReleaseNotes != "Windows 单独更新说明" {
		t.Fatalf("unexpected check result: %+v", st)
	}

	if _, err := app.InstallAppUpdate(); err != nil {
		t.Fatalf("InstallAppUpdate(portable): %v", err)
	}
	if executedStaging == "" {
		t.Fatalf("expected portable updater hook to be invoked")
	}

	// 2. Reject update when SHA-256 checksum mismatches.
	badApp := &App{
		pipeName:          `\\.\pipe\ldq-update-test-nonexistent`,
		stateDirOverride:  t.TempDir(),
		updateManifestURL: srvURL + "/bad-sha.json",
		updateHTTPClient:  srv.Client(),
	}
	if _, err := badApp.InstallAppUpdate(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
}

func TestExtractPortableZipRejectsTraversal(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zf, err := zw.Create("../../evil.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zf.Write([]byte("bad"))
	_ = zw.Close()

	zipPath := filepath.Join(t.TempDir(), "traversal.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractPortableZip(zipPath, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatalf("expected path traversal rejection")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBuiltInGitHubMirrorAutoFallback(t *testing.T) {
	origVer := appVersion
	appVersion = "v0.1.0"
	defer func() { appVersion = origVer }()

	rawTarget := "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/update-manifest.json"
	cands := buildGitHubFetchCandidates(rawTarget, "", "")
	if len(cands) != len(builtInGitHubMirrors)+1 {
		t.Fatalf("expected %d candidates, got %d (%+v)", len(builtInGitHubMirrors)+1, len(cands), cands)
	}
	if cands[len(cands)-1].URL != rawTarget || cands[len(cands)-1].MirrorPrefix != "" {
		t.Fatalf("expected direct GitHub URL as final fallback, got %+v", cands[len(cands)-1])
	}
	if nonGH := buildGitHubFetchCandidates("https://cdn.example.net/manifest.json", "https://ghfast.top/", ""); len(nonGH) != 1 || nonGH[0].URL != "https://cdn.example.net/manifest.json" || nonGH[0].MirrorPrefix != "" {
		t.Fatalf("expected non-GitHub URL to bypass custom and built-in mirrors, got %+v", nonGH)
	}

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	zf, err := zw.Create("ldq-remote.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zf.Write([]byte("valid-mirror-payload"))
	_ = zw.Close()
	validZip := zipBuf.Bytes()
	validSum := sha256.Sum256(validZip)
	validSHA := hex.EncodeToString(validSum[:])

	mirrorTargetMap := map[string]WindowsManifestTarget{
		stdruntime.GOARCH: {
			Version: "0.3.0",
			Tag:     "windows-v0.3.0",
			Portable: &UpdateAsset{
				Name:   "ldq-remote-portable.zip",
				URL:    "https://github.com/LDQONJ/ldq-remote/releases/download/windows-v0.3.0/ldq-remote-portable.zip",
				SHA256: validSHA,
				Size:   int64(len(validZip)),
			},
		},
	}
	manifestBytes, _ := json.Marshal(UpdateManifest{
		SchemaVersion: 1,
		Repository:    "LDQONJ/ldq-remote",
		Windows:       mirrorTargetMap,
		Darwin:        mirrorTargetMap,
		Linux:         mirrorTargetMap,
	})

	var triedManifest []string
	var triedPackage []string
	app := &App{
		pipeName:          `\\.\pipe\ldq-update-fallback-nonexistent`,
		stateDirOverride:  t.TempDir(),
		updateManifestURL: rawTarget,
		updateExecPortable: func(stagingDir, appDir string) error {
			return nil
		},
		updateHTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := req.URL.String()
				makeResp := func(status int, body []byte) *http.Response {
					return &http.Response{
						StatusCode:    status,
						Body:          io.NopCloser(bytes.NewReader(body)),
						ContentLength: int64(len(body)),
						Header:        make(http.Header),
					}
				}
				if strings.Contains(u, "update-manifest.json") {
					triedManifest = append(triedManifest, req.URL.Host)
					switch req.URL.Host {
					case "gh-proxy.com":
						return makeResp(http.StatusBadGateway, []byte("bad gateway")), nil
					case "ghfast.top":
						return makeResp(http.StatusOK, []byte("<html>not json</html>")), nil
					case "githubproxy.cc":
						return makeResp(http.StatusOK, manifestBytes), nil
					}
				} else if strings.Contains(u, "ldq-remote-portable.zip") {
					triedPackage = append(triedPackage, req.URL.Host)
					// First try should reuse githubproxy.cc; force a SHA mismatch there to ensure package failover too!
					if req.URL.Host == "githubproxy.cc" {
						return makeResp(http.StatusOK, []byte("corrupted-zip-data")), nil
					}
					if req.URL.Host == "ghfast.top" {
						return makeResp(http.StatusOK, validZip), nil
					}
				}
				return makeResp(http.StatusServiceUnavailable, []byte("unavailable")), nil
			}),
		},
	}

	st, err := app.CheckAppUpdate(true)
	if err != nil {
		t.Fatalf("CheckAppUpdate expected fallback success, got %v", err)
	}
	if !st.HasUpdate || st.LatestVersion != "0.3.0" {
		t.Fatalf("unexpected manifest state after mirror fallback: %+v", st)
	}
	if len(triedManifest) != 3 || app.lastGoodMirror != "https://githubproxy.cc/" {
		t.Fatalf("expected 3 manifest attempts ending on githubproxy.cc, got tried=%v lastGood=%q", triedManifest, app.lastGoodMirror)
	}

	if _, err := app.InstallAppUpdate(); err != nil {
		t.Fatalf("InstallAppUpdate expected package failover on SHA mismatch to succeed, got %v (tried=%v)", err, triedPackage)
	}
	if app.lastGoodMirror != "https://ghfast.top/" {
		t.Fatalf("expected lastGoodMirror updated to ghfast.top after package fallback, got %q", app.lastGoodMirror)
	}
}

func TestSelectManifestTargetAndAssetForDarwin(t *testing.T) {
	if CompareSemver("darwin-v0.2.0", "0.2.0") != 0 {
		t.Fatalf("expected darwin-v0.2.0 == 0.2.0")
	}

	m := UpdateManifest{
		Darwin: map[string]WindowsManifestTarget{
			"arm64": {
				Version: "0.2.1",
				Tag:     "darwin-v0.2.1",
				Setup: &UpdateAsset{
					Name: "ldq-remote-v0.2.1-darwin-arm64.pkg",
					URL:  "https://example.invalid/ldq-remote-v0.2.1-darwin-arm64.pkg",
				},
				DMG: &UpdateAsset{
					Name: "ldq-remote-v0.2.1-darwin-arm64.dmg",
					URL:  "https://example.invalid/ldq-remote-v0.2.1-darwin-arm64.dmg",
				},
				Portable: &UpdateAsset{
					Name: "ldq-remote-v0.2.1-darwin-arm64.zip",
					URL:  "https://example.invalid/ldq-remote-v0.2.1-darwin-arm64.zip",
				},
			},
		},
	}
	tgt, ok := selectManifestTargetForOS(m, "darwin", "arm64")
	if !ok || tgt.Version != "0.2.1" {
		t.Fatalf("selectManifestTargetForOS(darwin/arm64) failed: ok=%v tgt=%+v", ok, tgt)
	}
	portableAsset := selectPlatformUpdateAsset(tgt, "darwin", "portable")
	if portableAsset == nil || !strings.HasSuffix(portableAsset.Name, ".dmg") {
		t.Fatalf("expected darwin portable asset selection to prefer DMG, got %+v", portableAsset)
	}
	installerAsset := selectPlatformUpdateAsset(tgt, "darwin", "installer")
	if installerAsset == nil || !strings.HasSuffix(installerAsset.Name, ".pkg") {
		t.Fatalf("expected darwin /Applications installer asset selection to prefer PKG, got %+v", installerAsset)
	}
}

func TestDarwinSelfUpdatePlanAndScriptGeneration(t *testing.T) {
	if got := classifyDarwinUpdatePackage("/tmp/ldq-remote-v0.2.0-darwin-arm64.dmg"); got != "dmg" {
		t.Fatalf("classify .dmg = %q", got)
	}
	if got := classifyDarwinUpdatePackage("/tmp/ldq-remote-v0.2.0-darwin-arm64.tar.gz"); got != "tar.gz" {
		t.Fatalf("classify .tar.gz = %q", got)
	}
	if got := classifyDarwinUpdatePackage("/tmp/ldq-remote-v0.2.0-darwin-arm64.pkg"); got != "pkg" {
		t.Fatalf("classify .pkg = %q", got)
	}
	if got := classifyDarwinUpdatePackage("/tmp/ldq-remote-portable.zip"); got != "zip" {
		t.Fatalf("classify .zip = %q", got)
	}

	wantApp := filepath.Join(string(filepath.Separator), "Applications", "LDQ远程.app")
	if got := resolveDarwinEnclosingAppBundle(filepath.Join(wantApp, "Contents", "MacOS", "ldq-remote")); got != wantApp {
		t.Fatalf("resolveDarwinEnclosingAppBundle(exe) = %q, want %q", got, wantApp)
	}
	if got := resolveDarwinEnclosingAppBundle("/usr/local/bin/ldq-remote"); got != "" {
		t.Fatalf("expected non-bundle binary to return empty, got %q", got)
	}

	if shouldRequireAdminForDarwinUpdate("dmg", 501, false, false, true) {
		t.Fatalf("standalone user-writable dmg update should not require admin")
	}
	if !shouldRequireAdminForDarwinUpdate("dmg", 501, true, false, true) {
		t.Fatalf("system daemon present must require admin")
	}
	if !shouldRequireAdminForDarwinUpdate("pkg", 501, false, false, true) {
		t.Fatalf("pkg installer must require admin")
	}
	if !shouldRequireAdminForDarwinUpdate("zip", 501, false, false, false) {
		t.Fatalf("non-writable target bundle must require admin")
	}

	script := buildDarwinSelfUpdateScript(darwinUpdatePlan{
		PkgKind:       "dmg",
		PkgPath:       "/tmp/upd/LDQ远程'test.dmg",
		CleanupDir:    "/tmp/upd",
		TargetAppPath: "/Applications/LDQ远程.app",
		AppPID:        4321,
		ConsoleUID:    501,
		ConsoleUser:   "alice",
		ConsoleHome:   "/Users/alice",
		WasMinimized:  true,
		NeedsAdmin:    true,
		LogPath:       "/Library/Logs/ldq-remote/update.log",
	}, "/tmp/work")

	for _, needle := range []string{
		`PKG_PATH='/tmp/upd/LDQ远程'\''test.dmg'`,
		`TARGET_APP='/Applications/LDQ远程.app'`,
		`WAS_MINIMIZED='1'`,
		`service notify-updating`,
		`pkgutil --expand-full`,
		`for proc_name in "ldq-remote-viewer" "ldq-term-viewer" "ldq-remote-streamer" "ldq-remote-service"; do`,
		`pkill -TERM -x "$proc_name"`,
		`Contents/Helpers/ldq-remote-streamer`,
		`--restore-audio --restore-displays`,
		`codesign --verify --deep --strict`,
		`service sync-installed -notify-updating=false -start="$START_FLAG"`,
		`/bin/launchctl asuser "$CONSOLE_UID" "${OPEN_ENV[@]}" /usr/bin/open "${OPEN_ARGS[@]}"`,
		`OPEN_ENV=("/usr/bin/env" "-i" "PATH=/usr/bin:/bin:/usr/sbin:/sbin")`,
		darwinSelfUpdaterActiveFlag,
		`STAGE_WORK="/private/tmp/ldq-remote-upd-run.$$"`,
		darwinUpdaterPlistPath,
		`LDQDriverContentSHA256`,
		`/usr/bin/killall -9 AirPlayXPCHelper`,
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("expected generated update script to contain %q", needle)
		}
	}

	boot := buildDarwinAdminBootstrapScript("/tmp/work/run-update.sh", "/Library/Logs/ldq-remote/update.log")
	for _, needle := range []string{
		darwinUpdaterPlistPath,
		darwinUpdaterScriptPath,
		`/bin/launchctl bootout system/` + darwinUpdaterLaunchdLabel,
		`/bin/launchctl bootstrap system "$PLIST_PATH"`,
		`<string>/Library/Logs/ldq-remote/update.log</string>`,
	} {
		if !strings.Contains(boot, needle) {
			t.Fatalf("expected generated bootstrap script to contain %q", needle)
		}
	}
}

func TestEvaluateDarwinStartupServiceSync(t *testing.T) {
	base := darwinStartupSyncInput{
		ServiceInstalled:     true,
		ServiceRunning:       true,
		ServerAddr:           "p2p-1.example.com:34880",
		SavedAppExeDir:       "/Applications/LDQ远程.app/Contents/MacOS",
		SavedAppDirValid:     true,
		BundleServiceExe:     "/Applications/LDQ远程.app/Contents/MacOS/ldq-remote-service",
		InstalledServiceExe:  "/Library/Application Support/ldq-remote/bin/ldq-remote-service",
		BundleVersion:        "v0.2.0",
		InstalledVersion:     "v0.1.9",
		BundleSvcModTimeUnix: 1000,
		InstSvcModTimeUnix:   900,
		BundleSvcSHA256:      "aaa",
		InstSvcSHA256:        "bbb",
		BundleStrModTimeUnix: 1000,
		InstStrModTimeUnix:   900,
		BundleStrSHA256:      "ccc",
		InstStrSHA256:        "ddd",
	}

	sync, start, reason := evaluateDarwinStartupServiceSync(base)
	if !sync || !start || !strings.HasPrefix(reason, "version_upgrade") {
		t.Fatalf("expected version_upgrade sync+start, got sync=%v start=%v reason=%q", sync, start, reason)
	}

	// Older .app must never downgrade system daemon.
	older := base
	older.BundleVersion = "v0.1.8"
	if sync, _, reason := evaluateDarwinStartupServiceSync(older); sync || reason != "bundle_older" {
		t.Fatalf("expected older bundle skip, got sync=%v reason=%q", sync, reason)
	}

	// Same semver + older bundle mtime (dev hotpatch installed directly into /Library) must stay untouched.
	hotpatched := base
	hotpatched.BundleVersion = "v0.1.0"
	hotpatched.InstalledVersion = "v0.1.0"
	hotpatched.BundleSvcModTimeUnix = 1000
	hotpatched.InstSvcModTimeUnix = 2000
	hotpatched.BundleStrModTimeUnix = 1000
	hotpatched.InstStrModTimeUnix = 2000
	if sync, _, reason := evaluateDarwinStartupServiceSync(hotpatched); sync {
		t.Fatalf("expected dev hotpatch newer system bin not to be overwritten, got reason=%q", reason)
	}

	// Same semver + newer bundle streamer binary (e.g. CI preview / Finder overwrite) must sync.
	previewOverwrite := hotpatched
	previewOverwrite.BundleSvcSHA256 = hotpatched.InstSvcSHA256
	previewOverwrite.BundleStrModTimeUnix = 3000
	if sync, _, reason := evaluateDarwinStartupServiceSync(previewOverwrite); !sync || reason != "streamer_binary_newer" {
		t.Fatalf("expected streamer_binary_newer sync, got sync=%v reason=%q", sync, reason)
	}

	// Same semver + missing or newer ldq-term-host must sync.
	termHostMissing := hotpatched
	termHostMissing.BundleSvcSHA256 = hotpatched.InstSvcSHA256
	termHostMissing.BundleStrSHA256 = hotpatched.InstStrSHA256
	termHostMissing.BundleTermHostSHA256 = "eee"
	termHostMissing.InstTermHostSHA256 = ""
	if sync, _, reason := evaluateDarwinStartupServiceSync(termHostMissing); !sync || reason != "termhost_binary_missing" {
		t.Fatalf("expected termhost_binary_missing sync, got sync=%v reason=%q", sync, reason)
	}
	termHostNewer := termHostMissing
	termHostNewer.InstTermHostSHA256 = "fff"
	termHostNewer.BundleTermHostModTimeUnix = 3000
	termHostNewer.InstTermHostModTimeUnix = 2000
	if sync, _, reason := evaluateDarwinStartupServiceSync(termHostNewer); !sync || reason != "termhost_binary_newer" {
		t.Fatalf("expected termhost_binary_newer sync, got sync=%v reason=%q", sync, reason)
	}

	// Same binaries, user relocated .app from Downloads -> Applications and removed old Downloads copy.
	relocated := base
	relocated.BundleVersion = "v0.1.9"
	relocated.InstSvcSHA256 = relocated.BundleSvcSHA256
	relocated.InstStrSHA256 = relocated.BundleStrSHA256
	relocated.SavedAppExeDir = "/Users/alice/Downloads/LDQ远程.app/Contents/MacOS"
	relocated.SavedAppDirValid = false
	relocated.ServiceRunning = false
	relocated.DisableBootAutostart = true
	syncReloc, startReloc, reasonReloc := evaluateDarwinStartupServiceSync(relocated)
	if !syncReloc || startReloc || reasonReloc != "bundle_relocated" {
		t.Fatalf("expected bundle_relocated sync without autostart, got sync=%v start=%v reason=%q", syncReloc, startReloc, reasonReloc)
	}
}

func TestExtractPortableZipRejectsEscapingSymlink(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{
		Name:   "LDQ远程.app/Contents/badlink",
		Method: zip.Deflate,
	}
	hdr.SetMode(os.ModeSymlink | 0o777)
	zf, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zf.Write([]byte("../../../../etc/passwd"))
	_ = zw.Close()

	zipPath := filepath.Join(t.TempDir(), "symlink-escape.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractPortableZip(zipPath, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatalf("expected escaping symlink in zip to be rejected")
	}
}

func TestShouldRequireAdminForDarwinUninstall(t *testing.T) {
	if !shouldRequireAdminForDarwinUninstall(501, true, false, true) {
		t.Fatalf("expected system artifacts to require admin during uninstall")
	}
	if !shouldRequireAdminForDarwinUninstall(501, false, true, true) {
		t.Fatalf("expected pkg receipt to require admin during uninstall")
	}
	if !shouldRequireAdminForDarwinUninstall(501, false, false, false) {
		t.Fatalf("expected non-writable app bundle to require admin during uninstall")
	}
	if shouldRequireAdminForDarwinUninstall(501, false, false, true) {
		t.Fatalf("expected user-only writable app uninstall not to require admin")
	}
	if shouldRequireAdminForDarwinUninstall(0, true, true, false) {
		t.Fatalf("expected root user never to prompt for admin")
	}
}

func TestBuildDarwinUninstallScriptPreserveAndPurgeModes(t *testing.T) {
	basePlan := darwinUninstallPlan{
		TargetAppPath: "/Applications/LDQ远程.app",
		AppPID:        2345,
		ConsoleUID:    503,
		ConsoleUser:   "chuzu",
		ConsoleHome:   "/Users/chuzu",
		PurgeData:     false,
		NeedsAdmin:    true,
		LogPath:       "/Library/Logs/ldq-remote/uninstall.log",
	}

	keepDataScript := buildDarwinUninstallScript(basePlan, "/tmp/ldq-uninst-work")
	for _, want := range []string{
		`PURGE_DATA='0'`,
		`service uninstall`,
		`launchctl bootout "system/com.ldq.remote.service"`,
		`launchctl bootout "gui/$CONSOLE_UID/com.ldq.remote.desktop"`,
		`/Library/LaunchDaemons/com.ldq.remote.service.plist`,
		`$CONSOLE_HOME/Library/LaunchAgents/com.ldq.remote.agent.plist`,
		`remove_app_bundle "$TARGET_APP"`,
		`"/Library/Application Support/ldq-remote/bin"`,
		`"/Library/Logs/ldq-remote"`,
		`pkgutil --forget com.ldq.remote.desktop.pkg`,
	} {
		if !strings.Contains(keepDataScript, want) {
			t.Fatalf("expected preserve-mode script to contain %q\n%s", want, keepDataScript)
		}
	}

	purgePlan := basePlan
	purgePlan.PurgeData = true
	purgeScript := buildDarwinUninstallScript(purgePlan, "/tmp/ldq-uninst-work")
	if !strings.Contains(purgeScript, `PURGE_DATA='1'`) {
		t.Fatalf("expected purge script to set PURGE_DATA='1'")
	}
	if !strings.Contains(purgeScript, `/bin/rm -rf "/Library/Application Support/ldq-remote"`) ||
		!strings.Contains(purgeScript, `/bin/rm -rf "$CONSOLE_HOME/Library/Application Support/ldq-remote"`) {
		t.Fatalf("expected purge script to delete both system and user Application Support dirs:\n%s", purgeScript)
	}
}

func TestUninstallAppMethodDispatch(t *testing.T) {
	var called []bool
	app := &App{
		uninstallExec: func(purge bool) error {
			called = append(called, purge)
			return nil
		},
	}
	if err := app.UninstallApp(false); err != nil {
		t.Fatalf("UninstallApp(false): %v", err)
	}
	if err := app.UninstallApp(true); err != nil {
		t.Fatalf("UninstallApp(true): %v", err)
	}
	if len(called) != 2 || called[0] || !called[1] {
		t.Fatalf("unexpected uninstallExec calls: %v", called)
	}

	wantErr := errors.New("已取消管理员授权，未卸载应用")
	appErr := &App{
		uninstallExec: func(bool) error {
			return wantErr
		},
	}
	if err := appErr.UninstallApp(false); !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
}

type updatingSpyPipeHandler struct {
	gotHostUpdating atomic.Bool
}

func (s *updatingSpyPipeHandler) HandleControlPipeRequest(req tunnel.PipeRequest) tunnel.PipeResponse {
	if req.Action == tunnel.PipeActionHostUpdating {
		s.gotHostUpdating.Store(true)
	}
	return tunnel.PipeResponse{OK: true}
}

func TestInstallAppUpdateInstallerCutoverNotification(t *testing.T) {
	payload := []byte("fake-setup-installer-bytes")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/setup.exe":
			_, _ = w.Write(payload)
		case "/manifest.json":
			target := map[string]WindowsManifestTarget{
				stdruntime.GOARCH: {
					Version: "9.9.9",
					Tag:     "windows-v9.9.9",
					Setup: &UpdateAsset{
						Name:   "ldq-remote-v9.9.9-windows-setup.exe",
						URL:    srvURL + "/setup.exe",
						SHA256: shaHex,
						Size:   int64(len(payload)),
					},
				},
			}
			_ = json.NewEncoder(w).Encode(UpdateManifest{
				SchemaVersion: 1,
				Repository:    "LDQONJ/ldq-remote",
				Windows:       target,
				Darwin:        target,
				Linux:         target,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	pipeName := fmt.Sprintf(`\\.\pipe\ldq-update-cutover-%d`, time.Now().UnixNano())
	if stdruntime.GOOS != "windows" {
		// macOS t.TempDir() paths can exceed the 104-byte sockaddr_un.sun_path limit.
		sockDir, err := os.MkdirTemp("/tmp", "ldq-upd-*")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		pipeName = filepath.Join(sockDir, "u.sock")
	}
	spy := &updatingSpyPipeHandler{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopPipe, err := tunnel.StartControlPipeServer(ctx, pipeName, spy)
	if err != nil {
		t.Fatalf("StartControlPipeServer: %v", err)
	}
	defer stopPipe()

	var executedPath string
	app := &App{
		pipeName:          pipeName,
		stateDirOverride:  t.TempDir(),
		updateManifestURL: srvURL + "/manifest.json",
		updateHTTPClient:  srv.Client(),
		updateExecInstaller: func(p string) error {
			executedPath = p
			return nil
		},
	}
	if _, err := app.CheckAppUpdate(true); err != nil {
		t.Fatalf("CheckAppUpdate: %v", err)
	}
	if _, err := app.InstallAppUpdate(); err != nil {
		t.Fatalf("InstallAppUpdate: %v", err)
	}
	if executedPath == "" {
		t.Fatalf("expected updateExecInstaller to run")
	}
	if (stdruntime.GOOS == "windows" || stdruntime.GOOS == "darwin" || stdruntime.GOOS == "linux") && spy.gotHostUpdating.Load() {
		t.Fatalf("expected %s installer path not to send host_updating before staging verification finishes", stdruntime.GOOS)
	}
	if stdruntime.GOOS != "windows" && stdruntime.GOOS != "darwin" && stdruntime.GOOS != "linux" && !spy.gotHostUpdating.Load() {
		t.Fatalf("expected non-desktop installer path to keep sending host_updating immediately")
	}
}
