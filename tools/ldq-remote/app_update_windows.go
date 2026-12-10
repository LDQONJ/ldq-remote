//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func launchSilentSetupInstaller(installerPath string) error {
	cmd := exec.Command(installerPath, "/SP-", "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART")
	return cmd.Start()
}

func launchPortableSelfUpdater(stagingDir, appDir string) error {
	payloadDir := locatePortablePayloadDir(stagingDir)
	pid := os.Getpid()
	scriptPath := filepath.Join(filepath.Dir(stagingDir), fmt.Sprintf("apply-portable-update-%d.cmd", pid))
	parentTemp := filepath.Dir(stagingDir)
	desktopExe := filepath.Join(appDir, "ldq-remote.exe")

	script := fmt.Sprintf(`@echo off
setlocal
set "PID=%d"
set "WAIT_CNT=0"
:waitloop
tasklist /FI "PID eq %%PID%%" 2>NUL | find /I "%%PID%%" >NUL
if errorlevel 1 goto afterwait
set /a WAIT_CNT+=1
if %%WAIT_CNT%% GEQ 30 (
  taskkill /F /PID %%PID%% >NUL 2>&1
  goto afterwait
)
timeout /t 1 /nobreak >NUL
goto waitloop
:afterwait
set "WAS_SVC=0"
sc query LdqRemoteService 2>NUL | find /I "RUNNING" >NUL
if not errorlevel 1 (
  set "WAS_SVC=1"
  sc stop LdqRemoteService >NUL 2>&1
  timeout /t 2 /nobreak >NUL
)
taskkill /F /IM ldq-remote-viewer.exe /T >NUL 2>&1
taskkill /F /IM ldq-remote-streamer.exe /T >NUL 2>&1
set "CHILD_WAIT=0"
:waitchildren
set "STILL_ALIVE=0"
tasklist /FI "IMAGENAME eq ldq-remote-viewer.exe" /NH 2>NUL | find /I "ldq-remote-viewer.exe" >NUL && set "STILL_ALIVE=1"
tasklist /FI "IMAGENAME eq ldq-remote-streamer.exe" /NH 2>NUL | find /I "ldq-remote-streamer.exe" >NUL && set "STILL_ALIVE=1"
if "%%STILL_ALIVE%%"=="0" goto afterchildren
set /a CHILD_WAIT+=1
if %%CHILD_WAIT%% GEQ 15 goto afterchildren
timeout /t 1 /nobreak >NUL
goto waitchildren
:afterchildren
xcopy /E /I /Y /Q "%s\*" "%s\" >NUL
if "%%WAS_SVC%%"=="1" (
  sc start LdqRemoteService >NUL 2>&1
)
if exist "%s" (
  start "" "%s"
)
rmdir /S /Q "%s" >NUL 2>&1
del /Q "%%~f0" >NUL 2>&1
`, pid, payloadDir, appDir, desktopExe, desktopExe, parentTemp)

	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return err
	}
	cmd := exec.Command("cmd.exe", "/C", scriptPath)
	return cmd.Start()
}

func openUpdateURLFallback(targetURL string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL).Start()
}

func launchDarwinAppUninstaller(_ bool) error {
	return errors.New("当前仅支持 macOS 应用内一键卸载")
}
