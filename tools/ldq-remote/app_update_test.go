package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"testing"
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
		t.Fatalf("expected installer mode, got %q", mode)
	}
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
	if nonGH := buildGitHubFetchCandidates("https://cdn.example.net/manifest.json", "", ""); len(nonGH) != 1 || nonGH[0].URL != "https://cdn.example.net/manifest.json" {
		t.Fatalf("expected non-GitHub URL to bypass built-in mirrors, got %+v", nonGH)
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
	asset := selectPlatformUpdateAsset(tgt, "darwin", "portable")
	if asset == nil || !strings.HasSuffix(asset.Name, ".dmg") {
		t.Fatalf("expected darwin asset selection to prefer DMG, got %+v", asset)
	}
}
