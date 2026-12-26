//go:build !windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tunnel "com.ldq/ldq-tunnel"
)

func resolveDarwinBundleServiceBinaryPath() string {
	exePath, err := os.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return ""
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil && strings.TrimSpace(resolved) != "" {
		exePath = resolved
	} else if abs, aErr := filepath.Abs(exePath); aErr == nil {
		exePath = abs
	}
	dir := filepath.Dir(exePath)
	helperCand := filepath.Join(filepath.Dir(dir), "Helpers", tunnel.DarwinServiceHelperAppName, "Contents", "MacOS", "ldq-remote-service")
	if st, err := os.Stat(helperCand); err == nil && !st.IsDir() {
		return helperCand
	}
	cand := filepath.Join(dir, "ldq-remote-service")
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		if resolved, rErr := filepath.EvalSymlinks(cand); rErr == nil && strings.TrimSpace(resolved) != "" {
			return resolved
		}
		return cand
	}
	return ""
}

func darwinDirHasBundleBinaries(dir string) bool {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return false
	}
	if st, err := os.Stat(filepath.Join(clean, "ldq-remote")); err == nil && !st.IsDir() {
		return true
	}
	return resolveDarwinBundleHelperPath(clean, "ldq-remote-streamer") != ""
}

func queryDarwinBinaryFileMeta(path string, queryVersionCLI bool) (version string, modTimeUnix int64, sha256Hex string) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return "", 0, ""
	}
	st, err := os.Stat(clean)
	if err != nil || st.IsDir() {
		return "", 0, ""
	}
	modTimeUnix = st.ModTime().Unix()

	if f, oErr := os.Open(clean); oErr == nil {
		h := sha256.New()
		if _, cErr := io.Copy(h, io.LimitReader(f, 256<<20)); cErr == nil {
			sha256Hex = hex.EncodeToString(h.Sum(nil))
		}
		_ = f.Close()
	}

	if queryVersionCLI {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		out, cmdErr := exec.CommandContext(ctx, clean, "-version").CombinedOutput()
		if cmdErr == nil {
			fields := strings.Fields(string(out))
			if len(fields) > 0 {
				version = fields[len(fields)-1]
			}
		}
	}
	return version, modTimeUnix, sha256Hex
}

func queryDarwinServiceBinaryMeta(path string) (version string, modTimeUnix int64, sha256Hex string) {
	return queryDarwinBinaryFileMeta(path, true)
}

// EnsureDarwinInstalledServiceSyncedOnStartup repairs or upgrades the installed LaunchDaemon /
// LaunchAgent binaries and plists when a macOS user upgrades or relocates LDQ远程.app manually in Finder.
func EnsureDarwinInstalledServiceSyncedOnStartup() {
	if runtime.GOOS != "darwin" {
		return
	}
	info, err := tunnel.QueryServiceStatus()
	if err != nil || !info.Installed {
		return
	}
	bundleSvc := resolveDarwinBundleServiceBinaryPath()
	if bundleSvc == "" {
		return
	}
	installedSvc := strings.TrimSpace(tunnel.ExtractServiceBinaryExe(info.BinaryPath))
	if installedSvc == "" {
		installedSvc = "/Library/Application Support/ldq-remote/bin/ldq-remote-service"
	}
	if filepath.Clean(bundleSvc) == filepath.Clean(installedSvc) {
		return
	}

	cfg := tunnel.ResolveInstalledServiceConfig(info)
	if strings.TrimSpace(cfg.ServerAddr) == "" {
		return
	}

	mainMacOSDir := resolveDarwinMainBundleMacOSDir(bundleSvc)
	if mainMacOSDir == "" {
		mainMacOSDir = filepath.Dir(bundleSvc)
	}
	bundleStreamer := resolveDarwinBundleHelperPath(mainMacOSDir, "ldq-remote-streamer")
	installedStreamer := filepath.Join(tunnel.DarwinSystemStateDir, "bin", "ldq-remote-streamer")
	bundleTermHost := resolveDarwinBundleHelperPath(mainMacOSDir, "ldq-term-host")
	installedTermHost := filepath.Join(tunnel.DarwinSystemStateDir, "bin", "ldq-term-host")

	bundleVer, bundleSvcMod, bundleSvcSHA := queryDarwinServiceBinaryMeta(bundleSvc)
	instVer, instSvcMod, instSvcSHA := queryDarwinServiceBinaryMeta(installedSvc)
	// Avoid spawning helper binaries on GUI startup; mtime + SHA-256 already detect changes.
	_, bundleStrMod, bundleStrSHA := queryDarwinBinaryFileMeta(bundleStreamer, false)
	_, instStrMod, instStrSHA := queryDarwinBinaryFileMeta(installedStreamer, false)
	_, bundleTermHostMod, bundleTermHostSHA := queryDarwinBinaryFileMeta(bundleTermHost, false)
	_, instTermHostMod, instTermHostSHA := queryDarwinBinaryFileMeta(installedTermHost, false)

	shouldSync, startNow, reason := evaluateDarwinStartupServiceSync(darwinStartupSyncInput{
		ServiceInstalled:          info.Installed,
		ServiceRunning:            strings.Contains(info.State, "Running") || strings.Contains(info.State, "运行中"),
		ServerAddr:                cfg.ServerAddr,
		DisableBootAutostart:      cfg.DisableBootAutostart,
		SavedAppExeDir:            cfg.DarwinAppExeDir,
		SavedAppDirValid:          darwinDirHasBundleBinaries(cfg.DarwinAppExeDir),
		BundleServiceExe:          bundleSvc,
		InstalledServiceExe:       installedSvc,
		BundleVersion:             bundleVer,
		InstalledVersion:          instVer,
		BundleSvcModTimeUnix:      bundleSvcMod,
		InstSvcModTimeUnix:        instSvcMod,
		BundleSvcSHA256:           bundleSvcSHA,
		InstSvcSHA256:             instSvcSHA,
		BundleStrModTimeUnix:      bundleStrMod,
		InstStrModTimeUnix:        instStrMod,
		BundleStrSHA256:           bundleStrSHA,
		InstStrSHA256:             instStrSHA,
		BundleTermHostModTimeUnix: bundleTermHostMod,
		InstTermHostModTimeUnix:   instTermHostMod,
		BundleTermHostSHA256:      bundleTermHostSHA,
		InstTermHostSHA256:        instTermHostSHA,
	})
	if !shouldSync {
		return
	}

	log.Printf("[startup-sync] 检测到 macOS 应用包已更新或迁移 (%s)，正在同步后台服务...", reason)
	_, syncErr := RunElevatedCommand(bundleSvc, []string{
		"service",
		"sync-installed",
		fmt.Sprintf("-start=%t", startNow),
	})
	if syncErr != nil {
		log.Printf("[startup-sync] ⚠️ 同步 macOS 后台服务未完成 (%v)", syncErr)
	}
}
